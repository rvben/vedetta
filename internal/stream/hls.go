package stream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/format/rtpmpeg4audio"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/h264au"
	"github.com/rvben/vedetta/internal/rtsp"
)

const (
	// One second of 90kHz video ticks. Segments are cut on the first
	// keyframe at or after this much content, so the real segment length
	// is max(targetSegmentTicks, camera GOP). Short segments keep the
	// live edge close without LL-HLS machinery.
	hlsTargetSegmentTicks = 90000

	// Completed segments kept addressable in the rolling window. iOS Safari
	// suspends a backgrounded tab for tens of seconds (lock screen, app
	// switch); on resume AVPlayer requests the segment it had queued, and a
	// media-segment 404 is fatal to AVPlayer (the page then cascades to
	// snapshots). Segments are ~1s, so retaining 32 keeps roughly half a
	// minute of DVR - enough to outlast a realistic suspend/resume gap -
	// while staying bounded in memory.
	hlsWindowSegments = 32

	// Apple's live-HLS authoring contract requires at least six segments in a
	// live media playlist. Publishing after the first GOP made a freshly
	// restarted server work only after several browser refreshes, once the
	// rolling window had filled by accident.
	hlsMinPlaylistSegments = 6

	// A consumer with no playlist/segment/init request for this long is
	// torn down and detached from the RTSP source.
	hlsIdleTimeout = 30 * time.Second

	hlsAudioSampleDuration = 1024 // AAC frame: fixed 1024 PCM samples
)

// hlsSegment is one completed CMAF media segment: a single multi-track
// fMP4 fragment (moof+mdat) holding the video GOP and the audio that plays
// alongside it.
type hlsSegment struct {
	id              uint64
	data            []byte
	init            []byte
	duration        float64 // seconds, from the video track
	disc            bool    // true when SPS changed before this segment
	programDateTime time.Time
}

// hlsConsumer implements rtsp.Consumer, muxing live RTP H.264+AAC into a
// rolling window of keyframe-aligned CMAF segments plus a live media
// playlist. iOS WebKit (Safari and Chrome) plays this natively in <video>.
type hlsConsumer struct {
	mu sync.Mutex

	sourceAttachment
	startupSource *rtsp.Source

	videoSPS    []byte
	muxVideoSPS []byte // normalized SPS used by both init and media samples
	videoPPS    []byte
	h264Decoder *rtsp.H264AccessUnitDecoder

	hasAudio       bool
	aacDecoder     *rtpmpeg4audio.Decoder
	aacConfig      *mpeg4audio.AudioSpecificConfig
	audioTimeScale uint32

	// G.711->AAC transcode path. Cameras that emit PCMA/PCMU instead of
	// AAC get a libfdk-aac encoder so iOS native HLS (which cannot decode
	// G.711) still receives audio. aacEnc is nil for native-AAC cameras,
	// which keep the zero-transcode passthrough.
	audioMu     sync.Mutex // serializes encoder access with teardown
	aacEnc      aacEncoder
	done        chan struct{}
	g711Alaw    bool
	g711Upscale int // integer upsample factor applied before AAC encoding

	initSegment      []byte
	videoReady       bool
	hasFirstKeyframe bool
	pendingDisc      bool

	// Current segment under construction.
	segVideo      []*fmp4.Sample
	segVideoTicks uint32
	segAudio      []*fmp4.Sample
	segAudioTicks uint32

	// vtimer turns the decode-order AU stream into fMP4 samples with
	// DTS-based durations and PTS-DTS composition offsets so B-frame
	// streams reorder correctly. Built lazily so it captures the
	// resolved diagnostic label.
	vtimer *h264SampleTimer

	// Per-track running DTS across all emitted segments (fragment BaseTime).
	videoDTS uint64
	audioDTS uint64
	moofSeq  uint32

	history   []hlsSegment // previous connections, addressable but never advertised
	ring      []hlsSegment
	nextSegID uint64
	// discontinuitySequence counts discontinuities removed from the rolling
	// window, as required by EXT-X-DISCONTINUITY-SEQUENCE.
	discontinuitySequence uint64
	nextProgramDateTime   time.Time

	// ready is closed exactly once, when enough segments for a valid Apple live
	// playlist have been cut. A native
	// HLS client (AVPlayer) treats an HTTP 503 on the playlist as a fatal,
	// non-recoverable error, so the handler must hold the cold-window
	// request on this channel instead of answering 503 while warming up.
	ready       chan struct{}
	readyClosed bool

	// label is a sanitized RTSP URL used purely for diagnostic logging so
	// the warmup path (init built → first keyframe → first segment) is
	// traceable per camera/stream without leaking credentials.
	label string

	lastAccess atomic.Int64 // unix nanos; bumped on every HTTP serve
}

