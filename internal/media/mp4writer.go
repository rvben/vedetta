package media

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtpmpeg4audio"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4/seekablebuffer"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/h264au"
	"github.com/rvben/vedetta/internal/rtsp"
)

// ErrTimestampGap reports a video RTP timestamp discontinuity (forward jump of
// 2s or more, or a backward step that cannot be placed as a B-picture).
// Playback maps wall time to a media offset by subtraction. Substituting
// a guessed duration would compress the gap and shift every later frame.
// The last frame before the gap is in the segment when this
// is returned. Callers should close the segment and start a new one, which
// takes over the frame after the gap through TakeCarry and WriteCarry.
var ErrTimestampGap = errors.New("video RTP timestamp gap")

// ErrSegmentSplit reports that WriteVideo ended the segment on a frame
// boundary because the caller asked for it (SplitAtNextKeyframe,
// SplitAtNextFrame). What belongs to the next segment waits in TakeCarry for
// that segment's WriteCarry; every packet consumed so far of the frame being
// assembled travels with it.
var ErrSegmentSplit = errors.New("segment split on a frame boundary")

// A burst of packets can share a clock tick. Use picture order to
// partition queued audio and wall time to date the recording.
type pictureArrival struct {
	at    time.Time
	order uint64
	slice sliceKind
}

// VideoCarry is what one segment hands to the next when it is split: the
// keyframe it withheld, so the second file starts where the first one stops,
// and the depacketizer. A frame is only known to be complete once the frame
// after it has delivered a whole NAL unit, which can be several packets in,
// so the depacketizer goes along with everything it holds of that next frame.
// A split forced on a frame that is no keyframe carries no frame, and neither
// does a timestamp gap. Audio received alongside those packets follows them.
type VideoCarry struct {
	au       [][]byte
	duration uint32
	// ptsOffset and gap serve a writer that takes its own carry back: the
	// presentation offset of the picture being assembled, and the media time
	// between the end of the last sample and that picture.
	ptsOffset int32
	gap       uint64

	received pictureArrival
	sps, pps []byte
	audio    []timedAudio

	decoder          *rtsp.H264AccessUnitDecoder
	pendingTimestamp uint32
	pendingPicture   pictureArrival
}

// Received returns when the first packet of the carried keyframe arrived, or
// of the frame still being assembled when no keyframe is carried.
func (c *VideoCarry) Received() time.Time { return c.received.at }

const (
	// maxPendingPartSeconds bounds how much media time may sit in the GOP
	// buffer before it is written out. A stream that stops emitting keyframes
	// (or emits them far apart) would otherwise buffer an entire segment in
	// memory, since a part is normally only flushed on the next keyframe.
	maxPendingPartSeconds = 4
	// maxPendingPartBytes bounds the same buffer by size, which is what
	// catches a high-bitrate stream well before the duration ceiling.
	maxPendingPartBytes = 8 << 20
	// Bound both the search for a late picture and the tail kept at a
	// fragment boundary.
	maxReorderSamples = 16
)

// cappedPart describes a part written out because the GOP buffer reached its
// duration ceiling, until the next frame shows whether a keyframe was due.
type cappedPart struct {
	buffered time.Duration
	samples  int
}

// SegmentWriter writes RTP packets into an fMP4 file.
// Video and audio samples are buffered per GOP (group of pictures) and flushed
// as a single fMP4 Part when a new keyframe arrives or the segment is closed.
// This produces one moof+mdat per GOP instead of per frame, which is essential
// for smooth HLS byte-range playback.
type SegmentWriter struct {
	mu       sync.Mutex
	path     string
	dir      *os.Root // borrowed from the recording consumer
	f        *os.File
	playback *HLSCache
	index    *recordingIndex

	videoTrackID int
	audioTrackID int

	h264Format  *format.H264
	h264Decoder *rtsp.H264AccessUnitDecoder
	videoSPS    []byte
	videoPPS    []byte

	aacFormat      *format.MPEG4Audio
	audioRTPRate   int
	aacDecoder     *rtpmpeg4audio.Decoder
	aacConfig      *mpeg4audio.AudioSpecificConfig
	recordingAudio *recordingAudio
	audioClock     recordingAudioClock
	aacFragment    *aacFragment
	audioErr       error
	queuedAudio    []timedAudio
	audioAfterGap  bool // the next audio is the first with a picture after a gap

	audioCommittedThrough uint64 // last picture whose audio overflowed into this file
	deferredAudio         []*fmp4.PartTrack
	audioSpill            *os.File
	spilledBytes          int64
	spillErr              error // the segment ends in a partial fragment and takes no more

	initWritten       bool
	seqNum            uint32
	videoDTS          uint64
	videoPTSOffset    int32 // presentation time of the decoder's buffered picture relative to videoDTS
	canReorder        bool
	lastVideoDuration uint32
	audioDTS          uint64
	startTime         time.Time
	firstSampleTime   time.Time // wall time of the keyframe that opened the file
	hasAudio          bool
	videoTimeScale    uint32
	audioTimeScale    uint32

	// First packet arrivals for the incoming timestamp and the preceding
	// buffered picture. Incomplete fragments can separate them by several frames.
	pendingVideoTimestamp uint32
	pendingVideoInterval  uint32
	holdingVideo          bool
	heldVideoUnit         [][]byte // nil when waiting to time a lost picture
	pendingPicture        pictureArrival
	prevVideoTimestamp    uint32
	prevPicture           pictureArrival
	skipDecoderFlush      bool
	splitRequested        bool
	splitAnyFrame         bool
	carry                 *VideoCarry

	// GOP buffering: accumulate samples until next keyframe
	pendingVideoSamples []*fmp4.Sample
	pendingAudioSamples []*fmp4.Sample
	pendingVideoDTS     uint64 // base decode time for pending video GOP
	pendingAudioDTS     uint64 // base decode time for pending audio
	pendingBytes        int    // payload bytes buffered but not yet marshaled
	onVideoFlush        func(start, end time.Time)
	flushedVideoDTS     uint64 // video media time actually marshaled to the file
	cappedPart          *cappedPart
	lateKeyframeLogged  bool
}

