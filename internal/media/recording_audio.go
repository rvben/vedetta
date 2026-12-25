package media

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/bluenviron/gortsplib/v5/pkg/format/rtpmpeg4audio"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/pion/rtp"
	"github.com/rvben/vedetta/internal/aac"
	"github.com/rvben/vedetta/internal/audio"
	"github.com/rvben/vedetta/internal/rtsp"
)

const recordingAudioRate = 48000

// recordingAudioMaxLeadMs is how far the RTP timestamps of in-order packets may
// run ahead of the samples received before the difference counts as missing
// audio. Cameras that stamp audio from a wall clock jitter around the sample
// count by more than 100 ms without losing a sample, and restarting the encoder
// for that splits the recording into one fragment per packet.
const recordingAudioMaxLeadMs = 500

var newRecordingAACEncoder = aac.New

// timedAudio pairs a queued packet with its arrival relative to the video picture.
type timedAudio struct {
	packet  *rtp.Packet
	picture uint64
}

func (sw *SegmentWriter) discardAudioBefore(cut uint64) {
	n := 0
	for n < len(sw.queuedAudio) && sw.queuedAudio[n].picture < cut {
		n++
	}
	sw.queuedAudio = slices.Delete(sw.queuedAudio, 0, n)
}

// A zero cutoff releases the entire queue. Reuse its backing array
// across pictures without retaining the processed packet buffers.
func (sw *SegmentWriter) flushAudioBefore(cut uint64) error {
	end := 0
	for end < len(sw.queuedAudio) && (cut == 0 || sw.queuedAudio[end].picture < cut) {
		end++
	}
	if sw.aacDecoder != nil {
		orderAAC(sw.queuedAudio[:end])
	}
	var err error
	n := 0
	for n < end {
		pkt := sw.queuedAudio[n].packet
		n++
		if err = sw.writeAudio(pkt); err != nil {
			break
		}
	}
	sw.queuedAudio = slices.Delete(sw.queuedAudio, 0, n)
	return err
}

// Each contiguous RTP run has its own encoder. A loss never joins unrelated
// waveform edges or compresses missing audio out of the recording timeline.
// Packets that arrive in order belong to one run until their timestamps show
// that audio is missing.
type recordingAudio struct {
	track          rtsp.TrackInfo
	encoder        aac.RecordingEncoder
	resampler      *audio.Upsampler
	pcm            []int16
	factor         int
	skip           int
	input, written uint64
	base           uint64
}

func newRecordingAudio(track *rtsp.TrackInfo) (*recordingAudio, error) {
	if track.ChannelCount > 1 || track.ClockRate <= 0 || recordingAudioRate%track.ClockRate != 0 || recordingAudioRate/track.ClockRate > 6 {
		return nil, fmt.Errorf("unsupported recording audio: %s/%d, channels=%d", track.Codec, track.ClockRate, track.ChannelCount)
	}
	r := &recordingAudio{track: *track, factor: recordingAudioRate / track.ClockRate}
	if err := r.restart(0); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *recordingAudio) restart(base uint64) error {
	enc, err := newRecordingAACEncoder(recordingAudioRate, 1)
	if err != nil {
		return err
	}
	r.encoder = enc
	r.resampler = audio.NewUpsampler(r.factor)
	r.skip = enc.Delay() / 1024
	r.input = 0
	r.written = 0
	r.base = base
	return nil
}

// AudioError exposes codec failures without turning them into video write
// failures. The next segment attempts a fresh encoder.
func (sw *SegmentWriter) AudioError() error {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.audioErr
}

func (sw *SegmentWriter) failAudio(err error) {
	if sw.audioErr != nil {
		return
	}
	sw.audioErr = err
	if sw.recordingAudio != nil && sw.recordingAudio.encoder != nil {
		sw.recordingAudio.encoder.Close()
		sw.recordingAudio.encoder = nil
	}
	slog.Error("recording audio unavailable; video recording continues", "path", sw.path, "error", err)
}

func (sw *SegmentWriter) appendEncodedAudio(frames [][]byte) {
	r := sw.recordingAudio
	for _, payload := range frames {
		if r.skip > 0 {
			r.skip--
			continue
		}
		remaining := r.input - r.written
		if remaining == 0 {
			continue
		}
		duration := uint64(1024)
		if remaining < duration {
			duration = remaining
		}
		if len(sw.pendingAudioSamples) == 0 {
			sw.pendingAudioDTS = r.base + r.written
		}
		sw.pendingAudioSamples = append(sw.pendingAudioSamples, &fmp4.Sample{Duration: uint32(duration), Payload: payload})
		sw.pendingBytes += len(payload)
		r.written += duration
		sw.audioDTS = r.base + r.written
	}
}