func newHLSConsumer(video, audio *rtsp.TrackInfo) *hlsConsumer {
	c := &hlsConsumer{audioTimeScale: 90000, ready: make(chan struct{}), done: make(chan struct{})}
	c.lastAccess.Store(time.Now().UnixNano())

	if video != nil && video.Codec == "H264" {
		c.videoSPS = video.SPS
		c.videoPPS = video.PPS
		dec, err := newH264Decoder(video.SPS, video.PPS)
		if err != nil {
			return c
		}
		c.h264Decoder = dec
	}

	if setup, err := newAACSetup(audio); err != nil {
		slog.Warn("HLS AAC setup failed, serving video only",
			"codec", audio.Codec, "rate", audio.ClockRate, "error", err)
	} else if setup != nil {
		c.hasAudio = true
		c.aacDecoder = setup.decoder
		c.aacConfig = setup.config
		c.audioTimeScale = setup.timeScale
	} else if audio != nil && (audio.Codec == "PCMA" || audio.Codec == "PCMU") {
		c.setupG711Transcode(audio)
	} else if audio != nil {
		slog.Info("HLS audio track present but not AAC, serving video only",
			"codec", audio.Codec, "rate", audio.ClockRate)
	}

	return c
}

// setupG711Transcode attaches a libfdk-aac encoder so a G.711 (PCMA/PCMU)
// camera still delivers audio over iOS native HLS, which cannot decode
// G.711. If no AAC encoder is available the stream stays video-only.
func (c *hlsConsumer) setupG711Transcode(audio *rtsp.TrackInfo) {
	channels := audio.ChannelCount
	if channels <= 0 {
		channels = 1
	}

	// Real iOS hardware AVPlayer refuses an HLS fMP4 rendition whose AAC
	// track runs at the 8 kHz G.711 rate and disables the whole variant,
	// so the camera page falls back to the snapshot loop. (The macOS
	// Simulator's software AAC decoder tolerates 8 kHz, which masked this
	// for a long time.) Upsample the band-limited G.711 PCM to a real-
	// device-safe rate and run the encoder, the AudioSpecificConfig, and
	// the fMP4 timescale all at that target rate.
	srcRate := audio.ClockRate
	if srcRate <= 0 {
		srcRate = 8000
	}
	upscale := 1
	if srcRate < hlsTranscodeSampleRate && hlsTranscodeSampleRate%srcRate == 0 {
		upscale = hlsTranscodeSampleRate / srcRate
	}
	targetRate := srcRate * upscale

	enc, err := newAACEncoder(targetRate, channels)
	if err != nil {
		slog.Warn("HLS G.711->AAC encoder unavailable, serving video only",
			"codec", audio.Codec, "rate", audio.ClockRate, "error", err)
		return
	}

	channelConfig := uint8(channels)
	if channels == 8 {
		channelConfig = 7
	}
	c.hasAudio = true
	c.aacEnc = enc
	c.g711Alaw = g711IsALaw(audio.Codec)
	c.g711Upscale = upscale
	c.aacConfig = &mpeg4audio.AudioSpecificConfig{
		Type:          mpeg4audio.ObjectTypeAACLC,
		SampleRate:    targetRate,
		ChannelConfig: channelConfig,
	}
	c.audioTimeScale = uint32(targetRate)
	slog.Info("HLS G.711->AAC transcode enabled",
		"codec", audio.Codec, "rate", audio.ClockRate,
		"targetRate", targetRate, "channels", channels)
}