// NewSegmentWriter creates a new fMP4 segment writer.
func NewSegmentWriter(path string, video, audio *rtsp.TrackInfo) (*SegmentWriter, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("create segment file: %w", err)
	}

	return newSegmentWriter(nil, f, path, video, audio)
}

func newSegmentWriter(dir *os.Root, f *os.File, path string, video, audio *rtsp.TrackInfo) (*SegmentWriter, error) {
	sw := &SegmentWriter{
		dir:            dir,
		path:           path,
		f:              f,
		videoTrackID:   1,
		audioTrackID:   2,
		startTime:      time.Now(),
		videoTimeScale: 90000,
		audioTimeScale: 90000,
	}

	if video != nil && video.Codec == "H264" {
		sw.videoSPS = video.SPS
		sw.videoPPS = video.PPS

		sw.h264Format = &format.H264{
			PayloadTyp:        96,
			PacketizationMode: 1,
			SPS:               video.SPS,
			PPS:               video.PPS,
		}
		dec, err := sw.h264Format.CreateDecoder()
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("create H264 decoder: %w", err)
		}
		sw.h264Decoder = rtsp.NewH264AccessUnitDecoder(dec)
	}

	if audio != nil && audio.Codec == "AAC" && audio.ClockRate <= 0 {
		sw.failAudio(fmt.Errorf("invalid AAC clock rate: %d", audio.ClockRate))
	} else if audio != nil && audio.Codec == "AAC" {
		sw.hasAudio = true
		sw.audioTimeScale = uint32(audio.ClockRate)
		sw.audioRTPRate = audio.ClockRate
		if audio.AACRTPRate > 0 {
			sw.audioRTPRate = audio.AACRTPRate
		}

		channels := audio.ChannelCount
		if channels <= 0 {
			channels = 1
		}
		channelConfig := uint8(channels)
		if channels == 8 {
			channelConfig = 7
		}

		sw.aacFormat = &format.MPEG4Audio{
			PayloadTyp: 97,
			Config: &mpeg4audio.AudioSpecificConfig{
				Type:          mpeg4audio.ObjectTypeAACLC,
				SampleRate:    audio.ClockRate,
				ChannelConfig: channelConfig,
			},
			SizeLength:       13,
			IndexLength:      3,
			IndexDeltaLength: 3,
		}
		dec, err := sw.aacFormat.CreateDecoder()
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("create AAC decoder: %w", err)
		}
		sw.aacDecoder = dec

		sw.aacConfig = &mpeg4audio.AudioSpecificConfig{
			Type:          mpeg4audio.ObjectTypeAACLC,
			SampleRate:    audio.ClockRate,
			ChannelConfig: channelConfig,
		}
	}

	if audio != nil && (audio.Codec == "PCMA" || audio.Codec == "PCMU") {
		r, err := newRecordingAudio(audio)
		if err != nil {
			sw.failAudio(err)
		} else {
			sw.recordingAudio = r
			sw.hasAudio = true
			sw.audioTimeScale = recordingAudioRate
			sw.audioRTPRate = audio.ClockRate
			sw.aacConfig = &mpeg4audio.AudioSpecificConfig{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: recordingAudioRate, ChannelConfig: 1}
		}
	}
	if audio != nil && audio.Codec != "AAC" && audio.Codec != "PCMA" && audio.Codec != "PCMU" {
		sw.failAudio(fmt.Errorf("unsupported recording audio codec: %s", audio.Codec))
	}
	return sw, nil
}

// WriteVideo processes a video RTP packet into the fMP4 segment.
func (sw *SegmentWriter) WriteVideo(pkt *rtp.Packet) error {
	return sw.writeVideoAt(pkt, time.Now())
}

