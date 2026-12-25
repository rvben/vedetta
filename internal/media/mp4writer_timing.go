package media

import (
	"encoding/binary"
	"math"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"

	"github.com/rvben/vedetta/internal/h264au"
)

// videoTiming returns the duration of the completed picture and the
// composition offset of the incoming picture. A lost picture (nil) needs
// no decode slot when the incoming picture is within the buffered interval.
func (sw *SegmentWriter) videoTiming(au [][]byte, rtpTimestamp, nextTimestamp uint32, keyframe bool) (uint32, int32) {
	// RTP carries presentation time. Compare the next picture with the
	// furthest timestamp seen, including across 32-bit timestamp wrap.
	step := int32(nextTimestamp - rtpTimestamp + uint32(sw.videoPTSOffset))
	var sampleDuration uint32
	var nextOffset int32
	if step > 0 && step < int32(sw.videoTimeScale*2) {
		sampleDuration = uint32(step)
	} else if sw.canReorder && !keyframe && step < 0 && step > -int32(sw.videoTimeScale*2) {
		switch sw.pendingPicture.slice {
		case sliceUnknown:
			// A delimiter or SEI can release the previous frame before
			// we know whether the next picture is a B-slice or a reset.
			sw.heldVideoUnit, sw.holdingVideo = au, true
			return 0, 0
		case sliceB:
			if au != nil {
				sampleDuration = sw.insertPresentationTime(uint32(-step))
			}
			nextOffset = step
		}
	}
	return sampleDuration, nextOffset
}

// A positive offset before timing an intact picture is time skipped over
// lost pictures.
func (sw *SegmentWriter) bridgeVideoLoss() {
	if sw.videoPTSOffset <= 0 {
		return
	}
	sw.skipVideoTime(uint64(sw.videoPTSOffset))
	sw.videoPTSOffset = 0
}

// skipVideoTime moves the next picture ticks later. It extends the preceding
// sample if that is still buffered, or advances the next part's base time if
// it was flushed at the buffer limit. A sample's duration has 32 bits, 13 hours
// at 90 kHz.
func (sw *SegmentWriter) skipVideoTime(ticks uint64) {
	if n := len(sw.pendingVideoSamples); n > 0 {
		last := sw.pendingVideoSamples[n-1]
		ticks = min(ticks, uint64(math.MaxUint32-last.Duration))
		last.Duration += uint32(ticks)
	}
	sw.videoDTS += ticks
}

// A timestamp with no slice leaves the preceding picture at the same
// duration as at end of stream. Called with sw.mu held.
func (sw *SegmentWriter) finishHeldVideo() error {
	if sw.heldVideoUnit == nil {
		return nil
	}
	au := sw.heldVideoUnit
	sw.heldVideoUnit = nil
	err := sw.writeVideoAccessUnit(au, sw.lastVideoDuration, sw.prevPicture)
	sw.videoPTSOffset = 0
	return err
}

type sliceKind uint8

const (
	sliceUnknown sliceKind = iota
	sliceIDR
	sliceB
	sliceOther
)

func (s sliceKind) mayStartGOP() bool {
	return s == sliceIDR || s == sliceUnknown
}

// An FU-A start carries the slice header and a STAP-A can carry several
// units before the picture. Only a backward timestamp needs the slice type
// to distinguish a B-picture from a clock reset.
func firstSlice(payload []byte, checkB bool) sliceKind {
	if len(payload) == 0 {
		return sliceUnknown
	}
	switch payload[0] & 31 {
	case 24:
		for rest := payload[1:]; len(rest) >= 2; {
			n := int(binary.BigEndian.Uint16(rest))
			rest = rest[2:]
			if n == 0 || n > len(rest) {
				break
			}
			if kind := classifySlice(rest[:n], checkB); kind != sliceUnknown {
				return kind
			}
			rest = rest[n:]
		}
		return sliceUnknown
	case 28:
		if len(payload) < 2 || payload[1]&0x80 == 0 {
			return sliceUnknown
		}
		payload = payload[1:]
	}
	return classifySlice(payload, checkB)
}

func classifySlice(nal []byte, checkB bool) sliceKind {
	switch h264.NALUType(nal[0] & 31) {
	case h264.NALUTypeIDR:
		return sliceIDR
	case h264.NALUTypeNonIDR:
		if !checkB {
			return sliceOther
		}
		// first_mb_in_slice, slice_type (1 and 6 both denote B).
		if fields, ok := h264au.ReadGolombs(nal, 0, 2); ok && (fields[1] == 1 || fields[1] == 6) {
			return sliceB
		}
		return sliceOther
	}
	return sliceUnknown
}

