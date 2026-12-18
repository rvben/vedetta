package stream

import (
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/bluenviron/gortsplib/v5/pkg/format/rtpmpeg4audio"
	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/aac"
	"github.com/rvben/vedetta/internal/opus"
	"github.com/rvben/vedetta/internal/rtsp"
)

const (
	// Opus always runs on a 48 kHz RTP clock, whatever the PCM rate (RFC 7587).
	opusClockRate  = 48000
	opusFrameTicks = opusClockRate / opus.FramesPerSecond

	// maxOpusGapSeconds bounds how much missing audio is represented as a gap.
	// A larger step in the camera's timestamps means its clock restarted.
	maxOpusGapSeconds = 5
)

type opusEncoder interface {
	Encode(pcm []int16) ([]byte, error)
	Close()
}

// Package variables so tests can inject fakes; in production these are the
// native codecs, and an error means the library is not installed.
var (
	newAACDecoder  = aac.NewDecoder
	newOpusEncoder = func(sampleRate int) (opusEncoder, error) { return opus.NewEncoder(sampleRate) }
)

// opusTranscoder converts a camera's AAC audio to Opus, which browsers can
// receive over WebRTC. All viewers of a camera share one. The native codecs are
// created by the first packet and follow the camera across reconnects, while
// the outgoing clock keeps running so viewers never see time move backwards.
type opusTranscoder struct {
	cameraName string
	track      func() *rtsp.TrackInfo

	mu        sync.Mutex
	closed    bool
	failed    bool // do not retry until the camera reconnects
	warned    bool
	rtpRate   int
	depacket  *rtpmpeg4audio.Decoder
	dec       aac.Decoder
	enc       opusEncoder
	resample  *resampler // nil when the encoder takes the camera's rate
	pcmRate   int
	frameSize int
	pending   []int16

	started  bool
	expectTS uint32 // camera timestamp the next access unit should carry
	auTicks  uint32 // duration of an access unit on the camera's clock
	outTS    uint32
}

// newAACReader prepares depacketizing and decoding for an AAC track.
func newAACReader(at *rtsp.TrackInfo) (*rtpmpeg4audio.Decoder, aac.Decoder, error) {
	if at == nil || at.Codec != "AAC" {
		return nil, nil, errors.New("camera has no AAC track")
	}
	if at.AACFormat == nil || at.AACFormat.Config == nil || at.AACRTPRate <= 0 {
		return nil, nil, errors.New("camera did not describe its AAC track")
	}
	config, err := at.AACFormat.Config.Marshal()
	if err != nil {
		return nil, nil, fmt.Errorf("AAC configuration: %w", err)
	}
	depacket, err := at.AACFormat.CreateDecoder()
	if err != nil {
		return nil, nil, fmt.Errorf("AAC depacketizer: %w", err)
	}
	dec, err := newAACDecoder(config)
	if err != nil {
		return nil, nil, err
	}
	return depacket, dec, nil
}

// checkOpusTranscode reports why a track cannot be converted to Opus, or nil.
// The SDP answer promises audio on the strength of it, so it exercises the
// same native codecs the transcoder will use.
func checkOpusTranscode(at *rtsp.TrackInfo) error {
	_, dec, err := newAACReader(at)
	if err != nil {
		return err
	}
	dec.Close()
	enc, err := newOpusEncoder(opusClockRate)
	if err != nil {
		return err
	}
	enc.Close()
	return nil
}