func (sw *SegmentWriter) writeVideoAt(pkt *rtp.Packet, received time.Time) error {
	if sw.h264Decoder == nil {
		return nil
	}
	// The recording consumer recovers from malformed packets.
	if pkt == nil {
		panic("nil H264 RTP packet")
	}

	sw.mu.Lock()
	defer sw.mu.Unlock()

	if sw.spillErr != nil {
		return sw.spillErr
	}
	// Positive offsets bridge lost pictures and are consumed before timing
	// the next intact picture. Only a reorder offset affects slice detection.
	reorderOffset := uint32(min(sw.videoPTSOffset, 0))
	if sw.pendingPicture.order == 0 || pkt.Timestamp != sw.pendingVideoTimestamp {
		if sw.pendingPicture.order != 0 {
			// A picture can lose its first slice and never enter the
			// decoder's buffer. Its timestamp still measures a frame
			// interval for the final picture if the stream ends here.
			sw.pendingVideoInterval = pkt.Timestamp - sw.pendingVideoTimestamp + reorderOffset
		}
		if ts, ok := sw.h264Decoder.BufferedTimestamp(); !sw.holdingVideo && ok && ts == sw.pendingVideoTimestamp {
			sw.prevVideoTimestamp, sw.prevPicture = ts, sw.pendingPicture
		}
		sw.pendingVideoTimestamp = pkt.Timestamp
		sw.pendingPicture = pictureArrival{at: received, order: sw.pendingPicture.order + 1}
	}
	if sw.pendingPicture.slice == sliceUnknown {
		checkB := sw.canReorder && int32(pkt.Timestamp-sw.prevVideoTimestamp+reorderOffset) < 0
		if sw.hasAudio || checkB {
			sw.pendingPicture.slice = firstSlice(pkt.Payload, checkB)
		}
	}
	// A slice header can settle a held picture even while the decoder
	// still needs more packets for the incoming one.
	au, rtpTimestamp, decodeErr := sw.h264Decoder.Decode(pkt)
	if sw.holdingVideo {
		// If the delimiter's picture never delivers a slice, keep the
		// held picture until a later one can settle its duration.
		ts, ok := sw.h264Decoder.BufferedTimestamp()
		if !ok || ts != pkt.Timestamp {
			return nil
		}
		au, rtpTimestamp = sw.heldVideoUnit, sw.prevVideoTimestamp
		sw.heldVideoUnit, sw.holdingVideo = nil, false
	} else if errors.Is(decodeErr, rtsp.ErrIncompleteH264AccessUnit) {
		if !sw.initWritten {
			sw.discardAudioBefore(sw.pendingPicture.order)
			return nil
		}
	} else if decodeErr != nil || len(au) == 0 {
		return nil
	}
	keyframe := h264.IsRandomAccess(h264au.DropSEI(au))
	if !sw.initWritten && !keyframe {
		// Learn parameter sets while waiting for an IDR. There is no
		// recording timeline to interrupt until the first picture.
		return sw.writeVideoAccessUnit(au, 0, sw.prevPicture)
	}
	if au != nil {
		sw.bridgeVideoLoss()
	}
	sampleDuration, nextOffset := sw.videoTiming(au, rtpTimestamp, pkt.Timestamp, keyframe)
	if sw.holdingVideo {
		return nil
	}
	if au == nil {
		// Keep the elapsed time provisional until an intact picture
		// arrives. Consecutive losses can add up to a discontinuity.
		if (sampleDuration == 0 && nextOffset == 0) ||
			(sampleDuration > 0 && sw.lastVideoDuration+sampleDuration >= sw.videoTimeScale*2) {
			return sw.timestampGap(rtpTimestamp, 0)
		}
		sw.videoPTSOffset = int32(sampleDuration) + nextOffset
		return sw.flushAudioBefore(sw.pendingPicture.order)
	}
	if sampleDuration == 0 {
		// The frame that just left the depacketizer is the last one before the
		// discontinuity. It is a real frame and ends this segment, shown for
		// as long as the frame before it, exactly as Close ends a segment on
		// the frame it flushes; the gap itself is never given a duration. The
		// decoder holds every packet received so far of the first frame after
		// the discontinuity, so it moves to the next segment and Close must
		// not flush it into this file.
		gap := sw.timestampGap(rtpTimestamp, sw.lastVideoDuration)
		if err := sw.writeVideoAccessUnit(au, sw.lastVideoDuration, sw.prevPicture); err != nil {
			return errors.Join(gap, err)
		}
		return gap
	}

	// A stalled picture whose audio has already drained belongs to this
	// file. Keep the split pending for the next eligible boundary.
	if sw.splitRequested && sw.initWritten && (keyframe || sw.splitAnyFrame) &&
		sw.prevPicture.order > sw.audioCommittedThrough {
		// The decoder already holds the start of the next frame, so it moves
		// to the next segment and Close must not flush it into this file.
		carry := &VideoCarry{
			received: sw.pendingPicture,
			decoder:  sw.h264Decoder, pendingTimestamp: sw.pendingVideoTimestamp, pendingPicture: sw.pendingPicture,
			ptsOffset: nextOffset,
		}
		if keyframe {
			carry.au, carry.duration, carry.received = au, sampleDuration, sw.prevPicture
			carry.sps, carry.pps, _ = h264au.TrackParameterSets(au, sw.videoSPS, sw.videoPPS)
		} else if err := sw.writeVideoAccessUnit(au, sampleDuration, sw.prevPicture); err != nil {
			return err
		}
		sw.setCarry(carry)
		return ErrSegmentSplit
	}
	err := sw.writeVideoAccessUnit(au, sampleDuration, sw.prevPicture)
	sw.videoPTSOffset = nextOffset
	return err
}