// insertPresentationTime splits a buffered interval when a B-picture
// arrives behind its reference. Decode slots follow the sorted timestamps.
// Payloads stay in decode order and the offsets preserve each original PTS.
// A repeated timestamp or a jump outside the last 16 slots is a reset.
func (sw *SegmentWriter) insertPresentationTime(behind uint32) uint32 {
	samples := sw.pendingVideoSamples
	for i := len(samples) - 1; i >= 0 && i >= len(samples)-maxReorderSamples; i-- {
		s := samples[i]
		if behind == s.Duration {
			return 0
		}
		if behind > s.Duration {
			behind -= s.Duration
			continue
		}
		s.Duration -= behind
		for _, later := range samples[i+1:] {
			later.PTSOffset += int32(behind)
			later.Duration, behind = behind, later.Duration
		}
		// The current picture occupies the last slot of the same span.
		sw.videoDTS -= uint64(behind)
		sw.videoPTSOffset += int32(behind)
		return behind
	}
	return 0
}

// Standalone MP4 players can shift the track by its most negative
// composition offset. Advance decode times by that amount through the
// last early picture, keeping presentation times and part boundaries fixed.
// Use a shorter initial interval so the first DTS stays at the part start.
func scheduleDecode(samples []*fmp4.Sample) {
	var advance, dts int64
	last := 0
	step := int64(samples[0].Duration)
	for i, s := range samples {
		if s.PTSOffset < 0 {
			advance = max(advance, -int64(s.PTSOffset))
			last = i
			if i > 0 {
				// Fit all preceding pictures before this presentation.
				step = min(step, (dts+int64(s.PTSOffset))/int64(i))
			}
		}
		step = min(step, int64(s.Duration))
		dts += int64(s.Duration)
	}
	if advance == 0 {
		return
	}

	step = max(step, 1)
	var oldTime, newTime int64
	for i, s := range samples[:last+1] {
		s.PTSOffset += int32(oldTime - newTime)
		oldTime += int64(s.Duration)
		next := max(oldTime-advance, int64(i+1)*step)
		if i == last {
			next = oldTime
		}
		s.Duration = uint32(next - newTime)
		newTime = next
	}
}

// A cap can fall between a reference picture and the pictures presented
// before it. Keep their slots mutable and cut audio at the same instant.
func (sw *SegmentWriter) flushVideoPrefix(audioReset bool) error {
	// A gap ends an audio run, but its samples still belong behind
	// any pictures whose decode times depend on the incoming slice.
	if (audioReset || sw.pendingBytes >= maxPendingPartBytes) && len(sw.pendingAudioSamples) > 0 && sw.audioWaitingForVideo() {
		spill := sw.pendingBytes >= maxPendingPartBytes && sw.audioErr == nil
		if spill {
			// A large reference picture can occupy almost the entire
			// budget. Allow one small batch to avoid a part per AAC frame.
			audioBytes := sw.pendingBytes
			for _, sample := range sw.pendingVideoSamples {
				audioBytes -= len(sample.Payload)
			}
			spill = audioBytes >= 256<<10
		}
		if audioReset || spill {
			sw.deferredAudio = append(sw.deferredAudio, &fmp4.PartTrack{
				ID: sw.audioTrackID, BaseTime: sw.pendingAudioDTS, Samples: sw.pendingAudioSamples,
			})
			sw.pendingAudioSamples = nil
		}
		if spill {
			if err := sw.spillAudio(); err != nil {
				sw.failAudio(err)
			}
		}
		return nil
	}
	if !sw.canReorder {
		return sw.flushGOP()
	}
	video := sw.pendingVideoSamples
	cut := len(video)
	end := sw.videoDTS
	earliest := int64(end)
	keptBytes := 0
	for cut > 0 {
		s := video[cut-1]
		if keptBytes+len(s.Payload) >= maxPendingPartBytes {
			break
		}
		end -= uint64(s.Duration)
		earliest = min(earliest, int64(end)+int64(s.PTSOffset))
		keptBytes += len(s.Payload)
		cut--
		if (len(video)-cut >= maxReorderSamples || sw.videoDTS-end >= uint64(sw.videoTimeScale)*2) &&
			earliest >= int64(end) {
			break
		}
	}
	// If the byte limit splits a reordering group, write it together.
	// The next part cannot decode a picture before its own start.
	if cut == len(video) || (cut == 0 && !audioReset) || earliest < int64(end) {
		return sw.flushGOP()
	}
	// If the first presentation in the tail is a B-picture, its
	// reference must decode before that boundary. Share the previous
	// interval across the two parts, preserving both presentation times.
	if cut > 0 && video[cut].PTSOffset > 0 {
		advance := video[cut-1].Duration / 2
		video[cut-1].Duration -= advance
		video[cut].Duration += advance
		video[cut].PTSOffset += int32(advance)
		end -= uint64(advance)
	}
	audio := sw.pendingAudioSamples
	audioEnd := sw.pendingAudioDTS
	audioCut := 0
	for audioCut < len(audio) && (audioReset || audioEnd*uint64(sw.videoTimeScale) < end*uint64(sw.audioTimeScale)) {
		audioEnd += uint64(audio[audioCut].Duration)
		audioCut++
	}
	for _, s := range audio[audioCut:] {
		keptBytes += len(s.Payload)
	}
	if keptBytes >= maxPendingPartBytes {
		return sw.flushGOP()
	}
	return sw.flushPart(cut, audioCut)
}