func (sw *SegmentWriter) finishRecordingAudio() {
	r := sw.recordingAudio
	if r == nil || r.encoder == nil {
		return
	}
	defer func() {
		if r.encoder != nil {
			r.encoder.Close()
			r.encoder = nil
		}
	}()
	frames, err := r.encoder.Encode(r.resampler.Flush())
	if err != nil {
		sw.failAudio(fmt.Errorf("flush audio resampler: %w", err))
		return
	}
	sw.appendEncodedAudio(frames)
	frames, err = r.encoder.Flush()
	if err != nil {
		sw.failAudio(fmt.Errorf("drain recording AAC: %w", err))
		return
	}
	sw.appendEncodedAudio(frames)
}

// writeG711Audio is called with sw.mu held. Only mux/filesystem errors escape.
func (sw *SegmentWriter) writeG711Audio(pkt *rtp.Packet) error {
	r := sw.recordingAudio
	if r.encoder == nil {
		return nil
	}
	if sw.audioClock.stale(pkt) {
		return nil
	}
	first := sw.audioClock.samples == 0
	next, restart := sw.positionAudio(pkt, pkt.SequenceNumber, len(pkt.Payload), sw.videoInAudioTicks())
	if first {
		r.base = next
	} else if restart {
		sw.finishRecordingAudio()
		if err := sw.flushVideoPrefix(true); err != nil {
			return err
		}
		if sw.audioErr != nil {
			return nil
		}
		if err := r.restart(next); err != nil {
			sw.failAudio(err)
			return nil
		}
	}
	r.input += uint64(len(pkt.Payload) * r.factor)
	r.pcm = r.resampler.AppendG711(r.pcm[:0], pkt.Payload, r.track.Codec == "PCMA")
	frames, err := r.encoder.Encode(r.pcm)
	if err != nil {
		sw.failAudio(fmt.Errorf("encode recording AAC: %w", err))
		return nil
	}
	sw.appendEncodedAudio(frames)
	return sw.capPendingPart()
}

// Both codecs measure loss in RTP ticks. An AAC packet can contain
// several frames, and a single frame can span several sequence numbers.
type recordingAudioClock struct {
	seq             uint16
	suspectSeq      uint16
	suspect         bool
	timestamp, ssrc uint32
	samples         int
	lead            int64 // ticks by which the sender clock leads the received samples
}

const audioReorderWindow = 64

func (c *recordingAudioClock) stale(pkt *rtp.Packet) bool {
	diff := int16(pkt.SequenceNumber - c.seq)
	if c.samples == 0 || pkt.SSRC != c.ssrc || diff > 0 {
		return false
	}
	// A lone packet far behind both counters can be an old duplicate.
	// Require its successor before accepting a new sequence on this source.
	if c.suspect && pkt.SequenceNumber == c.suspectSeq+1 {
		c.suspectSeq = pkt.SequenceNumber
		return false
	}
	if diff >= -audioReorderWindow {
		return true
	}
	if int32(pkt.Timestamp-c.timestamp) > 0 {
		return false
	}
	c.suspectSeq, c.suspect = pkt.SequenceNumber, true
	return true
}

func (sw *SegmentWriter) videoInAudioTicks() uint64 {
	return sw.videoDTS * uint64(sw.audioTimeScale) / uint64(sw.videoTimeScale)
}

// positionAudio returns the new run's start in output ticks and whether an
// existing run must end. Only complete, successfully decoded packets count.
//
// Sound that arrives between a gap and the first picture after it continues at
// the last picture before the gap, the only position known by then. If that
// leaves the sound behind the new picture, it catches up there.
func (sw *SegmentWriter) positionAudio(pkt *rtp.Packet, firstSeq uint16, samples int, video uint64) (uint64, bool) {
	next, restart := sw.continueAudio(pkt, firstSeq, samples, video)
	if sw.audioAfterGap {
		sw.audioAfterGap = false
		picture := sw.videoInAudioTicks()
		if next+uint64(sw.audioTimeScale)*recordingAudioMaxLeadMs/1000 < picture {
			return picture, true
		}
	}
	return next, restart
}