func (c *hlsConsumer) touch() {
	c.lastAccess.Store(time.Now().UnixNano())
}

func (c *hlsConsumer) idle(now time.Time) bool {
	return now.UnixNano()-c.lastAccess.Load() > int64(hlsIdleTimeout)
}

func (c *hlsConsumer) aacConfigForInit() *mpeg4audio.AudioSpecificConfig {
	if c.hasAudio {
		return c.aacConfig
	}
	return nil
}

func (c *hlsConsumer) OnVideoRTP(pkt *rtp.Packet) {
	if c.h264Decoder == nil || c.retired() {
		return
	}
	if src := c.startupSource; src != nil {
		c.startupSource = nil
		if gop := startupGOP(src, pkt); len(gop) != 0 {
			// Audio starts live. Place its first sample after the cached
			// video prefix, then keep the usual per-segment clock.
			ticks := pkt.Timestamp - gop[0].Timestamp
			for _, p := range gop {
				c.decodeVideo(p)
			}
			c.mu.Lock()
			if c.hasAudio && c.hasFirstKeyframe {
				c.audioDTS = uint64(ticks) * uint64(c.audioTimeScale) / 90000
			}
			c.mu.Unlock()
			return
		}
	}
	c.decodeVideo(pkt)
}

func (c *hlsConsumer) decodeVideo(pkt *rtp.Packet) {
	au, rtpTimestamp, err := c.h264Decoder.Decode(pkt)
	if err != nil {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.retired() {
		return
	}
	var spsChanged bool
	c.videoSPS, c.videoPPS, spsChanged = h264au.TrackParameterSets(au, c.videoSPS, c.videoPPS)

	if c.initSegment == nil || spsChanged {
		firstInit := c.initSegment == nil
		// Clamp an over-declared H.264 level so iOS native HLS does not size a
		// huge decode buffer and stall for seconds before playback starts.
		c.muxVideoSPS = h264au.ClampSPSLevel(c.videoSPS)
		initSeg, err := buildFMP4Init(c.muxVideoSPS, c.videoPPS, c.aacConfigForInit(), c.audioTimeScale)
		if err != nil {
			slog.Error("HLS init build failed", "stream", c.label, "error", err)
			return
		}
		c.initSegment = initSeg
		c.videoReady = true
		if firstInit {
			slog.Info("HLS init segment built", "stream", c.label, "audio", c.hasAudio)
		}
		if spsChanged {
			slog.Info("HLS SPS changed, restarting segmentation", "stream", c.label)
			// Restart segmentation; keep nextSegID/moofSeq monotonic and
			// flag the next segment as a discontinuity so the player
			// re-reads the (now updated) init segment cleanly.
			c.hasFirstKeyframe = false
			if c.vtimer != nil {
				c.vtimer.reset()
				// videoSPS/videoPPS were just updated from the in-band
				// change; keep the timer's out-of-band fallback in sync.
				c.vtimer.setParameterSets(c.muxVideoSPS, c.videoPPS)
			}
			c.segVideo = nil
			c.segVideoTicks = 0
			c.segAudio = nil
			c.segAudioTicks = 0
			c.videoDTS = 0
			c.audioDTS = 0
			c.pendingDisc = true
		}
	}

	if !c.videoReady {
		return
	}

	if !c.hasFirstKeyframe {
		if !h264.IsRandomAccess(au) {
			return
		}
		c.hasFirstKeyframe = true
		slog.Info("HLS first keyframe received", "stream", c.label)
	}

	if c.vtimer == nil {
		c.vtimer = newH264SampleTimer(c.label)
		// Seed the timer with the current parameter sets so DTS extraction
		// works for cameras that advertise SPS/PPS only in the SDP.
		c.vtimer.setParameterSets(c.muxVideoSPS, c.videoPPS)
	}
	// Strip SEI before muxing so strict iOS VideoToolbox does not reject the
	// stream; see h264au.DropSEI for the camera quirk behind it.
	au = h264au.DropSEI(au)
	// Keep in-band parameter sets byte-for-byte consistent with avcC in the
	// init segment. Safari/VideoToolbox rejects the video track when the init
	// advertises our safe normalized level but a keyframe reintroduces the
	// camera's raw inflated level; audio then advances over a black picture.
	au = h264au.ReplaceSPS(au, c.muxVideoSPS)
	if len(au) == 0 {
		return
	}
	// The timer holds the newest AU in flight and hands back the previous
	// one finalized with its decode-order duration and PTS-DTS offset.
	finalized, durTicks, haveFinalized := c.vtimer.push(au, rtpTimestamp)
	isKeyframe := h264.IsRandomAccess(au)

	if haveFinalized {
		c.segVideo = append(c.segVideo, finalized)
		c.segVideoTicks += durTicks
	}

	// A keyframe at or past the target length starts a new segment; the
	// keyframe itself becomes the first sample of that next segment.
	if isKeyframe && c.segVideoTicks >= hlsTargetSegmentTicks && len(c.segVideo) > 0 {
		c.closeSegmentLocked()
	}
}

func (c *hlsConsumer) OnAudioRTP(pkt *rtp.Packet) {
	c.audioMu.Lock()
	defer c.audioMu.Unlock()
	if c.retired() {
		return
	}
	var aus [][]byte
	switch {
	case c.aacEnc != nil:
		// G.711 camera: decode the payload to PCM and transcode to AAC-LC.
		pcm := decodeG711ToPCM(pkt.Payload, c.g711Alaw)
		if len(pcm) == 0 {
			return
		}
		pcm = upsamplePCM(pcm, c.g711Upscale)
		encoded, err := c.aacEnc.Encode(pcm)
		if err != nil {
			return
		}
		aus = encoded
	case c.aacDecoder != nil:
		// Native AAC camera: depacketize straight through, no transcode.
		decoded, err := c.aacDecoder.Decode(pkt)
		if err != nil {
			return
		}
		aus = decoded
	default:
		return
	}
	if len(aus) == 0 {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.videoReady || !c.hasFirstKeyframe {
		return
	}

	for _, au := range aus {
		c.segAudio = append(c.segAudio, &fmp4.Sample{
			Duration: hlsAudioSampleDuration,
			Payload:  au,
		})
		c.segAudioTicks += hlsAudioSampleDuration
	}
}

// closeSegmentLocked marshals the accumulated samples into one multi-track
// CMAF fragment, appends it to the rolling window, and resets the builders.
// Caller must hold c.mu.
func (c *hlsConsumer) closeSegmentLocked() {
	if len(c.segVideo) == 0 {
		return
	}

	tracks := []*fmp4.PartTrack{
		{
			ID:       videoTrackID,
			BaseTime: c.videoDTS,
			Samples:  c.segVideo,
		},
	}
	if c.hasAudio && len(c.segAudio) > 0 {
		audioBase := c.audioDTS
		if c.aacEnc != nil && c.videoDTS == 0 && audioBase > 0 {
			// The decoder releases the closing keyframe on the following
			// picture. Account for audio received in that interval so the
			// live suffix cannot overlap the next video-locked fragment.
			end := uint64(c.segVideoTicks) * uint64(c.audioTimeScale) / 90000
			audioBase = min(audioBase, end-min(end, uint64(c.segAudioTicks)))
		} else if c.aacEnc != nil {
			// The G.711->AAC encoder emits fixed 1024-sample frames whose
			// running count is independent of the camera's video RTP clock.
			// Accumulating audio sample ticks therefore lets the audio
			// fragment timeline drift away from video without bound (the
			// garage camera's video RTP runs ~1.7% faster than real time,
			// so audio falls ~33 ms behind per 2 s segment). Real iOS
			// AVPlayer cannot sustain a progressively desyncing fMP4 and
			// drops to the snapshot loop. Pin the audio fragment base to
			// the video timeline so the two tracks stay locked; the per
			// segment correction is sub-frame and never accumulates.
			audioBase = c.videoDTS * uint64(c.audioTimeScale) / 90000
		}
		tracks = append(tracks, &fmp4.PartTrack{
			ID:       audioTrackID,
			BaseTime: audioBase,
			Samples:  c.segAudio,
		})
	}

	part := fmp4.Part{SequenceNumber: c.moofSeq, Tracks: tracks}
	var buf seekableBuffer
	if err := part.Marshal(&buf); err != nil {
		return
	}
	data := make([]byte, len(buf.Bytes()))
	copy(data, buf.Bytes())

	duration := float64(c.segVideoTicks) / 90000.0
	programDateTime := c.nextProgramDateTime
	if programDateTime.IsZero() || c.pendingDisc {
		programDateTime = time.Now().UTC().Add(-time.Duration(duration * float64(time.Second)))
	}
	seg := hlsSegment{
		id:              c.nextSegID,
		data:            data,
		init:            c.initSegment,
		duration:        duration,
		disc:            c.pendingDisc,
		programDateTime: programDateTime,
	}
	c.nextProgramDateTime = programDateTime.Add(time.Duration(duration * float64(time.Second)))
	if c.nextSegID == 0 {
		slog.Info("HLS first segment cut", "stream", c.label,
			"duration", seg.duration, "bytes", len(data), "audio", c.hasAudio && len(c.segAudio) > 0)
	}
	c.ring = append(c.ring, seg)
	if len(c.history) > 0 && len(c.history)+len(c.ring) > hlsWindowSegments {
		c.history[0] = hlsSegment{}
		c.history = c.history[1:]
	}
	if len(c.ring) > hlsWindowSegments {
		drop := len(c.ring) - hlsWindowSegments
		for i := 0; i < drop; i++ {
			if c.ring[i].disc {
				c.discontinuitySequence++
			}
		}
		clear(c.ring[:drop])
		c.ring = c.ring[drop:]
	}
	if !c.readyClosed && len(c.ring) >= hlsMinPlaylistSegments {
		c.readyClosed = true
		close(c.ready)
	}

	c.nextSegID++
	c.moofSeq++
	c.videoDTS += uint64(c.segVideoTicks)
	if c.aacEnc != nil {
		// Keep the transcoded audio timeline locked to video (see the
		// audioBase rationale above) so cross-segment drift cannot build.
		c.audioDTS = c.videoDTS * uint64(c.audioTimeScale) / 90000
	} else {
		c.audioDTS += uint64(c.segAudioTicks)
	}
	c.pendingDisc = false

	c.segVideo = nil
	c.segVideoTicks = 0
	c.segAudio = nil
	c.segAudioTicks = 0
}

func (c *hlsConsumer) OnDisconnect() { c.retire() }

func (c *hlsConsumer) retired() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// Source callbacks can still be in flight after removal. Close the native
// encoder only after the last encode and reject any late audio packets.
func (c *hlsConsumer) retire() {
	c.audioMu.Lock()
	defer c.audioMu.Unlock()
	if c.retired() {
		return
	}
	close(c.done)
	if c.aacEnc != nil {
		c.aacEnc.Close()
	}
}

func (c *hlsConsumer) detach() {
	c.detachFromSource(c)
	c.retire()
}

// playlist renders the live media playlist. ok is false until at least one
// segment is ready so the handler can answer 503-and-retry instead of
// serving an empty playlist.
func (c *hlsConsumer) playlist(highQuality bool) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.ring) == 0 || c.retired() {
		return "", false
	}

	maxDur := 0.0
	for i := range c.ring {
		if c.ring[i].duration > maxDur {
			maxDur = c.ring[i].duration
		}
	}
	targetDuration := int(math.Ceil(maxDur))
	if targetDuration < 1 {
		targetDuration = 1
	}

	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	b.WriteString("#EXT-X-VERSION:7\n")
	// Every media segment starts with an IDR, so advertise that guarantee.
	// AVPlayer can then start at a segment boundary without attempting an
	// exact mid-GOP seek that discards the only decoder-refresh frame.
	b.WriteString("#EXT-X-INDEPENDENT-SEGMENTS\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", targetDuration)
	fmt.Fprintf(&b, "#EXT-X-MEDIA-SEQUENCE:%d\n", c.ring[0].id)
	fmt.Fprintf(&b, "#EXT-X-DISCONTINUITY-SEQUENCE:%d\n", c.discontinuitySequence)
	// A relative URI replaces the query of the parent playlist. Carry
	// only the rendition selector, leaving all other request data out.
	params := url.Values{}
	segmentQuery := ""
	if highQuality {
		params.Set("quality", "high")
		segmentQuery = "?" + params.Encode()
	}
	var mapped []byte
	for i, seg := range c.ring {
		if seg.disc {
			b.WriteString("#EXT-X-DISCONTINUITY\n")
		}
		// A parameter change can leave multiple decoder configurations
		// in one playlist. Announce each map before its first fragment.
		init := seg.init
		if init == nil {
			init = c.initSegment
		}
		if i == 0 || !bytes.Equal(mapped, init) {
			mapped = init
			if ver := initVersion(init); ver != "" {
				params.Set("v", ver)
			}
			initURI := url.URL{Path: "live/init.mp4", RawQuery: params.Encode()}
			fmt.Fprintf(&b, "#EXT-X-MAP:URI=\"%s\"\n", initURI.String())
		}
		if !seg.programDateTime.IsZero() {
			fmt.Fprintf(&b, "#EXT-X-PROGRAM-DATE-TIME:%s\n", seg.programDateTime.Format(time.RFC3339Nano))
		}
		fmt.Fprintf(&b, "#EXTINF:%.6f,\n", seg.duration)
		fmt.Fprintf(&b, "live/%d%s\n", seg.id, segmentQuery)
	}
	return b.String(), true
}

