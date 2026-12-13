package recording

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/storage"
)

func setTestStorageCap(t *testing.T, rec *Recorder) {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.yml")
	const settings = `recording:
  max_storage: 4B
auth:
  users: [{username: test, password_hash: unused}]
`
	if err := os.WriteFile(cfgPath, []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Recording.Path = rec.config.Path
	rec.config = cfg.Recording
}

func TestStorageCapReleasesLockWhenOldestBatchCannotBeRemoved(t *testing.T) {
	rec, db := newTestRecorder(t)
	setTestStorageCap(t, rec)
	path := seedEmergencySegment(t, rec, "blocked", 2*time.Hour)
	// A nonempty directory makes removal fail even when tests run as root.
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".saved", filepath.Join(path, "video")); err != nil {
		t.Fatal(err)
	}

	original := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(original) })
	done := make(chan struct{})
	go func() {
		rec.runCleanup()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("storage cap kept retrying the same failed batch under the cleanup lock")
	}
	if !rec.segmentOpMu.TryLock() {
		t.Fatal("cleanup lock still held")
	}
	rec.segmentOpMu.Unlock()
	if seg, err := db.GetSegmentByPath(path); err != nil || seg == nil {
		t.Fatalf("failed removal lost the index entry, error %v", err)
	}
	if err := os.Rename(path, path+".aside"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(path+".aside", "video"), path); err != nil {
		t.Fatal(err)
	}
	rec.runCleanup()
	if seg, err := db.GetSegmentByPath(path); err != nil || seg != nil {
		t.Fatalf("next cleanup should enforce the cap, got %v, error %v", seg, err)
	}
}

