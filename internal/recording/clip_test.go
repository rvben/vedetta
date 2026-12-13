package recording

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/storage"
)

func copyClipFixture(t *testing.T, rec *Recorder, src string) string {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(rec.config.Path, filepath.Base(src))
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestClipAndExportRejectStaleSegmentLocation(t *testing.T) {
	rec, db := newTestRecorder(t)
	start := time.Now().UTC().Truncate(time.Second)
	old := filepath.Join(t.TempDir(), "segment.mp4")
	writeProbeableSegment(t, old)
	info, err := os.Stat(old)
	if err != nil {
		t.Fatal(err)
	}
	mustSaveSegmentRecord(t, db, "front", old, start, info.Size())
	if _, _, err := rec.ExtractClip(t.Context(), camera.Event{ID: "stale", CameraName: "front", Timestamp: start}); err == nil {
		t.Error("extracted clip from outside the recording drive")
	}
	if result, err := rec.PrepareExport(t.Context(), "front", start, start.Add(time.Minute)); err == nil {
		result.Close()
		t.Error("exported video from outside the recording drive")
	}
}

func TestClipAndExportKeepCurrentFootageAfterMove(t *testing.T) {
	rec, db := newTestRecorder(t)
	start := time.Now().UTC().Truncate(time.Second)
	old := filepath.Join(t.TempDir(), "missing.mp4")
	mustSaveSegmentRecord(t, db, "front", old, start, 1024)
	path := copyClipFixture(t, rec, "../media/testdata/sample_segment.mp4")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	mustSaveSegmentRecord(t, db, "front", path, start.Add(10*time.Second), info.Size())
	event := camera.Event{ID: "moved", CameraName: "front", Timestamp: start.Add(5 * time.Second)}
	if _, stats, err := rec.ExtractClip(t.Context(), event); err != nil || stats.SegmentCount != 1 {
		t.Errorf("clip across missing row: %+v, %v", stats, err)
	}
	result, err := rec.PrepareExport(t.Context(), "front", start, start.Add(15*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	if d, err := media.ProbeDurationReader(result.File); err != nil || d < 5*time.Second || d > 8*time.Second {
		t.Errorf("export duration %v, %v", d, err)
	}
}

func TestExtractClip_FailedTrimReportsWorkAndLeavesNoFile(t *testing.T) {
	rec, db := newTestRecorder(t)
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	event := camera.Event{ID: "bad", CameraName: "front", Timestamp: start}
	path := copyClipFixture(t, rec, fragmentlessFixture(t))
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	mustSaveSegmentRecord(t, db, event.CameraName, path, start, fi.Size())
	out, stats, err := rec.ExtractClip(t.Context(), event)
	if err == nil || out != "" || stats != (ClipStats{SegmentCount: 1, ClipDuration: 15 * time.Second}) {
		t.Fatalf("invalid input: path %q, stats %+v, error %v", out, stats, err)
	}
	files, err := os.ReadDir(filepath.Join(rec.config.Path, "front", "clips", "2026-01-01"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("leftover files %v", files)
	}
}

func TestExtractClip_NoSegments_ReportsZeroStats(t *testing.T) {
	rec, _ := newTestRecorder(t)
	event := camera.Event{ID: "missing", CameraName: "front", Timestamp: time.Now()}
	_, stats, err := rec.ExtractClip(t.Context(), event)
	if err == nil || stats.SegmentCount != 0 || stats.OutputBytes != 0 {
		t.Fatalf("missing segment: stats %+v, error %v", stats, err)
	}
}

func TestClipWindowDoesNotExtendPastMissingPreCapture(t *testing.T) {
	rec, db := newTestRecorder(t)
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	event := camera.Event{ID: "late", CameraName: "front", Timestamp: start}
	path := copyClipFixture(t, rec, "../media/testdata/sample_segment.mp4")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	mustSaveSegmentRecord(t, db, event.CameraName, path, start, fi.Size())

	// No pre-roll was recorded. The ten seconds after the event may
	// include one final GOP, but must not include five extra seconds.
	clip, _, err := rec.ExtractClip(t.Context(), event)
	if err != nil {
		t.Fatal(err)
	}
	if dur, err := media.ProbeDuration(clip); err != nil || dur < 10*time.Second || dur > 13*time.Second {
		t.Errorf("event clip duration %v, %v", dur, err)
	}
	export, err := rec.PrepareExport(t.Context(), event.CameraName, start.Add(-5*time.Second), start.Add(10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer export.Close()
	if dur, err := media.ProbeDurationReader(export.File); err != nil || dur < 10*time.Second || dur > 13*time.Second {
		t.Errorf("export duration %v, %v", dur, err)
	}
}

func TestFormatDuration(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{0, "00:00:00.000"},
		{5 * time.Second, "00:00:05.000"},
		{90 * time.Second, "00:01:30.000"},
		{time.Hour + 30*time.Minute + 15*time.Second + 500*time.Millisecond, "01:30:15.500"},
		{2*time.Hour + 500*time.Millisecond, "02:00:00.500"},
	}

	for _, tt := range tests {
		got := formatDuration(tt.d)
		if got != tt.want {
			t.Errorf("formatDuration(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
}

func TestClipWindowAccountsForGapBetweenSegments(t *testing.T) {
	rec, db := newTestRecorder(t)
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	event := camera.Event{ID: "gap", CameraName: "front", Timestamp: start.Add(5 * time.Second)}
	// Only the first GOP survives in the first file. The next recording
	// starts at +10s, so at most 5s plus its final GOP fit before +15s.
	first := filepath.Join(rec.config.Path, "short.mp4")
	second := copyClipFixture(t, rec, "../media/testdata/sample_segment.mp4")
	data, err := os.ReadFile(second)
	if err != nil {
		t.Fatal(err)
	}
	firstMoof := bytes.Index(data, []byte("moof"))
	if firstMoof < 4 {
		t.Fatal("missing first fragment")
	}
	next := bytes.Index(data[firstMoof+4:], []byte("moof"))
	if next < 4 {
		t.Fatal("missing second fragment")
	}
	if err := os.WriteFile(first, data[:firstMoof+next], 0o600); err != nil {
		t.Fatal(err)
	}
	firstDur, err := media.ProbeDuration(first)
	if err != nil || firstDur <= 0 || firstDur > 3*time.Second {
		t.Fatalf("first GOP: %v, %v", firstDur, err)
	}
	for path, ts := range map[string]time.Time{first: start, second: start.Add(10 * time.Second)} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		dur, err := media.ProbeDuration(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SaveSegment(storage.SegmentRecord{Camera: event.CameraName, Path: path, StartTime: ts, EndTime: ts.Add(dur), SizeBytes: info.Size()}); err != nil {
			t.Fatal(err)
		}
	}
	clip, stats, err := rec.ExtractClip(t.Context(), event)
	if err != nil {
		t.Fatal(err)
	}
	if dur, err := media.ProbeDuration(clip); err != nil || stats.SegmentCount != 2 || dur < firstDur+5*time.Second || dur > firstDur+8*time.Second {
		t.Errorf("joined clip duration %v, stats %+v, error %v", dur, stats, err)
	}
}
