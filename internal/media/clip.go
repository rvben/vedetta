package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"

	"github.com/rvben/vedetta/internal/h264au"
)

// ClipInput selects a half-open interval relative to one recording's start.
// Applying the window before joining keeps gaps from shifting the cutoff.
type ClipInput struct {
	Path       string
	Start, End time.Duration
}

type clipWriter struct {
	out      io.Writer
	sequence uint32
	tracks   []*fmp4.InitTrack
	nextTime uint64
	buffer   []byte
}

// WriteClip copies complete fragments from chronological inputs, retaining
// the keyframe lead-in and rebasing all tracks onto one playback timeline.
// The caller owns out and must discard partial output on error.
func WriteClip(ctx context.Context, out io.Writer, inputs []ClipInput) error {
	w := clipWriter{out: out}
	for _, input := range inputs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := w.appendInput(ctx, input); err != nil {
			if errors.Is(err, errNoUsableFragments) {
				continue
			}
			return fmt.Errorf("read clip input %s: %w", input.Path, err)
		}
	}
	if w.sequence == 0 {
		return errNoUsableFragments
	}
	return ctx.Err()
}

func (w *clipWriter) appendInput(ctx context.Context, input ClipInput) error {
	in, err := os.Open(input.Path)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	init, size, err := readRecordingInit(in)
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return errNoUsableFragments
		}
		return fmt.Errorf("read recording init: %w", err)
	}
	var videoID uint32
	var avc bool
	for _, track := range init.Tracks {
		if track.Codec.IsVideo() {
			videoID = uint32(track.ID)
			_, avc = track.Codec.(*codecs.H264)
			break
		}
	}
	if videoID == 0 {
		return fmt.Errorf("recording has no video track")
	}

	// A growing segment can end inside a box. The walker seeks over mdat
	// payloads, so even a successful walk can include an incomplete GOP.
	fragments, scales, err := completeClipFragments(in, info.Size())
	if err != nil {
		return err
	}
	scale := scales[videoID]
	if scale == 0 {
		return fmt.Errorf("missing video timescale")
	}
	// Only back up to a sync sample if video overlaps the window. An
	// audio-only tail must not resurrect video from before the start.
	startTick, endTick := uint64(input.Start.Seconds()*float64(scale)), uint64(input.End.Seconds()*float64(scale))
	overlap := false
	for _, frag := range fragments {
		v := frag.traf(videoID)
		if v != nil && v.duration > 0 && v.payloadBytes > 0 && v.decodeTime < endTick && v.decodeTime+uint64(v.duration) > startTick {
			overlap = true
			break
		}
	}
	if !overlap {
		return errNoUsableFragments
	}
	if w.tracks == nil {
		w.tracks = init.Tracks
		if _, err := io.CopyN(w.out, in, size); err != nil {
			return err
		}
	} else if !compatibleClipTracks(w.tracks, init.Tracks) {
		return fmt.Errorf("incompatible recording tracks")
	}
	first := firstFragmentForStart(fragments, videoID, scales, input.Start)
	origin, originTS := trimTimelineOrigin(fragments, first, videoID, scales)
	offset := w.nextTime
	for _, frag := range fragments[first:] {
		if err := ctx.Err(); err != nil {
			return err
		}
		ref := refTrafForWindow(&frag, videoID)
		if ref == nil || ref.decodeTime >= uint64(input.End.Seconds()*float64(scales[ref.trackID])) {
			continue
		}
		bases := adjustedFragmentTimes(frag, scales, origin, originTS, offset)
		w.sequence++
		if avc && frag.traf(videoID) != nil {
			err = w.copyAVCFragment(in, frag, videoID, bases)
		} else {
			err = copyFragmentAdjusted(in, w.out, frag, w.sequence, bases)
		}
		if err != nil {
			return fmt.Errorf("copy fragment: %w", err)
		}
		// Audio can outlast the last video frame. Start the next input
		// after both tracks, rounding up to the next video tick.
		for _, tr := range frag.trafs {
			ts := uint64(scales[tr.trackID])
			if ts == 0 {
				return fmt.Errorf("missing timescale for track %d", tr.trackID)
			}
			end := bases[tr.trackID] + uint64(tr.duration)
			w.nextTime = max(w.nextTime, (end*uint64(scale)+ts-1)/ts)
		}
	}
	return nil
}