// waitPlaylist returns the live playlist, holding the caller until Apple's
// minimum live window is ready or ctx is done. The cold warmup window must never
// surface to a native HLS client as an HTTP 503: AVPlayer treats that as a
// fatal, non-recoverable error and never retries.
func (c *hlsConsumer) waitPlaylist(ctx context.Context, highQuality bool) (string, bool) {
	c.mu.Lock()
	ready := len(c.ring) >= hlsMinPlaylistSegments
	c.mu.Unlock()
	if ready {
		return c.playlist(highQuality)
	}
	select {
	case <-c.ready:
		return c.playlist(highQuality)
	case <-c.done:
		return "", false
	case <-ctx.Done():
		return "", false
	}
}

// initVersionLocked returns a short content hash of the current init
// segment, or "" if none is built yet. The caller must hold c.mu. The
// playlist embeds this in the EXT-X-MAP URI and the handler emits it as
// the init segment's ETag: when an idle consumer is reaped and rebuilt
// with a fresh init (new MP4 timescale / SPS), the hash changes, so iOS
// AVPlayer sees a new MAP URI and refetches instead of decoding new
// media segments against a stale, cached init.
func (c *hlsConsumer) initVersionLocked() string {
	return initVersion(c.initSegment)
}

func initVersion(data []byte) string {
	if data == nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

func (c *hlsConsumer) initSeg(version string) ([]byte, string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v := c.initVersionLocked(); v != "" && (version == "" || version == v) {
		return bytes.Clone(c.initSegment), v, true
	}
	if version != "" {
		for _, window := range [][]hlsSegment{c.ring, c.history} {
			for _, seg := range window {
				if initVersion(seg.init) == version {
					return bytes.Clone(seg.init), version, true
				}
			}
		}
	}
	return nil, "", false
}

func (c *hlsConsumer) segment(id uint64) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, window := range [][]hlsSegment{c.ring, c.history} {
		for _, seg := range window {
			if seg.id == id {
				return seg.data, true
			}
		}
	}
	return nil, false
}