// TestCleanSegments_RemovesOrphanCameraRows verifies that retention cleanup
// deletes expired segment rows from cameras that no longer exist in the
// filesystem — i.e., cameras that were removed from the config but whose
// DB rows were never cleaned up.
//
// Regression test for a bug where cleanSegments iterated filesystem
// directories via listCameras(), so segments belonging to a deleted camera
// directory were invisible to cleanup and lived in the DB forever.
func TestCleanSegments_RemovesOrphanCameraRows(t *testing.T) {
	rec, db := newTestRecorder(t)
	rec.config.RetainDays = 7

	// Seed an expired segment for a camera whose filesystem directory does
	// NOT exist (simulating a camera that was removed from the config).
	oldPath := filepath.Join(rec.config.Path, "deleted_camera", "segments", "old.mp4")
	if err := os.MkdirAll(filepath.Dir(oldPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldPath, []byte("expired"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveSegment(storage.SegmentRecord{
		Camera:    "deleted_camera",
		Path:      oldPath,
		StartTime: time.Now().Add(-20 * 24 * time.Hour),
		EndTime:   time.Now().Add(-20 * 24 * time.Hour).Add(10 * time.Minute),
		SizeBytes: 7,
	}); err != nil {
		t.Fatal(err)
	}

	// Remove the filesystem directory to simulate the camera being gone —
	// the old file-based listCameras() would return nothing, missing this
	// segment entirely.
	if err := os.RemoveAll(filepath.Join(rec.config.Path, "deleted_camera")); err != nil {
		t.Fatal(err)
	}
	// Restore just the file so RemoveSegment's os.Remove call is a no-op
	// (simulating the real scenario where the file is also gone).

	// Also seed a current segment for an active camera to make sure it stays.
	activeSegDir := filepath.Join(rec.config.Path, "active_camera", "segments")
	if err := os.MkdirAll(activeSegDir, 0o755); err != nil {
		t.Fatal(err)
	}
	activePath := filepath.Join(activeSegDir, "fresh.mp4")
	if err := os.WriteFile(activePath, []byte("fresh"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveSegment(storage.SegmentRecord{
		Camera:    "active_camera",
		Path:      activePath,
		StartTime: time.Now().Add(-1 * time.Hour),
		EndTime:   time.Now(),
		SizeBytes: 5,
	}); err != nil {
		t.Fatal(err)
	}

	// Run the cleanup.
	rec.cleanSegments()

	// The orphan segment should be gone from the DB.
	if existing, _ := db.GetSegmentByPath(oldPath); existing != nil {
		t.Errorf("expected orphan segment to be deleted from DB, but it still exists")
	}

	// The active segment should still be present.
	if existing, _ := db.GetSegmentByPath(activePath); existing == nil {
		t.Error("expected active segment to remain, but it was deleted")
	}
}

// TestCleanSegments_KeepsRecentSegments ensures cleanup doesn't remove
// segments within the retention window.
func TestCleanSegments_KeepsRecentSegments(t *testing.T) {
	rec, db := newTestRecorder(t)
	rec.config.RetainDays = 7

	segDir := filepath.Join(rec.config.Path, "cam1", "segments")
	if err := os.MkdirAll(segDir, 0o755); err != nil {
		t.Fatal(err)
	}
	recentPath := filepath.Join(segDir, "recent.mp4")
	if err := os.WriteFile(recentPath, []byte("recent"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveSegment(storage.SegmentRecord{
		Camera:    "cam1",
		Path:      recentPath,
		StartTime: time.Now().Add(-3 * 24 * time.Hour),
		EndTime:   time.Now().Add(-3 * 24 * time.Hour).Add(10 * time.Minute),
		SizeBytes: 6,
	}); err != nil {
		t.Fatal(err)
	}

	rec.cleanSegments()

	if existing, _ := db.GetSegmentByPath(recentPath); existing == nil {
		t.Error("expected recent segment to remain, but it was deleted")
	}
}

// TestCleanSegments_PerCameraRetention verifies that per-camera retain_days
// overrides are honoured: a shorter override deletes earlier, a longer
// override keeps segments beyond the global window, and cameras without an
// explicit override fall back to the global setting.
func TestCleanSegments_PerCameraRetention(t *testing.T) {
	rec, db := newTestRecorder(t)
	rec.config.RetainDays = 7
	rec.cameraRetention = map[string]int{
		"cam_short": 1,  // shorter than global → 1.5d-old must be deleted
		"cam_long":  30, // longer than global → 10d-old must be kept
	}
	now := time.Now()

	seed := func(cam string, age time.Duration) string {
		end := now.Add(-age)
		segDir := filepath.Join(rec.config.Path, cam, "segments")
		if err := os.MkdirAll(segDir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(segDir, fmt.Sprintf("%s_%d.mp4", cam, age))
		if err := os.WriteFile(path, []byte("seg"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := db.SaveSegment(storage.SegmentRecord{
			Camera:    cam,
			Path:      path,
			StartTime: end.Add(-10 * time.Minute),
			EndTime:   end,
			SizeBytes: 3,
		}); err != nil {
			t.Fatal(err)
		}
		return path
	}

	shortYoung := seed("cam_short", 12*time.Hour)       // < 1d → keep
	shortOld := seed("cam_short", 36*time.Hour)         // > 1d → delete
	longOld := seed("cam_long", 10*24*time.Hour)        // > 7d but < 30d → keep
	defaultYoung := seed("cam_default", 3*24*time.Hour) // < 7d → keep
	defaultOld := seed("cam_default", 8*24*time.Hour)   // > 7d → delete

	rec.cleanSegments()

	cases := []struct {
		path     string
		wantKept bool
		label    string
	}{
		{shortYoung, true, "cam_short young"},
		{shortOld, false, "cam_short old (override)"},
		{longOld, true, "cam_long old (override extends)"},
		{defaultYoung, true, "cam_default young"},
		{defaultOld, false, "cam_default old (global)"},
	}
	for _, tc := range cases {
		seg, _ := db.GetSegmentByPath(tc.path)
		kept := seg != nil
		if kept != tc.wantKept {
			t.Errorf("%s: kept=%v, want=%v", tc.label, kept, tc.wantKept)
		}
	}
}

func TestRunCleanupHoldsSegmentOpMu(t *testing.T) {
	r := &Recorder{} // zero-value; subsystems are nil

	done := make(chan struct{})
	go func() {
		defer func() {
			// runCleanupLocked nil-derefs on r.db; recover so the wrapper's
			// deferred Unlock still fires and the lock is released cleanly.
			recover()
			close(done)
		}()
		r.runCleanup()
	}()

	select {
	case <-done:
		// runCleanup returned (via recover); lock must now be free.
		if !r.segmentOpMu.TryLock() {
			t.Fatal("expected segmentOpMu released after runCleanup")
		}
		r.segmentOpMu.Unlock()
	case <-time.After(100 * time.Millisecond):
		t.Fatal("runCleanup did not return within deadline")
	}
}

func TestSpaceReclamationWaitsForSegmentSize(t *testing.T) {
	for _, action := range []string{"cap", "manual", "emergency"} {
		t.Run(action, func(t *testing.T) {
			r, db := newTestRecorder(t)
			start := time.Now().Add(-4 * time.Hour)
			dir := filepath.Join(r.config.Path, "cam", "segments")
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "interrupted.mp4")
			writeProbeableSegment(t, path)
			mustSaveSegmentRecord(t, db, "cam", path, start, 0)
			newer := writeDummySegment(t, r.config.Path, "cam", start.Add(time.Hour), 100)
			mustSaveSegmentRecord(t, db, "cam", newer, start.Add(time.Hour), 100)
			switch action {
			case "cap":
				setTestStorageCap(t, r)
				r.runCleanup()
			case "manual":
				res, err := r.DeleteStorage(DeleteRequest{Target: DeleteFreeBytes, FreeBytesTarget: 100})
				if err != nil || res.Segments != 1 || res.Bytes != 100 {
					t.Errorf("delete %+v, error %v", res, err)
				}
			case "emergency":
				disk := r.segments.Disk()
				disk.SetThreshold(disk.Total()+1, nil)
				cfg := config.UrgentCleanupConfig{Enabled: true, MinRetention: time.Hour, BatchSize: 1}
				if n, err := r.EmergencyDelete(t.Context(), cfg); err != nil || n != 1 {
					t.Fatalf("removed %d, error %v", n, err)
				}
			}
			if _, err := os.Stat(newer); !os.IsNotExist(err) {
				t.Error("finalized recording was not reclaimed", err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal("removed unmeasured recording", err)
			}
			r.segments.ScanExistingSegments("cam", dir)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if size, err := db.TotalStorageBytes(); err != nil || size != info.Size() {
				t.Fatalf("size after scan = %d, want %d, error %v", size, info.Size(), err)
			}
			if action == "cap" {
				r.runCleanup()
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatal("did not enforce cap on recovered file", err)
				}
			}
		})
	}
}
