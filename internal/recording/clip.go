package recording

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/safepath"
)

// ClipStats describes the work a clip extraction represented. It is reported
// alongside the result (and the error, populated as far as extraction got) so
// the clip.extract span can explain its latency: a many-segment concat or a
// long window costs more than a single short trim.
type ClipStats struct {
	SegmentCount int           // candidate segments examined for the clip
	ClipDuration time.Duration // pre+event+post window length
	OutputBytes  int64         // size of the written clip; 0 unless extraction succeeded
}

// ExtractClip creates an event clip by copying relevant segments
// and trimming to the event's pre/post capture window. The returned ClipStats
// is populated up to the point extraction reached, so a partial failure (e.g. a
// trim error) still reports the segment count and window that were resolved.
func (r *Recorder) ExtractClip(ctx context.Context, event camera.Event) (string, ClipStats, error) {
	root, err := r.segments.openVolume()
	if err != nil {
		return "", ClipStats{}, fmt.Errorf("%w: %w", errVolumeUnavailable, err)
	}
	defer root.Close()
	return r.extractClip(ctx, root, event)
}

func (r *Recorder) extractClip(ctx context.Context, root *os.Root, event camera.Event) (string, ClipStats, error) {
	var stats ClipStats
	if err := ctx.Err(); err != nil {
		return "", stats, err
	}
	clipDir, err := safepath.Join(r.config.Path, event.CameraName, "clips", event.Timestamp.Format("2006-01-02"))
	if err != nil {
		return "", stats, fmt.Errorf("resolve clip dir: %w", err)
	}
	dir, err := filepath.Rel(root.Name(), clipDir)
	if err != nil {
		return "", stats, err
	}
	if err := root.MkdirAll(dir, 0o755); err != nil {
		return "", stats, &os.PathError{Op: "mkdir", Path: clipDir, Err: err}
	}

	from := event.Timestamp.Add(-r.config.PreCapture)
	endTime := event.EndTime
	if endTime.IsZero() {
		endTime = event.Timestamp
	}
	to := endTime.Add(r.config.PostCapture)
	stats.ClipDuration = to.Sub(from)

	segments := r.segments.FindSegments(event.CameraName, from, to)

	if len(segments) == 0 {
		return "", stats, fmt.Errorf("no segments available for camera %q", event.CameraName)
	}

	inputs, err := clipInputs(root, segments, from, to)
	if err != nil {
		return "", stats, err
	}
	stats.SegmentCount = len(inputs)

	// Abort before the expensive trim/concat if shutdown began while we were
	// resolving segments.
	if err := ctx.Err(); err != nil {
		return "", stats, err
	}

	// The event row is the publication point. A separate path keeps the
	// previous download intact until both writing and publication succeed.
	name := fmt.Sprintf("%s_%s_%s_%s.mp4", event.Timestamp.Format("15-04-05"),
		safepath.FileComponent(event.Label), safepath.FileComponent(event.ID), rand.Text())
	file, err := root.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", stats, fmt.Errorf("create clip: %w", err)
	}
	clipPath := filepath.Join(clipDir, name)
	err = media.WriteClip(ctx, file, inputs)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		removeClipFile(root, clipPath)
		return "", stats, fmt.Errorf("write clip: %w", err)
	}
	fi, err := root.Stat(filepath.Join(dir, name))
	if err != nil {
		removeClipFile(root, clipPath)
		return "", stats, fmt.Errorf("stat clip: %w", err)
	}
	stats.OutputBytes = fi.Size()
	return clipPath, stats, nil
}

// Retention and drive moves can leave gaps. Keep the requested window
// for each surviving segment and never probe a path on the old drive.
func clipInputs(root *os.Root, segments []Segment, from, to time.Time) ([]media.ClipInput, error) {
	inputs := make([]media.ClipInput, 0, len(segments))
	for _, seg := range segments {
		start := max(0, from.Sub(seg.StartTime))
		end := to.Sub(seg.StartTime)
		if end <= start {
			continue
		}
		rel, ok := recordingRelative(root.Name(), seg.Path)
		if !ok {
			continue
		}
		info, err := root.Stat(rel)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("segment %q is not a regular file", seg.Path)
		}
		inputs = append(inputs, media.ClipInput{Root: root, Path: rel, Start: start, End: end})
	}
	if len(inputs) == 0 {
		return nil, errors.New("no segments available on the recording drive")
	}
	return inputs, nil
}

func removeClipFile(root *os.Root, path string) {
	rel, ok := recordingRelative(root.Name(), path)
	if !ok {
		return
	}
	if err := root.Remove(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("remove clip", "path", path, "error", err)
	}
}

func formatDuration(d time.Duration) string {
	total := int(d.Seconds())
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	ms := d.Milliseconds() % 1000
	return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, s, ms)
}