// A supervisor belongs to one source, even before negotiation creates a consumer.
type hlsWarmSource struct {
	source *rtsp.Source
	ctx    context.Context
	cancel context.CancelFunc
}

// HLSManager owns one hlsConsumer per RTSP URL and reaps idle ones.
type HLSManager struct {
	hub       *rtsp.Hub
	mu        sync.Mutex
	consumers map[string]*hlsConsumer
	warm      map[string]*hlsWarmSource
	ctx       context.Context // manager lifetime; cancelled by Close
	cancel    context.CancelFunc
	stop      chan struct{}
	stopOnce  sync.Once
}

// NewHLSManager creates the manager and starts the idle-reaper janitor.
func NewHLSManager(hub *rtsp.Hub) *HLSManager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &HLSManager{
		hub:       hub,
		consumers: make(map[string]*hlsConsumer),
		warm:      make(map[string]*hlsWarmSource),
		ctx:       ctx,
		cancel:    cancel,
		stop:      make(chan struct{}),
	}
	go m.janitor()
	return m
}

// Done is closed when the manager is closed, so external loops (the warm
// reconcile loop) stop at shutdown regardless of their own context.
func (m *HLSManager) Done() <-chan struct{} { return m.ctx.Done() }

func (m *HLSManager) janitor() {
	ticker := time.NewTicker(hlsIdleTimeout / 3)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case now := <-ticker.C:
			m.reapIdle(now)
		}
	}
}