func (sw *SegmentWriter) setCarry(c *VideoCarry) {
	// Audio can arrive between fragments of the first picture of the
	// next file. Partition by the first packet of that picture.
	i := len(sw.queuedAudio)
	for i > 0 && sw.queuedAudio[i-1].picture >= c.received.order {
		i--
	}
	c.audio = sw.queuedAudio[i:]
	sw.queuedAudio = sw.queuedAudio[:i:i]
	sw.carry = c
	sw.skipDecoderFlush = true
}

// timestampGap ends the segment before the incoming picture. The picture ahead
// of it has rtpTimestamp and is shown for duration ticks, which is zero when
// that picture was lost. Called with sw.mu held.
func (sw *SegmentWriter) timestampGap(rtpTimestamp, duration uint32) error {
	sw.setCarry(&VideoCarry{
		received: sw.pendingPicture,
		decoder:  sw.h264Decoder, pendingTimestamp: sw.pendingVideoTimestamp, pendingPicture: sw.pendingPicture,
		gap: uint64(max(sw.timeSince(rtpTimestamp)+int64(max(sw.videoPTSOffset, 0))-int64(duration), 0)),
	})
	return ErrTimestampGap
}

// timeSince returns the media time between the picture with rtpTimestamp and
// the incoming one. The RTP clock measures it exactly, and audio keeps to the
// same clock, but a camera that restarts or sets its clock makes it jump. The
// arrival times show that, and replace a step they disagree with by more than
// the network can delay a packet.
func (sw *SegmentWriter) timeSince(rtpTimestamp uint32) int64 {
	scale := int64(sw.videoTimeScale)
	arrival := int64(sw.pendingPicture.at.Sub(sw.prevPicture.at).Seconds() * float64(scale))
	step := int64(sw.pendingVideoTimestamp - rtpTimestamp)
	if step < arrival-scale || step > arrival+scale {
		return arrival
	}
	return step
}

// SplitAtNextKeyframe asks WriteVideo to withhold the next keyframe whose
// audio can still move with it and return ErrSegmentSplit. It reports false
// when there is no H.264 track or no keyframe has opened the file yet.
func (sw *SegmentWriter) SplitAtNextKeyframe() bool {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.h264Decoder == nil || !sw.initWritten {
		return false
	}
	sw.splitRequested = true
	return true
}

// SplitAtNextFrame asks WriteVideo to end the segment at the next frame
// boundary whatever the frame is: a keyframe is withheld for the next segment,
// any other frame is written here first. It reports false as
// SplitAtNextKeyframe does.
func (sw *SegmentWriter) SplitAtNextFrame() bool {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.h264Decoder == nil || !sw.initWritten {
		return false
	}
	sw.splitRequested, sw.splitAnyFrame = true, true
	return true
}

// TakeCarry returns what the WriteVideo call that returned ErrSegmentSplit or
// ErrTimestampGap left for the next segment, once.
func (sw *SegmentWriter) TakeCarry() *VideoCarry {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	c := sw.carry
	sw.carry = nil
	return c
}

// WriteCarry continues the previous segment's stream in this one: it writes
// the keyframe withheld there, if any, as this segment's first sample, with
// the arrival time and duration it had, and goes on with the frame being
// assembled in the depacketizer that came along.
func (sw *SegmentWriter) WriteCarry(c *VideoCarry) error {
	if c == nil {
		return nil
	}
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if c.sps != nil && c.pps != nil {
		sw.videoSPS, sw.videoPPS = c.sps, c.pps
	}
	sw.h264Decoder = c.decoder
	if sw.hasAudio {
		sw.queuedAudio = c.audio
	}
	sw.pendingVideoTimestamp, sw.pendingPicture = c.pendingTimestamp, c.pendingPicture
	if len(c.au) == 0 {
		return nil
	}
	return sw.writeVideoAccessUnit(c.au, c.duration, c.received)
}

// Resume takes back the carry this writer left with ErrSegmentSplit or
// ErrTimestampGap when there is no next segment to give it to, and goes on in
// the same file. After a split the file is the one it would have been without.
// Across a timestamp gap the last picture stays on screen until the next one,
// so the file keeps media time and wall time equal; frames after the gap that
// refer to a lost picture show errors until the next keyframe.
func (sw *SegmentWriter) Resume(c *VideoCarry) error {
	if c == nil {
		return nil
	}
	sw.mu.Lock()
	defer sw.mu.Unlock()
	sw.skipDecoderFlush = false
	sw.splitRequested, sw.splitAnyFrame = false, false
	sw.queuedAudio = append(sw.queuedAudio, c.audio...)
	var err error
	if len(c.au) != 0 {
		err = sw.writeVideoAccessUnit(c.au, c.duration, c.received)
	}
	if c.gap != 0 {
		// The audio ahead of the gap keeps its place there.
		err = sw.flushAudioBefore(c.received.order)
		sw.skipVideoTime(c.gap)
		sw.audioAfterGap = true
	}
	sw.videoPTSOffset = c.ptsOffset
	return err
}