// transcode returns the Opus packets completed by one AAC packet. The input is
// not modified. Sequence numbers are assigned per viewer by trackState.
func (t *opusTranscoder) transcode(pkt *rtp.Packet) []*rtp.Packet {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.failed {
		return nil
	}
	if t.dec == nil {
		at := t.track()
		depacket, dec, err := newAACReader(at)
		if err != nil {
			t.fail(err)
			return nil
		}
		t.depacket, t.dec, t.rtpRate = depacket, dec, at.AACRTPRate
	}

	aus, err := t.depacket.Decode(pkt)
	if err != nil {
		if !errors.Is(err, rtpmpeg4audio.ErrMorePacketsNeeded) {
			t.warn(err)
		}
		return nil
	}

	var out []*rtp.Packet
	for i, au := range aus {
		pcm, rate, err := t.dec.Decode(au)
		if err != nil {
			t.warn(err)
		}
		if len(pcm) == 0 {
			continue // the next good access unit accounts for the gap
		}
		if rate != t.pcmRate {
			if err := t.setRate(rate); err != nil {
				t.fail(err)
				return out
			}
		}
		t.auTicks = uint32(int64(len(pcm)) * int64(t.rtpRate) / int64(rate))
		t.advance(pkt.Timestamp + uint32(i)*t.auTicks)

		if t.resample != nil {
			pcm = t.resample.process(pcm)
		}
		t.pending = append(t.pending, pcm...)
		used := 0
		for ; len(t.pending)-used >= t.frameSize; used += t.frameSize {
			payload, err := t.enc.Encode(t.pending[used : used+t.frameSize])
			if err != nil {
				t.warn(err)
			} else {
				out = append(out, &rtp.Packet{
					Header:  rtp.Header{Version: 2, Timestamp: t.outTS},
					Payload: payload,
				})
			}
			t.outTS += opusFrameTicks
		}
		t.pending = t.pending[:copy(t.pending, t.pending[used:])]
	}
	return out
}

// advance moves the outgoing clock over audio that never arrived. Without it
// every loss would permanently shift the sound against the picture. Camera
// timestamps jitter, so only a step of most of an access unit counts.
func (t *opusTranscoder) advance(ts uint32) {
	if t.started {
		gap := int64(int32(ts - t.expectTS))
		if gap > int64(t.auTicks)*3/4 && gap <= int64(t.rtpRate)*maxOpusGapSeconds {
			t.outTS += uint32(gap * opusClockRate / int64(t.rtpRate))
		}
	}
	t.started = true
	t.expectTS = ts + t.auTicks
}

// setRate prepares the encoder for the decoder's output rate. A stream with
// spectral band replication can announce one rate and decode to another, so
// this is only known once audio has been decoded.
func (t *opusTranscoder) setRate(rate int) error {
	encRate := rate
	if !opus.SupportedRate(rate) {
		encRate = opusClockRate
	}
	enc, err := newOpusEncoder(encRate)
	if err != nil {
		return err
	}
	if t.enc != nil {
		t.enc.Close()
	}
	t.enc, t.resample = enc, nil
	if encRate != rate {
		t.resample = newResampler(rate, encRate)
	}
	t.pcmRate, t.frameSize = rate, encRate/opus.FramesPerSecond
	t.pending = t.pending[:0]
	return nil
}

func (t *opusTranscoder) warn(err error) {
	if !t.warned {
		t.warned = true
		slog.Warn("WebRTC audio conversion problem, further ones are not logged", "camera", t.cameraName, "error", err)
	}
}

func (t *opusTranscoder) fail(err error) {
	slog.Warn("WebRTC audio stopped until the camera reconnects", "camera", t.cameraName, "error", err)
	t.release()
	t.failed = true
}

// reset drops everything tied to the current camera connection, which may come
// back with a different audio configuration.
func (t *opusTranscoder) reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.release()
	t.failed, t.warned = false, false
}

// close releases the native codecs for good. A packet already on its way from
// the source cannot bring them back.
func (t *opusTranscoder) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.release()
	t.closed = true
}

func (t *opusTranscoder) release() {
	if t.dec != nil {
		t.dec.Close()
	}
	if t.enc != nil {
		t.enc.Close()
	}
	t.depacket, t.dec, t.enc, t.resample = nil, nil, nil, nil
	t.pcmRate, t.pending, t.started = 0, nil, false
}