func (m *HLSManager) reapIdle(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for url, c := range m.consumers {
		if _, warm := m.warm[url]; warm {
			continue
		}
		if !c.idle(now) {
			continue
		}
		c.detach()
		delete(m.consumers, url)
	}
}

func (m *HLSManager) getOrCreate(rtspURL string) *hlsConsumer {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil || m.hub == nil {
		return nil
	}
	return m.createOrCurrentLocked(rtspURL, m.hub.GetOrCreate(rtspURL))
}

// createOrCurrentLocked returns the consumer for rtspURL, creating it if absent
// and rebuilding it if the hub's source for the URL was replaced. The caller
// must hold m.mu and m.hub must be non-nil.
func (m *HLSManager) createOrCurrentLocked(rtspURL string, source *rtsp.Source) *hlsConsumer {
	if m.ctx.Err() != nil {
		return nil
	}
	video, audio := source.Tracks()
	previous := m.consumers[rtspURL]
	if previous != nil {
		decoderAvailable := previous.h264Decoder == nil && video != nil && video.Codec == "H264"
		if !decoderAvailable && !previous.retired() && previous.isAttachedTo(source, previous) {
			previous.touch()
			return previous
		}
		previous.detach()
	}
	c := newHLSConsumer(video, audio)
	if previous != nil {
		// Do not reuse a segment URL for a different picture after a
		// reconnect. The new camera clock and codec start a fresh window.
		previous.mu.Lock()
		c.history = append(c.history, previous.history...)
		c.history = append(c.history, previous.ring...)
		c.nextSegID = previous.nextSegID
		c.moofSeq = previous.moofSeq
		c.pendingDisc = c.nextSegID != 0
		c.discontinuitySequence = previous.discontinuitySequence
		for _, seg := range previous.ring {
			if seg.disc {
				c.discontinuitySequence++
			}
		}
		previous.mu.Unlock()
	}
	c.startupSource = source
	c.label = rtsp.SanitizeURL(rtspURL)
	c.attachToSource(source, c)
	audioCodec, audioRate := "none", 0
	if audio != nil {
		audioCodec, audioRate = audio.Codec, audio.ClockRate
	}
	slog.Info("HLS consumer attached", "stream", c.label,
		"hasVideoTrack", video != nil, "hasAudioTrack", audio != nil,
		"audioCodec", audioCodec, "audioRate", audioRate, "hlsAudioUsable", c.hasAudio)
	m.consumers[rtspURL] = c
	return c
}