// writeVideoAccessUnit writes one timestamp-coalesced H.264 frame. sw.mu must
// be held by the caller.
func (sw *SegmentWriter) writeVideoAccessUnit(au [][]byte, sampleDuration uint32, arrival pictureArrival) error {

	// Strip SEI before muxing. A recorded clip is replayed by the same strict
	// decoders that reject junk SEI live (an iPhone opening an event clip runs
	// the identical VideoToolbox path), so the file on disk carries the same
	// normalized bitstream the live transports serve. See h264au.DropSEI.
	au = h264au.DropSEI(au)
	if len(au) == 0 {
		return nil
	}

	// Update SPS/PPS from in-band parameters
	sw.videoSPS, sw.videoPPS, _ = h264au.TrackParameterSets(au, sw.videoSPS, sw.videoPPS)

	// Write the init segment on first keyframe
	if !sw.initWritten {
		if !h264.IsRandomAccess(au) {
			sw.discardAudioBefore(sw.pendingPicture.order)
			return nil
		}
		if sw.videoSPS == nil || sw.videoPPS == nil {
			return nil
		}
		if err := sw.writeInit(); err != nil {
			return err
		}
		sw.initWritten = true
		var sps h264.SPS
		if sps.Unmarshal(sw.videoSPS) == nil && sps.ProfileIdc != 66 {
			sw.canReorder = sps.VUI == nil || sps.VUI.BitstreamRestriction == nil ||
				sps.VUI.BitstreamRestriction.MaxNumReorderFrames > 0
		}
		sw.firstSampleTime = arrival.at
		sw.discardAudioBefore(arrival.order)
	}

	if sampleDuration == 0 {
		sampleDuration = sw.videoTimeScale / 30
	}

	avcc, err := h264.AVCC(au).Marshal()
	if err != nil {
		return fmt.Errorf("fill H264 sample: %w", err)
	}
	sample := &fmp4.Sample{
		Duration:        sampleDuration,
		PTSOffset:       sw.videoPTSOffset,
		IsNonSyncSample: !h264.IsRandomAccess(au),
		Payload:         avcc,
	}

	sw.reportLateKeyframe(au)

	// If the stalled keyframe arrives, only the previous GOP's video
	// can precede its audio. If the keyframe was lost, release that
	// audio with the old GOP before the next keyframe starts.
	if !sample.IsNonSyncSample && arrival.order <= sw.audioCommittedThrough {
		if err := sw.flushPart(len(sw.pendingVideoSamples), 0); err != nil {
			return err
		}
	}
	// A full spill can leave no audio in memory to trigger a flush.
	// Resolve it even when a delimiter precedes a delta picture.
	if sw.audioCommittedThrough != 0 && arrival.order >= sw.audioCommittedThrough {
		if err := sw.flushDeferredAudio(); err != nil {
			return err
		}
		sw.audioCommittedThrough = 0
	}
	if !sample.IsNonSyncSample && len(sw.pendingVideoSamples) > 0 {
		if err := sw.flushGOP(); err != nil {
			return err
		}
	}

	// The completed picture owns the audio up to the first packet of
	// the next one. Release it before advancing the video clock so that
	// late audio starts at its arrival position. Close has no next picture.
	if len(sw.queuedAudio) > 0 {
		cut := sw.pendingPicture.order
		if arrival.order == cut {
			cut = 0
		}
		if err := sw.flushAudioBefore(cut); err != nil {
			return err
		}
	}

	// Start tracking base DTS for this GOP if this is the first sample
	if len(sw.pendingVideoSamples) == 0 {
		sw.pendingVideoDTS = sw.videoDTS
	}

	sw.pendingVideoSamples = append(sw.pendingVideoSamples, sample)
	sw.pendingBytes += len(sample.Payload)
	sw.videoDTS += uint64(sample.Duration)
	sw.lastVideoDuration = sample.Duration

	return sw.capPendingPart()
}

// reportLateKeyframe warns, once per segment, when the frame that follows a
// part capped at the duration ceiling is not a keyframe: only then was a GOP
// cut short. A camera whose keyframe interval equals the ceiling reaches it on
// the last frame of every GOP, and the part written there is the whole GOP.
// Called with sw.mu held.
func (sw *SegmentWriter) reportLateKeyframe(au [][]byte) {
	capped := sw.cappedPart
	sw.cappedPart = nil
	if capped == nil || sw.lateKeyframeLogged || h264.IsRandomAccess(au) {
		return
	}
	sw.lateKeyframeLogged = true
	slog.Warn("no keyframe within the expected interval, wrote a partial GOP",
		"path", sw.path,
		"buffered", capped.buffered.Round(time.Millisecond),
		"samples", capped.samples,
	)
}