// continueAudio measures the packet against the audio before it.
func (sw *SegmentWriter) continueAudio(pkt *rtp.Packet, firstSeq uint16, samples int, video uint64) (uint64, bool) {
	c := &sw.audioClock
	end := sw.audioDTS
	rate := sw.audioRTPRate
	if r := sw.recordingAudio; r != nil {
		// G.711 input includes samples still buffered by the encoder.
		end = r.base + r.input
	} else if rate != int(sw.audioTimeScale) {
		// HE-AAC timestamps use the extension clock. Measure the entire
		// run in RTP ticks so odd timestamp steps can cancel exactly.
		samples = samples * rate / int(sw.audioTimeScale)
	}
	prev := *c
	*c = recordingAudioClock{seq: pkt.SequenceNumber, timestamp: pkt.Timestamp, ssrc: pkt.SSRC, samples: samples}
	if prev.samples == 0 {
		return video, false
	}
	step := int64(int32(pkt.Timestamp - prev.timestamp))
	if pkt.SSRC != prev.ssrc || step > int64(rate)*10 {
		return max(end, video), true
	}
	gap := step - int64(prev.samples)
	if firstSeq == prev.seq+1 {
		// For consecutive packets tolerate wall-clock jitter. A backward
		// clock step starts a new measurement without losing any samples.
		limit := int64(rate) * recordingAudioMaxLeadMs / 1000
		if step < -limit {
			return end, false
		}
		gap += prev.lead
		if gap <= limit {
			c.lead = gap
			return end, false
		}
	} else if sw.recordingAudio == nil {
		// Native AAC keeps the original sample timeline across loss.
		// Jitter on the last packet must not shift the next run.
		gap += prev.lead
	}
	if gap < 0 {
		return max(end, video), true
	}
	return end + uint64(gap)*uint64(sw.audioTimeScale)/uint64(rate), true
}

// Only reorder packets already assigned to the same picture. A source
// change or a large sequence jump starts a separate run.
func orderAAC(queue []timedAudio) {
	for i := 1; i < len(queue); i++ {
		for j := i; j > 0; j-- {
			a, b := queue[j-1].packet, queue[j].packet
			diff := int16(a.SequenceNumber - b.SequenceNumber)
			if a.SSRC != b.SSRC || diff <= 0 || diff > audioReorderWindow {
				break
			}
			queue[j-1], queue[j] = queue[j], queue[j-1]
		}
	}
}

type aacFragment struct {
	firstSeq, lastSeq uint16
	timestamp, ssrc   uint32
	video             uint64
}

func (sw *SegmentWriter) writeAAC(pkt *rtp.Packet) error {
	if sw.audioClock.stale(pkt) {
		return nil
	}
	firstSeq, video := pkt.SequenceNumber, sw.videoInAudioTicks()
	if f := sw.aacFragment; f != nil {
		diff := int16(pkt.SequenceNumber - f.lastSeq)
		if pkt.SSRC == f.ssrc && diff <= 0 && diff >= -audioReorderWindow {
			return nil
		}
		if pkt.SSRC == f.ssrc && diff == 1 && pkt.Timestamp == f.timestamp {
			firstSeq, video = f.firstSeq, f.video
		} else {
			// Discard the incomplete frame before feeding the next packet.
			// Otherwise the decoder consumes it as a failed continuation.
			dec, err := sw.aacFormat.CreateDecoder()
			if err != nil {
				sw.failAudio(err)
				return nil
			}
			sw.aacDecoder = dec
		}
		sw.aacFragment = nil
	}
	aus, err := sw.aacDecoder.Decode(pkt)
	if errors.Is(err, rtpmpeg4audio.ErrMorePacketsNeeded) {
		sw.aacFragment = &aacFragment{firstSeq, pkt.SequenceNumber, pkt.Timestamp, pkt.SSRC, video}
		return nil
	}
	if err != nil {
		return nil
	}
	next, _ := sw.positionAudio(pkt, firstSeq, len(aus)*1024, video)
	if next != sw.audioDTS {
		if len(sw.pendingAudioSamples) > 0 {
			if err := sw.flushVideoPrefix(true); err != nil {
				return err
			}
		}
		sw.audioDTS = next
	}
	for _, au := range aus {
		sample := &fmp4.Sample{
			Duration: 1024, // Standard AAC frame size in samples
			Payload:  au,
		}

		if len(sw.pendingAudioSamples) == 0 {
			sw.pendingAudioDTS = sw.audioDTS
		}

		sw.pendingAudioSamples = append(sw.pendingAudioSamples, sample)
		sw.pendingBytes += len(sample.Payload)
		sw.audioDTS += 1024
	}

	return sw.capPendingPart()
}