// SetWarmURLs reconciles the kept-warm URL set to exactly desired: it warms
// newly-desired URLs, drops no-longer-desired ones (detaching their consumers),
// and refreshes any whose source was recreated by a stop/start. Keeping a
// consumer warm leaves its segment ring populated so the first viewer's
// playlist is served instantly. No-op without a hub or after Close.
func (m *HLSManager) SetWarmURLs(desired []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil || m.hub == nil {
		return
	}

	want := make(map[string]struct{}, len(desired))
	for _, u := range desired {
		want[u] = struct{}{}
		source := m.hub.GetOrCreate(u)
		if old := m.warm[u]; old != nil {
			c := m.consumers[u]
			if old.source == source && (c == nil || c.isAttachedTo(source, c)) {
				continue
			}
			old.cancel()
		}
		ctx, cancel := context.WithCancel(m.ctx)
		w := &hlsWarmSource{source: source, ctx: ctx, cancel: cancel}
		m.warm[u] = w
		go m.warmLoop(u, w)
	}

	// Remove those no longer desired.
	for u, w := range m.warm {
		if _, ok := want[u]; ok {
			continue
		}
		w.cancel()
		delete(m.warm, u)
		if c, ok := m.consumers[u]; ok {
			c.detach()
			delete(m.consumers, u)
		}
	}
}