// capPendingPart writes the buffered samples out early when the GOP buffer
// grows past its duration or byte ceiling. fMP4 parts that begin on a
// non-keyframe are legal: mp4reader derives seek points from per-sample sync
// flags (tfhd default_sample_flags / trun sample flags), not from fragment
// boundaries, so an extra part only extends the current HLS segment instead of
// starting one. Called with sw.mu held.
func (sw *SegmentWriter) capPendingPart() error {
	if len(sw.pendingVideoSamples) == 0 && len(sw.pendingAudioSamples) == 0 {
		return nil
	}

	overBytes := sw.pendingBytes >= maxPendingPartBytes
	overTime := false
	if len(sw.pendingVideoSamples) > 0 && sw.videoTimeScale > 0 {
		buffered := sw.videoDTS - sw.pendingVideoDTS
		overTime = buffered >= uint64(sw.videoTimeScale)*maxPendingPartSeconds
	}
	if !overBytes && !overTime {
		return nil
	}

	if overTime {
		sw.cappedPart = &cappedPart{
			buffered: time.Duration(sw.videoDTS-sw.pendingVideoDTS) * time.Second / time.Duration(sw.videoTimeScale),
			samples:  len(sw.pendingVideoSamples),
		}
	}

	return sw.flushVideoPrefix(false)
}

// WriteAudio queues an immutable RTP packet from the source fan-out.
// The caller must not reuse it while the writer holds it.
func (sw *SegmentWriter) WriteAudio(pkt *rtp.Packet) error {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.spillErr != nil {
		return sw.spillErr
	}
	if !sw.hasAudio || sw.audioErr != nil || pkt == nil || len(pkt.Payload) == 0 || sw.pendingPicture.order == 0 {
		return nil
	}
	if r := sw.recordingAudio; r != nil && (r.encoder == nil || len(pkt.Payload) > 8192 || pkt.PayloadType != r.track.PayloadType) {
		return nil
	}
	// A split can be requested while the matching picture is buffered.
	// Keep audio with it until its destination is known. Two seconds
	// at 96 kHz span 188 AAC frames.
	const maxPackets, maxPacketSize = 256, 16 << 10
	if len(sw.queuedAudio) < maxPackets && pkt.MarshalSize() <= maxPacketSize {
		sw.queuedAudio = append(sw.queuedAudio, timedAudio{packet: pkt, picture: sw.pendingPicture.order})
		return nil
	}
	// A stalled camera can still send audio. Preserve it in the
	// open file when the next boundary cannot be settled in time.
	if !sw.initWritten {
		return nil
	}
	// A delimiter or parameter sets can precede the first slice by
	// the entire stall. Until that slice arrives a keyframe is possible.
	boundary := sw.pendingPicture
	ts, buffered := sw.h264Decoder.BufferedTimestamp()
	partial := buffered && ts != sw.pendingVideoTimestamp
	bufferedIDR := partial && sw.prevPicture.slice == sliceIDR
	if bufferedIDR {
		boundary = sw.prevPicture
	}
	if boundary.slice.mayStartGOP() && boundary.order > sw.audioCommittedThrough {
		if err := sw.flushAudioBefore(boundary.order); err != nil {
			return err
		}
		// A pending B-picture still needs the preceding decode slots.
		// Keep them mutable until the picture leaves the decoder.
		videoCount := len(sw.pendingVideoSamples)
		if sw.canReorder && !bufferedIDR && (partial || boundary.slice == sliceUnknown) {
			videoCount = 0
		}
		if err := sw.flushPart(videoCount, len(sw.pendingAudioSamples)); err != nil {
			return err
		}
	}
	sw.audioCommittedThrough = sw.pendingPicture.order
	if err := sw.flushAudioBefore(0); err != nil {
		return err
	}
	return sw.writeAudio(pkt)
}

// writeAudio muxes a packet once the opening picture is known, with sw.mu held.
func (sw *SegmentWriter) writeAudio(pkt *rtp.Packet) error {
	if sw.audioErr != nil {
		return nil
	}
	if sw.recordingAudio != nil {
		return sw.writeG711Audio(pkt)
	}
	return sw.writeAAC(pkt)
}

// StartTime returns the wall-clock time recording actually began: the arrival
// of the keyframe that opened the file. Falls back to the writer's creation
// time when no sample has been written yet.
func (sw *SegmentWriter) StartTime() time.Time {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if !sw.firstSampleTime.IsZero() {
		return sw.firstSampleTime
	}
	if sw.pendingPicture.order != 0 {
		return sw.pendingPicture.at
	}
	return sw.startTime
}

// HasMedia reports whether a video sample has been accepted into the segment.
// A writer that is still waiting for its opening keyframe holds no media, so
// closing it would produce an empty file rather than preserve anything.
func (sw *SegmentWriter) HasMedia() bool {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return !sw.firstSampleTime.IsZero()
}

// FlushedDuration returns the video media time that has actually reached the
// file. It lags the writer's total whenever a flush fails, which lets a caller
// describe a truncated segment without claiming coverage that was never
// written. Returns 0 when no video sample has been marshaled.
func (sw *SegmentWriter) FlushedDuration() time.Duration {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.flushedDuration()
}