// Legacy recordings can contain camera metadata as separate video samples.
// Inspect one GOP at a time and only remux fragments that need cleaning.
func (w *clipWriter) copyAVCFragment(in *os.File, frag fragment, videoID uint32, bases map[uint32]uint64) error {
	// Allow a full buffered GOP, a final access unit and box overhead.
	size := frag.moofSize + frag.mdatSize
	if size > maxPendingPartBytes+h264.MaxAccessUnitSize+(1<<20) {
		return fmt.Errorf("recording fragment too large: %d bytes", size)
	}
	if int64(cap(w.buffer)) < size {
		w.buffer = make([]byte, size)
	}
	data := w.buffer[:size]
	if _, err := in.ReadAt(data[:frag.moofSize], frag.moofOffset); err != nil {
		return err
	}
	if _, err := in.ReadAt(data[frag.moofSize:], frag.mdatOffset); err != nil {
		return err
	}
	patchMoof(data[:frag.moofSize], w.sequence, bases)
	var parts fmp4.Parts
	if err := parts.Unmarshal(data); err != nil {
		return err
	}
	for _, part := range parts {
		for _, track := range part.Tracks {
			if uint32(track.ID) != videoID {
				continue
			}
			changed, err := cleanClipSamples(track)
			if err != nil {
				return err
			}
			if changed {
				buf := &writeSeeker{buf: &bytes.Buffer{}}
				if err := parts.Marshal(buf); err != nil {
					return err
				}
				data = buf.buf.Bytes()
			}
		}
	}
	_, err := w.out.Write(data)
	return err
}

func cleanClipSamples(track *fmp4.PartTrack) (bool, error) {
	changed := false
	kept := track.Samples[:0]
	for _, sample := range track.Samples {
		var au h264.AVCC
		if err := au.Unmarshal(sample.Payload); err != nil {
			return false, err
		}
		if !slices.ContainsFunc(au, func(nal []byte) bool {
			kind := h264.NALUType(nal[0] & 31)
			return kind >= h264.NALUTypeNonIDR && kind <= h264.NALUTypeIDR
		}) {
			// Hold the preceding picture across metadata-only samples so
			// later pictures and the audio clock stay in sync.
			changed = true
			if len(kept) == 0 {
				track.BaseTime += uint64(sample.Duration)
			} else {
				kept[len(kept)-1].Duration += sample.Duration
			}
			continue
		}
		clean := h264au.DropSEI(au)
		if len(clean) != len(au) {
			changed = true
			payload, err := h264.AVCC(clean).Marshal()
			if err != nil {
				return false, err
			}
			sample.Payload = payload
		}
		kept = append(kept, sample)
	}
	if len(kept) == 0 {
		return false, fmt.Errorf("video fragment contains no pictures")
	}
	track.Samples = kept
	return changed, nil
}

// A clip has one initialization segment. Every track used by a later
// fragment must have a matching decoder configuration in that header.
func compatibleClipTracks(header, tracks []*fmp4.InitTrack) bool {
	for _, track := range tracks {
		found := false
		for _, declared := range header {
			if declared.ID == track.ID && declared.TimeScale == track.TimeScale && reflect.DeepEqual(declared.Codec, track.Codec) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func completeClipFragments(in *os.File, size int64) ([]fragment, map[uint32]uint32, error) {
	_, fragments, scales, err := indexFile(io.NewSectionReader(in, 0, size))
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, nil, err
	}
	for i, frag := range fragments {
		var payload uint64
		for _, tr := range frag.trafs {
			payload += tr.payloadBytes
		}
		if frag.mdatSize > size-frag.mdatOffset || frag.mdatSize < frag.mdatHeader || payload > uint64(frag.mdatSize-frag.mdatHeader) {
			fragments = fragments[:i]
			break
		}
	}
	return fragments, scales, nil
}