// Wait for SDP or in-band parameters on each connection. A source can
// reconnect under the same URL with a different codec or media clock.
func (m *HLSManager) warmLoop(url string, w *hlsWarmSource) {
	for w.ctx.Err() == nil && w.source.WaitForVideoParams(w.ctx) {
		c := m.getOrCreateWarm(url, w)
		if c == nil {
			return
		}
		select {
		case <-w.ctx.Done():
			return
		case <-c.done:
		}
	}
}

func (m *HLSManager) getOrCreateWarm(url string, w *hlsWarmSource) *hlsConsumer {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.warm[url] != w || w.ctx.Err() != nil || m.hub.Get(url) != w.source {
		return nil
	}
	return m.createOrCurrentLocked(url, w.source)
}

// Playlist serves the live media playlist, lazily starting the consumer.
func (m *HLSManager) Playlist(rtspURL string) (string, bool) {
	c := m.getOrCreate(rtspURL)
	if c == nil {
		return "", false
	}
	return c.playlist(false)
}

// PlaylistWait serves the live playlist, holding the request until the
// Apple-minimum live window is ready or ctx is done. Native HLS clients
// (AVPlayer) treat an HTTP 503 on the playlist as fatal, so callers must wait
// out the cold warmup window rather than 503 a client that would never retry.
func (m *HLSManager) PlaylistWait(ctx context.Context, rtspURL string, highQuality bool) (string, bool) {
	m.mu.Lock()
	if ctx.Err() != nil || m.ctx.Err() != nil || m.hub == nil {
		m.mu.Unlock()
		return "", false
	}
	source := m.hub.GetOrCreate(rtspURL)
	lifetime := m.ctx
	if w := m.warm[rtspURL]; w != nil && w.source == source {
		lifetime = w.ctx
	}
	m.mu.Unlock()

	// A consumer created before DESCRIBE has no decoder. Wait for the
	// tracks and follow any reconnect within the same request deadline.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(lifetime, cancel)
	defer stop()
	for source.WaitForVideoParams(ctx) {
		m.mu.Lock()
		if ctx.Err() != nil || lifetime.Err() != nil || m.hub.Get(rtspURL) != source {
			m.mu.Unlock()
			return "", false
		}
		c := m.createOrCurrentLocked(rtspURL, source)
		m.mu.Unlock()
		if c == nil || c.h264Decoder == nil {
			return "", false
		}
		pl, ok := c.waitPlaylist(ctx, highQuality)
		if ok || ctx.Err() != nil {
			return pl, ok
		}
	}
	return "", false
}

// A late segment request must not restart a removed or disconnected camera.
func (m *HLSManager) mediaConsumer(rtspURL string) *hlsConsumer {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.consumers[rtspURL]
	if c == nil {
		return nil
	}
	c.touch()
	return c
}

// InitSegment serves the fMP4 init segment.
func (m *HLSManager) InitSegment(rtspURL, version string) ([]byte, string, bool) {
	c := m.mediaConsumer(rtspURL)
	if c == nil {
		return nil, "", false
	}
	return c.initSeg(version)
}

// Segment serves one media segment by its sequence id.
func (m *HLSManager) Segment(rtspURL string, id uint64) ([]byte, bool) {
	c := m.mediaConsumer(rtspURL)
	if c == nil {
		return nil, false
	}
	return c.segment(id)
}

// Close stops the janitor and detaches every consumer from its source.
func (m *HLSManager) Close() {
	m.stopOnce.Do(func() { close(m.stop) })
	m.cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	for url, c := range m.consumers {
		c.detach()
		delete(m.consumers, url)
	}
	for u, w := range m.warm {
		w.cancel()
		delete(m.warm, u)
	}
}