func (sw *SegmentWriter) flushedDuration() time.Duration {
	if sw.videoTimeScale == 0 || sw.flushedVideoDTS == 0 {
		return 0
	}
	return ticksDuration(sw.flushedVideoDTS, sw.videoTimeScale)
}

// ticksDuration converts ticks of a clock that runs at scale per second. Whole
// seconds go first: the ticks times a billion pass 64 bits after 57 hours at
// 90 kHz.
func ticksDuration(ticks uint64, scale uint32) time.Duration {
	seconds, rest := ticks/uint64(scale), ticks%uint64(scale)
	return time.Duration(seconds)*time.Second + time.Duration(rest)*time.Second/time.Duration(scale)
}

// Close finalizes the segment and returns its duration: the media time written
// to the video track when samples exist (wall-clock age would overstate it
// whenever the stream stalled), else wall time since creation.
func (sw *SegmentWriter) Close() (time.Duration, error) {
	sw.mu.Lock()
	flushErr := sw.finishHeldVideo()
	lastVideoDuration := sw.lastVideoDuration
	sw.mu.Unlock()
	if lastVideoDuration == 0 {
		lastVideoDuration = sw.videoTimeScale / 30
	}
	if flushErr == nil && sw.h264Decoder != nil && !sw.skipDecoderFlush {
		if au, ts, err := sw.h264Decoder.Flush(); err != nil {
			flushErr = err
		} else if len(au) > 0 {
			sw.mu.Lock()
			sw.bridgeVideoLoss()
			arrival := sw.pendingPicture
			if ts != sw.pendingVideoTimestamp {
				arrival = sw.prevPicture
			} else if sw.pendingVideoInterval > 0 {
				lastVideoDuration = min(lastVideoDuration, sw.pendingVideoInterval)
			}
			flushErr = sw.writeVideoAccessUnit(au, lastVideoDuration, arrival)
			sw.mu.Unlock()
		}
	}

	sw.mu.Lock()
	defer sw.mu.Unlock()

	if sw.initWritten && len(sw.queuedAudio) > 0 {
		flushErr = errors.Join(flushErr, sw.flushAudioBefore(0))
	}
	sw.finishRecordingAudio()
	sw.queuedAudio = nil

	// Flush any remaining buffered samples. This is the only write for the
	// last GOP of the segment, so its failure must reach the caller: silently
	// dropping it registers a truncated file as a complete segment.
	gopErr := sw.flushDeferredAudio()
	if gopErr == nil {
		gopErr = sw.flushGOP()
	}

	duration := time.Since(sw.startTime)
	if sw.videoDTS > 0 && sw.videoTimeScale > 0 {
		duration = ticksDuration(sw.videoDTS, sw.videoTimeScale)
	}

	var errs []error
	if gopErr != nil {
		errs = append(errs, fmt.Errorf("flush final GOP: %w", gopErr))
	}
	var key string
	if sw.index != nil && sw.playback != nil {
		key = sw.playback.indexKey(sw.f, sw.index.info)
	}
	if err := sw.f.Close(); err != nil {
		errs = append(errs, fmt.Errorf("close segment: %w", err))
	}
	if flushErr != nil {
		errs = append(errs, fmt.Errorf("flush final video access unit: %w", flushErr))
	}

	if key != "" && len(errs) == 0 {
		sw.playback.saveClosedIndex(key, sw.index)
	}
	return duration, errors.Join(errs...)
}

// CloseFlushed ends the segment with the media that already reached the file,
// and returns the duration of its video. It is for a caller that cannot trust
// the samples still in memory: those are dropped.
func (sw *SegmentWriter) CloseFlushed() (time.Duration, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if r := sw.recordingAudio; r != nil && r.encoder != nil {
		r.encoder.Close()
		r.encoder = nil
	}
	var spillErr error
	if sw.audioSpill != nil {
		spillErr = sw.audioSpill.Close()
		sw.audioSpill = nil
	}
	return sw.flushedDuration(), errors.Join(sw.f.Close(), spillErr)
}

func (sw *SegmentWriter) flushGOP() error {
	return sw.flushPart(len(sw.pendingVideoSamples), len(sw.pendingAudioSamples))
}

