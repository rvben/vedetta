package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"reflect"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
)

// ClipInput selects a half-open interval relative to one recording's start.
// Applying the window before joining keeps gaps from shifting the cutoff.
type ClipInput struct {
	Root       *os.Root // When set, Path is relative to this verified recording directory.
	Path       string
	Start, End time.Duration
}

// An exclusive end between ticks still includes the fragment starting
// on the preceding tick.
func firstTickAtOrAfter(end time.Duration, scale uint32) uint64 {
	tick := tickAt(end, scale)
	if end > 0 && uint64(end%time.Second)*uint64(scale)%uint64(time.Second) != 0 {
		tick++
	}
	return tick
}

type clipWriter struct {
	out      io.Writer
	sequence uint32
	tracks   []*fmp4.InitTrack
	nextTime uint64
	buffer   []byte
}

// TrimMP4ToWriter streams a recording from the preceding keyframe
// through the last complete fragment.
func TrimMP4ToWriter(inputPath string, w io.Writer, start time.Duration) error {
	return WriteClip(context.Background(), w, []ClipInput{{Path: inputPath, Start: start, End: math.MaxInt64}})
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
	open := os.Open
	if input.Root != nil {
		open = input.Root.Open
	}
	in, err := open(input.Path)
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
	fragments, scales, err := completeRecordingFragments(in, info.Size())
	if err != nil {
		return err
	}
	scale := scales[videoID]
	if scale == 0 {
		return fmt.Errorf("missing video timescale")
	}
	// Only back up to a sync sample if video overlaps the window. An
	// audio-only tail must not resurrect video from before the start.
	startTick, endTick := tickAt(input.Start, scale), firstTickAtOrAfter(input.End, scale)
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
		if ref == nil || ref.decodeTime >= firstTickAtOrAfter(input.End, scales[ref.trackID]) {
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

func (frag fragment) readAVCFragment(in *os.File, buf []byte) ([]byte, error) {
	// Allow a full buffered GOP, a final access unit and box overhead.
	size := frag.moofSize + frag.mdatSize
	if size > maxPendingPartBytes+h264.MaxAccessUnitSize+(1<<20) {
		return nil, fmt.Errorf("recording fragment too large: %d bytes", size)
	}
	if int64(cap(buf)) < size {
		buf = make([]byte, size)
	}
	data := buf[:size]
	if _, err := in.ReadAt(data[:frag.moofSize], frag.moofOffset); err != nil {
		return nil, err
	}
	if _, err := in.ReadAt(data[frag.moofSize:], frag.mdatOffset); err != nil {
		return nil, err
	}
	return data, nil
}

// Legacy recordings can contain camera metadata as separate video samples.
// Inspect one GOP at a time and only remux fragments that need cleaning.
func (w *clipWriter) copyAVCFragment(in *os.File, frag fragment, videoID uint32, bases map[uint32]uint64) error {
	data, err := frag.readAVCFragment(in, w.buffer)
	if err != nil {
		return err
	}
	w.buffer = data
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
			changed, err := cleanAVCSamples(track, false)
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
	_, err = w.out.Write(data)
	return err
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
