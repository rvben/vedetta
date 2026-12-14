package recording

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/storage"
)

func newTestRecorder(t *testing.T) (*Recorder, *storage.DB) {
	t.Helper()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")
	db, err := storage.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	cfg := config.RecordingConfig{
		Path:          filepath.Join(tmpDir, "recordings"),
		SegmentLength: 10 * time.Minute,
		PreCapture:    5 * time.Second,
		PostCapture:   10 * time.Second,
		Continuous:    true,
	}
	rec := New(cfg, config.EventConfig{RetainDays: 90}, nil, db, nil, "", "", nil)
	return rec, db
}

func TestSaveClip_NoSegments_ReturnsError(t *testing.T) {
	rec, _ := newTestRecorder(t)

	event := camera.Event{
		ID:         "test-1",
		CameraName: "cam1",
		Label:      "person",
		Timestamp:  time.Now(),
	}

	_, err := rec.SaveClip(context.Background(), event)
	if err == nil {
		t.Error("expected error when no segments available, got nil")
	}
}

func TestSaveClip_MissingEventLeavesNoFile(t *testing.T) {
	rec, db := newTestRecorder(t)
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	event := camera.Event{ID: "expired", CameraName: "cam1", Label: "person", Timestamp: start.Add(5 * time.Second)}
	path := filepath.Join(rec.config.Path, "segment.mp4")
	writeProbeableSegment(t, path)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	mustSaveSegmentRecord(t, db, event.CameraName, path, start, info.Size())
	stats, err := rec.SaveClip(t.Context(), event)
	if err == nil || stats.SegmentCount != 1 {
		t.Errorf("save for deleted event: stats %+v, error %v, want publication failure", stats, err)
	}
	files, err := os.ReadDir(filepath.Join(rec.config.Path, "cam1", "clips", "2026-01-01"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Errorf("unreferenced clips: %v", files)
	}
}

func TestSaveClip_CancelledContextAbortsBeforeExtraction(t *testing.T) {
	rec, db := newTestRecorder(t)

	segDir := filepath.Join(rec.config.Path, "cam1", "segments")
	if err := os.MkdirAll(segDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dummyPath := filepath.Join(segDir, "2026-01-01_00-00-00.mp4")
	if err := os.WriteFile(dummyPath, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	db.SaveSegment(storage.SegmentRecord{
		Camera:    "cam1",
		Path:      dummyPath,
		StartTime: now.Add(-5 * time.Minute),
		EndTime:   now,
		SizeBytes: 4,
	})

	event := camera.Event{
		ID:         "test-cancel",
		CameraName: "cam1",
		Label:      "person",
		Timestamp:  now.Add(-1 * time.Minute),
	}

	// A segment exists, so without honoring ctx the call would proceed to the
	// (failing) trim step. With an already-cancelled context it must abort up
	// front and surface the cancellation rather than doing extraction work.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := rec.SaveClip(ctx, event)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SaveClip with cancelled ctx = %v, want context.Canceled", err)
	}
}

func TestSaveClip_DirCreationError_ReturnsError(t *testing.T) {
	rec, _ := newTestRecorder(t)
	// Saving just after midnight still targets the event's calendar day.
	now := time.Date(2026, time.January, 2, 0, 0, 30, 0, time.Local)
	event := camera.Event{
		ID:         "test-3",
		CameraName: "cam1",
		Label:      "person",
		Timestamp:  now.Add(-time.Minute),
	}
	path := writeDummySegment(t, rec.config.Path, event.CameraName, event.Timestamp, 4)
	mustSaveSegmentRecord(t, rec.db, event.CameraName, path, event.Timestamp, 4)

	// A regular file prevents MkdirAll from creating the clip directory.
	clipDir := filepath.Join(rec.config.Path, event.CameraName, "clips", "2026-01-01")
	if err := os.MkdirAll(filepath.Dir(clipDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clipDir, []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := rec.SaveClip(t.Context(), event)
	var pathErr *os.PathError
	if !errors.As(err, &pathErr) || pathErr.Path != clipDir || pathErr.Op != "mkdir" {
		t.Fatalf("expected mkdir failure at %q, got %v", clipDir, err)
	}
}

func TestSaveClip_ReplacesTheCurrentFileAcrossMidnight(t *testing.T) {
	rec, db := newTestRecorder(t)
	start := time.Date(2026, 1, 2, 0, 30, 0, 0, time.FixedZone("local", 3600))
	event := camera.Event{ID: "retry", CameraName: "cam1", Label: "person", Timestamp: start.Add(5 * time.Second)}
	if err := db.SaveEvent(event); err != nil {
		t.Fatal(err)
	}
	path := copyClipFixture(t, rec, "../media/testdata/sample_segment.mp4")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveSegment(storage.SegmentRecord{Camera: event.CameraName, Path: path, StartTime: start, EndTime: start.Add(3 * time.Minute), SizeBytes: info.Size()}); err != nil {
		t.Fatal(err)
	}

	save := func(e camera.Event, window time.Duration) *camera.Event {
		t.Helper()
		stats, err := rec.SaveClip(t.Context(), e)
		if err != nil {
			t.Fatal(err)
		}
		got, err := db.GetEventByID(e.ID)
		if err != nil || got == nil || !got.ClipAvailable {
			t.Fatalf("saved event %+v, error %v", got, err)
		}
		fi, err := os.Stat(got.ClipPath)
		if err != nil {
			t.Fatal(err)
		}
		if stats.SegmentCount != 1 || stats.ClipDuration != window || stats.OutputBytes != fi.Size() {
			t.Fatalf("stats %+v, want one segment, %v, %d bytes", stats, window, fi.Size())
		}
		// The last GOP can extend beyond the end of the requested window.
		if dur, err := media.ProbeDuration(got.ClipPath); err != nil || dur < window || dur > window+3*time.Second {
			t.Fatalf("clip duration %v, want %v plus at most one GOP, error %v", dur, window, err)
		}
		return got
	}

	// Automatic extraction receives local time. Re-extraction loads UTC
	// from SQLite, which can put the same event on another calendar day.
	initial := save(event, 15*time.Second)
	initial.EndTime = initial.Timestamp.Add(45 * time.Second)
	replacement := save(*initial, time.Minute)
	// A second request can have read the first path before the swap.
	save(*initial, time.Minute)
	for _, old := range []string{initial.ClipPath, replacement.ClipPath} {
		if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("superseded clip %q remains: %v", old, err)
		}
	}
}

func TestPrepareExport_NoSegments(t *testing.T) {
	rec, _ := newTestRecorder(t)

	from := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)

	result, err := rec.PrepareExport(context.Background(), "cam1", from, to)
	if err == nil {
		result.Close()
		t.Fatal("expected error for no segments, got nil")
	}
	if !strings.Contains(err.Error(), "no segments found") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPrepareExport_DeletedSegment(t *testing.T) {
	rec, db := newTestRecorder(t)

	now := time.Now()
	db.SaveSegment(storage.SegmentRecord{
		Camera:    "cam1",
		Path:      filepath.Join(rec.config.Path, "deleted.mp4"),
		StartTime: now.Add(-10 * time.Minute),
		EndTime:   now,
		SizeBytes: 1024,
	})

	result, err := rec.PrepareExport(context.Background(), "cam1", now.Add(-5*time.Minute), now)
	if err == nil {
		result.Close()
		t.Fatal("expected error for deleted segment, got nil")
	}
	if !strings.Contains(err.Error(), "no segments available") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPrepareExportDriveSwapDuringProcessing(t *testing.T) {
	rec, db := newTestRecorder(t)
	root := rec.config.Path
	path := copyClipFixture(t, rec, "../media/testdata/sample_segment.mp4")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Second)
	mustSaveSegmentRecord(t, db, "front", path, start, info.Size())
	var want bytes.Buffer
	if err := media.WriteClip(t.Context(), &want, []media.ClipInput{{Path: path, End: 10 * time.Second}}); err != nil {
		t.Fatal(err)
	}
	var decoy string
	rec.exportProcess = func(ctx context.Context, out io.Writer, inputs []media.ClipInput) error {
		if err := os.Rename(root, root+".saved"); err != nil {
			return err
		}
		decoy = out.(*os.File).Name()
		if err := os.MkdirAll(filepath.Dir(decoy), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(decoy, []byte("unrelated"), 0600); err != nil {
			return err
		}
		// The replacement has no input file at all.
		return media.WriteClip(ctx, out, inputs)
	}
	result, err := rec.PrepareExport(t.Context(), "front", start, start.Add(10*time.Second))
	if err != nil {
		t.Errorf("export during swap: %v", err)
	} else {
		got, err := io.ReadAll(result.File)
		result.Close()
		if err != nil || !bytes.Equal(got, want.Bytes()) {
			t.Errorf("export got %d bytes, want %d: %v", len(got), want.Len(), err)
		}
	}
	if got, err := os.ReadFile(decoy); err != nil || string(got) != "unrelated" {
		t.Errorf("replacement export changed: %q, %v", got, err)
	}
	if files, err := os.ReadDir(filepath.Join(root+".saved", ".exports")); err != nil || len(files) != 0 {
		t.Errorf("original drive has leftover exports: %v, %v", files, err)
	}
}

func TestPrepareExport_ContextCanceledCleansLateOutput(t *testing.T) {
	rec, db := newTestRecorder(t)

	segDir := filepath.Join(rec.config.Path, "cam1", "segments")
	if err := os.MkdirAll(segDir, 0o755); err != nil {
		t.Fatal(err)
	}
	segPath := filepath.Join(segDir, "segment.mp4")
	if err := os.WriteFile(segPath, []byte("segment"), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	if err := db.SaveSegment(storage.SegmentRecord{
		Camera:    "cam1",
		Path:      segPath,
		StartTime: now.Add(-10 * time.Minute),
		EndTime:   now,
		SizeBytes: 7,
	}); err != nil {
		t.Fatal(err)
	}

	started := make(chan string, 1)
	release := make(chan struct{})
	finished := make(chan struct{})
	rec.exportProcess = func(_ context.Context, out io.Writer, _ []media.ClipInput) error {
		started <- out.(*os.File).Name()
		<-release
		_, err := out.Write([]byte("late export"))
		close(finished)
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := rec.PrepareExport(ctx, "cam1", now.Add(-5*time.Minute), now)
		errCh <- err
	}()

	outputPath := <-started
	cancel()

	if err := <-errCh; err != context.Canceled {
		t.Fatalf("PrepareExport() error = %v, want %v", err, context.Canceled)
	}

	close(release)
	<-finished

	deadline := time.Now().Add(2 * time.Second)
	for {
		_, err := os.Stat(outputPath)
		if os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("temporary export file %s was not cleaned up", outputPath)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCameraURL_Registered(t *testing.T) {
	rec, _ := newTestRecorder(t)
	rec.RegisterCamera("cam1", "rtsp://host/stream")

	url := rec.CameraURL("cam1")
	if url != "rtsp://host/stream" {
		t.Errorf("CameraURL = %q, want %q", url, "rtsp://host/stream")
	}
}

func TestCameraURL_NotRegistered(t *testing.T) {
	rec, _ := newTestRecorder(t)

	url := rec.CameraURL("nonexistent")
	if url != "" {
		t.Errorf("CameraURL for unknown camera = %q, want empty", url)
	}
}

func TestStorageStats_EmptyDB(t *testing.T) {
	rec, _ := newTestRecorder(t)

	if _, ok := rec.StorageStats().UsedBytes(); ok {
		t.Fatal("storage reported before first refresh")
	}
	rec.RefreshStats()
	stats := rec.StorageStats()
	if used, ok := stats.UsedBytes(); !ok || used != 0 {
		t.Fatalf("empty database usage = %d, available = %v", used, ok)
	}
	if stats.Segments.TotalBytes != 0 {
		t.Errorf("TotalBytes = %d, want 0", stats.Segments.TotalBytes)
	}
	if stats.Segments.Count != 0 {
		t.Errorf("SegmentCount = %d, want 0", stats.Segments.Count)
	}
	if len(stats.Segments.ByCamera) != 0 {
		t.Errorf("CameraStats should be empty, got %v", stats.Segments.ByCamera)
	}
}

func TestStorageStats_WithSegments(t *testing.T) {
	rec, db := newTestRecorder(t)
	now := time.Now()

	db.SaveSegment(storage.SegmentRecord{
		Camera:    "cam1",
		Path:      "/tmp/s1.mp4",
		StartTime: now.Add(-10 * time.Minute),
		EndTime:   now,
		SizeBytes: 5000,
	})
	db.SaveSegment(storage.SegmentRecord{
		Camera:    "cam2",
		Path:      "/tmp/s2.mp4",
		StartTime: now.Add(-10 * time.Minute),
		EndTime:   now,
		SizeBytes: 3000,
	})

	rec.RefreshStats()
	stats := rec.StorageStats()
	if stats.Segments.TotalBytes != 8000 {
		t.Errorf("TotalBytes = %d, want 8000", stats.Segments.TotalBytes)
	}
	if stats.Segments.Count != 2 {
		t.Errorf("SegmentCount = %d, want 2", stats.Segments.Count)
	}
	if stats.Segments.ByCamera["cam1"] != 5000 {
		t.Errorf("cam1 bytes = %d, want 5000", stats.Segments.ByCamera["cam1"])
	}
	if stats.Segments.ByCamera["cam2"] != 3000 {
		t.Errorf("cam2 bytes = %d, want 3000", stats.Segments.ByCamera["cam2"])
	}
}

func TestRecorderClose_ReturnsWithoutHang(t *testing.T) {
	rec, _ := newTestRecorder(t)

	done := make(chan struct{})
	go func() {
		rec.Close()
		close(done)
	}()

	select {
	case <-done:
		// OK
	case <-time.After(15 * time.Second):
		t.Fatal("recorder.Close() hung for more than 15 seconds")
	}
}