// Commit only the samples that reached disk. The remaining samples may
// still need their decode times adjusted when a B-picture arrives.
func (sw *SegmentWriter) flushPart(videoCount, audioCount int) error {
	if sw.spillErr != nil {
		return sw.spillErr
	}
	// Only the preceding picture may pass the audio waiting for its IDR.
	if audioCount > 0 {
		if err := sw.flushDeferredAudio(); err != nil {
			return err
		}
	}
	var tracks []*fmp4.PartTrack

	if videoCount > 0 {
		if sw.canReorder {
			scheduleDecode(sw.pendingVideoSamples[:videoCount])
		}
		tracks = append(tracks, &fmp4.PartTrack{
			ID:       sw.videoTrackID,
			BaseTime: sw.pendingVideoDTS,
			Samples:  sw.pendingVideoSamples[:videoCount],
		})
	}

	if audioCount > 0 {
		tracks = append(tracks, &fmp4.PartTrack{
			ID:       sw.audioTrackID,
			BaseTime: sw.pendingAudioDTS,
			Samples:  sw.pendingAudioSamples[:audioCount],
		})
	}

	if len(tracks) == 0 {
		return nil
	}

	if err := sw.writePart(tracks); err != nil {
		return err
	}
	sw.pendingVideoSamples = sw.consumeSamples(sw.pendingVideoSamples, videoCount, &sw.pendingVideoDTS)
	sw.pendingAudioSamples = sw.consumeSamples(sw.pendingAudioSamples, audioCount, &sw.pendingAudioDTS)
	if videoCount != 0 {
		sw.flushedVideoDTS = sw.pendingVideoDTS
		if sw.onVideoFlush != nil && !sw.firstSampleTime.IsZero() {
			sw.onVideoFlush(sw.firstSampleTime, sw.firstSampleTime.Add(sw.flushedDuration()))
		}
	}
	return nil
}

// writeFragment writes part to w in a single call. Part.Marshal issues a write
// per header field and seeks back to fill in box sizes, which on a file is
// hundreds of system calls per GOP.
func writeFragment(w io.Writer, part *fmp4.Part) error {
	size := 1024
	for _, track := range part.Tracks {
		for _, s := range track.Samples {
			size += 16 + len(s.Payload) // a trun entry is at most 16 bytes
		}
	}
	var buf seekablebuffer.Buffer
	buf.Grow(size)
	if err := part.Marshal(&buf); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

// appendWhole appends what write produces, or leaves the segment as it was.
// Readers walk the file box by box, so a partial fragment would hide every
// one written after it. A segment that cannot be restored takes no more media.
func (sw *SegmentWriter) appendWhole(write func() error) error {
	end, err := sw.f.Seek(0, io.SeekCurrent)
	if err != nil {
		return fmt.Errorf("locate segment end: %w", err)
	}
	if err = write(); err == nil {
		return nil
	}
	undo := sw.f.Truncate(end)
	if undo == nil {
		_, undo = sw.f.Seek(end, io.SeekStart)
	}
	if undo != nil {
		sw.spillErr = errors.Join(err, fmt.Errorf("remove partial write: %w", undo))
		return sw.spillErr
	}
	return err
}

func (sw *SegmentWriter) writePart(tracks []*fmp4.PartTrack) error {
	part := fmp4.Part{SequenceNumber: sw.seqNum, Tracks: tracks}
	if err := sw.appendWhole(func() error { return writeFragment(sw.f, &part) }); err != nil {
		sw.index = nil
		return fmt.Errorf("marshal fmp4 GOP: %w", err)
	}
	if sw.index != nil {
		sw.indexPart(tracks)
	}
	sw.seqNum++
	return nil
}

func (sw *SegmentWriter) flushDeferredAudio() error {
	if sw.spillErr != nil {
		return sw.spillErr
	}
	if sw.audioSpill != nil {
		if err := sw.flushAudioSpill(); err != nil {
			return err
		}
	}
	return sw.drainDeferredAudio(sw.writePart)
}

func (sw *SegmentWriter) drainDeferredAudio(write func([]*fmp4.PartTrack) error) error {
	for len(sw.deferredAudio) > 0 {
		track := sw.deferredAudio[0]
		if err := write([]*fmp4.PartTrack{track}); err != nil {
			return err
		}
		sw.consumeSamples(track.Samples, len(track.Samples), &track.BaseTime)
		sw.deferredAudio[0] = nil
		sw.deferredAudio = sw.deferredAudio[1:]
	}
	return nil
}

func (sw *SegmentWriter) consumeSamples(samples []*fmp4.Sample, count int, base *uint64) []*fmp4.Sample {
	for _, s := range samples[:count] {
		*base += uint64(s.Duration)
		sw.pendingBytes -= len(s.Payload)
	}
	if count == len(samples) {
		return nil
	}
	clear(samples[:count])
	return samples[count:]
}

func (sw *SegmentWriter) writeInit() error {
	init := fmp4.Init{
		Tracks: []*fmp4.InitTrack{
			{
				ID:        sw.videoTrackID,
				TimeScale: sw.videoTimeScale,
				Codec: &codecs.H264{
					SPS: sw.videoSPS,
					PPS: sw.videoPPS,
				},
			},
		},
	}

	if sw.hasAudio && sw.aacConfig != nil {
		init.Tracks = append(init.Tracks, &fmp4.InitTrack{
			ID:        sw.audioTrackID,
			TimeScale: sw.audioTimeScale,
			Codec: &codecs.MPEG4Audio{
				Config: *sw.aacConfig,
			},
		})
	}

	if err := sw.appendWhole(func() error { return init.Marshal(sw.f) }); err != nil {
		sw.playback = nil
		return err
	}
	if sw.playback != nil {
		sw.startIndex(init.Tracks)
	}
	return nil
}
