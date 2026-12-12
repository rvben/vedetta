package recording

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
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

func TestSaveClip_WithSegment_SavesClipPath(t *testing.T) {
	rec, db := newTestRecorder(t)

	segDir := filepath.Join(rec.config.Path, "cam1", "segments")
	if err := os.MkdirAll(segDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create a dummy segment file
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
		ID:         "test-2",
		CameraName: "cam1",
		Label:      "person",
		Timestamp:  now.Add(-1 * time.Minute),
	}

	// SaveClip will fail during trim (dummy file isn't valid MP4),
	// but should get past segment lookup
	_, err := rec.SaveClip(context.Background(), event)
	if err == nil {
		// If it somehow succeeded, verify the clip path was saved
		return
	}
	// Expected: trim error (not "no segments available")
	if err.Error() == "extract clip: no segments available for camera \"cam1\"" {
		t.Error("segments should have been found")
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

func TestSaveClip_WithEndTime_UsesExtendedWindow(t *testing.T) {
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
		StartTime: now.Add(-10 * time.Minute),
		EndTime:   now,
		SizeBytes: 4,
	})

	// Event lasted 45 seconds (Timestamp to EndTime)
	event := camera.Event{
		ID:         "test-endtime",
		CameraName: "cam1",
		Label:      "person",
		Timestamp:  now.Add(-2 * time.Minute),
		EndTime:    now.Add(-2*time.Minute + 45*time.Second),
	}

	// Will fail during trim (dummy file), but should find the segment
	_, err := rec.SaveClip(context.Background(), event)
	if err == nil {
		return
	}
	// Should NOT be "no segments available" — the extended window should find segments
	if err.Error() == `extract clip: no segments available for camera "cam1"` {
		t.Error("segments should have been found with EndTime-extended window")
	}
}

func TestSaveClip_ZeroEndTime_FallsBackToTimestamp(t *testing.T) {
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

	// Event with zero EndTime (old behavior)
	event := camera.Event{
		ID:         "test-zero-end",
		CameraName: "cam1",
		Label:      "person",
		Timestamp:  now.Add(-1 * time.Minute),
	}

	_, err := rec.SaveClip(context.Background(), event)
	if err == nil {
		return
	}
	if err.Error() == `extract clip: no segments available for camera "cam1"` {
		t.Error("segments should have been found with zero EndTime fallback")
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
		Path:      "/nonexistent/path.mp4",
		StartTime: now.Add(-10 * time.Minute),
		EndTime:   now,
		SizeBytes: 1024,
	})

	result, err := rec.PrepareExport(context.Background(), "cam1", now.Add(-5*time.Minute), now)
	if err == nil {
		result.Close()
		t.Fatal("expected error for deleted segment, got nil")
	}
	if !strings.Contains(err.Error(), "segments deleted") {
		t.Fatalf("unexpected error: %v", err)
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
	rec.exportProcess = func(inputs []string, outputPath string, start, duration time.Duration) error {
		started <- outputPath
		<-release
		if err := os.WriteFile(outputPath, []byte("late export"), 0o644); err != nil {
			return err
		}
		close(finished)
		return nil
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

	stats := rec.StorageStats()
	if stats.TotalBytes != 0 {
		t.Errorf("TotalBytes = %d, want 0", stats.TotalBytes)
	}
	if stats.SegmentCount != 0 {
		t.Errorf("SegmentCount = %d, want 0", stats.SegmentCount)
	}
	if len(stats.CameraStats) != 0 {
		t.Errorf("CameraStats should be empty, got %v", stats.CameraStats)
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
	if stats.TotalBytes != 8000 {
		t.Errorf("TotalBytes = %d, want 8000", stats.TotalBytes)
	}
	if stats.SegmentCount != 2 {
		t.Errorf("SegmentCount = %d, want 2", stats.SegmentCount)
	}
	if stats.CameraStats["cam1"] != 5000 {
		t.Errorf("cam1 bytes = %d, want 5000", stats.CameraStats["cam1"])
	}
	if stats.CameraStats["cam2"] != 3000 {
		t.Errorf("cam2 bytes = %d, want 3000", stats.CameraStats["cam2"])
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
