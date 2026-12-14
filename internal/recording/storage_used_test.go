package recording

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rvben/vedetta/internal/config"
)

func writeDummyClip(t *testing.T, root, cam, name string, size int64) {
	t.Helper()
	dir := filepath.Join(root, cam, "clips", "2026-01-02")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The dashboard and Settings read StorageStats while the Storage page reads
// StorageBreakdown. Both must report the same used figure, clips included.
func TestStorageStatsUsedBytesMatchesBreakdown(t *testing.T) {
	tmp := t.TempDir()
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(tmp)
	r := New(cfg, config.EventConfig{RetainDays: 90}, nil, db, nil, "", "", nil)
	r.RegisterCamera("cam-a", "rtsp://192.0.2.10/a")
	r.RegisterCamera("cam-b", "rtsp://192.0.2.11/b")

	when := time.Now().UTC().Add(-time.Hour)
	seg := writeDummySegment(t, cfg.Path, "cam-a", when, 4000)
	mustSaveSegmentRecord(t, db, "cam-a", seg, when, 4000)
	writeDummyClip(t, cfg.Path, "cam-a", "one.mp4", 700)
	writeDummyClip(t, cfg.Path, "cam-b", "two.mp4", 300)

	r.RefreshStats()
	stats := r.StorageStats()

	if stats.Segments.TotalBytes != 4000 {
		t.Fatalf("TotalBytes = %d, want the 4000 segment bytes", stats.Segments.TotalBytes)
	}
	if stats.ClipBytes != 1000 {
		t.Errorf("ClipBytes = %d, want 1000", stats.ClipBytes)
	}
	if got := stats.CameraClipBytes["cam-a"]; got != 700 {
		t.Errorf("CameraClipBytes[cam-a] = %d, want 700", got)
	}
	if got := stats.CameraClipBytes["cam-b"]; got != 300 {
		t.Errorf("CameraClipBytes[cam-b] = %d, want 300", got)
	}
	got, ok := stats.UsedBytes()
	if !ok || got != 5000 {
		t.Errorf("UsedBytes() = %d, want 5000 (segments plus clips)", got)
	}

	breakdown, err := r.StorageBreakdown()
	if err != nil {
		t.Fatal(err)
	}
	if breakdown.Recording.UsedBytes != got {
		t.Errorf("breakdown used = %d, stats used = %d; the pages would disagree",
			breakdown.Recording.UsedBytes, got)
	}
}

func TestStorageClipReadFailureAndRecovery(t *testing.T) {
	for _, path := range []string{"cam-b", "cam-b/clips"} {
		t.Run(path, func(t *testing.T) {
			r, _ := newTestRecorder(t)
			for _, name := range []string{"cam-a", "cam-b", "no-clips"} {
				r.RegisterCamera(name, "")
			}
			root := r.config.Path
			writeDummyClip(t, root, "cam-a", "first.mp4", 700)
			blocked := filepath.Join(root, path)
			if err := os.MkdirAll(filepath.Dir(blocked), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(blocked, []byte("not a directory"), 0o644); err != nil {
				t.Fatal(err)
			}
			r.RefreshStats()
			if got, ok := r.StorageStats().UsedBytes(); ok {
				t.Errorf("incomplete clip walk reported %d bytes", got)
			}
			if out, err := r.StorageBreakdown(); err == nil {
				t.Errorf("incomplete breakdown reported %d bytes", out.Recording.UsedBytes)
			}
			if err := os.Remove(blocked); err != nil {
				t.Fatal(err)
			}
			writeDummyClip(t, root, "cam-b", "second.mp4", 300)
			r.RefreshStats()
			if got, ok := r.StorageStats().UsedBytes(); !ok || got != 1000 {
				t.Errorf("after recovery got %d bytes, available %v", got, ok)
			}
			out, err := r.StorageBreakdown()
			if err != nil || out.Recording.UsedBytes != 1000 {
				t.Fatalf("after recovery got %+v, error %v", out, err)
			}
		})
	}
}

func TestStorageSnapshotReadFailureAndRecovery(t *testing.T) {
	r, db := newTestRecorder(t)
	dir := filepath.Join(r.config.Path, "snapshots")
	now := time.Now().UTC()
	mustInsertEvent(t, db, "cam", now, now, "", filepath.Join(dir, "current.jpg"))
	mustInsertEvent(t, db, "cam", now, now, "", filepath.Join(dir, "expired.jpg"))
	if err := os.WriteFile(dir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := r.StorageBreakdown(); err == nil {
		t.Errorf("failed snapshot stat reported %d bytes", out.Snapshots.UsedBytes)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "current.jpg"), []byte("saved"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := r.StorageBreakdown()
	if err != nil || out.Snapshots.UsedBytes != 5 {
		t.Fatalf("expected 5 bytes after recovery with an expired reference, got %+v, error %v", out, err)
	}
}

func TestStorageOpenSegmentStatFailure(t *testing.T) {
	r, _ := newTestRecorder(t)
	r.RegisterCamera("porch", "")
	path := filepath.Join(r.config.Path, "porch", "live.mp4")
	r.RegisterFakeOpenConsumer("porch", path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := r.StorageBreakdown(); err == nil {
		t.Errorf("missing active segment reported %d bytes", out.Recording.SegmentBytes)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := r.StorageBreakdown(); err == nil {
		t.Errorf("directory counted as %d bytes of active footage", out.Recording.SegmentBytes)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := r.StorageBreakdown()
	if err != nil || out.Recording.SegmentBytes != 5 {
		t.Fatalf("expected 5 active bytes after recovery, got %+v, error %v", out, err)
	}
}

func TestStorageClipDirectoryAlias(t *testing.T) {
	r, _ := newTestRecorder(t)
	r.RegisterCamera("porch", "")
	root := filepath.Join(r.config.Path, "porch")
	writeDummySegment(t, r.config.Path, "porch", time.Now(), 128)
	if err := os.Symlink("segments", filepath.Join(root, "clips")); err != nil {
		t.Fatal(err)
	}
	if out, err := r.StorageBreakdown(); err == nil {
		t.Fatalf("counted %d segment bytes as clips", out.Recording.ClipBytes)
	}
}

func TestStorageSegmentFinalizedDuringRead(t *testing.T) {
	r, db := newTestRecorder(t)
	r.RegisterCamera("porch", "")
	when := time.Now().UTC().Add(-time.Minute)
	path := writeDummySegment(t, r.config.Path, "porch", when, 500)
	// Rotation can finalize the row after the list of open paths is sampled.
	r.RegisterFakeOpenConsumer("porch", path)
	mustSaveSegmentRecord(t, db, "porch", path, when, 500)
	out, err := r.StorageBreakdown()
	if err != nil {
		t.Fatal(err)
	}
	if out.Recording.SegmentBytes != 500 {
		t.Errorf("finalized segment counted as %d bytes", out.Recording.SegmentBytes)
	}
}

func TestStorageMissingSnapshotVolume(t *testing.T) {
	cfg := newTestRecConfig(t.TempDir())
	db := openTestStorageDB(t)
	dir := filepath.Join(t.TempDir(), "snapshots")
	r := New(cfg, config.EventConfig{}, nil, db, nil, dir, "", nil)
	path := filepath.Join(dir, "current.jpg")
	now := time.Now().UTC()
	mustInsertEvent(t, db, "cam", now, now, "", path)
	if out, err := r.StorageBreakdown(); err == nil {
		t.Errorf("missing indexed snapshot volume reported %d bytes", out.Snapshots.UsedBytes)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("saved"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := r.StorageBreakdown()
	if err != nil || out.Snapshots.UsedBytes != 5 {
		t.Fatalf("expected 5 bytes on reconnect, got %+v, error %v", out, err)
	}
}

func TestStorageDisconnectDuringBreakdown(t *testing.T) {
	r, _ := newTestRecorder(t)
	r.RegisterCamera("porch", "")
	root := r.config.Path
	writeDummyClip(t, root, "porch", "clip.mp4", 100)
	// Hold the projection read so the first request cannot publish its
	// breakdown until the second request has observed the disconnect.
	r.statsMu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := r.StorageBreakdown()
		done <- err
	}()
	func() {
		defer r.statsMu.Unlock()
		deadline := time.Now().Add(3 * time.Second)
		for {
			cache := r.storageCache.Load()
			cache.clipMu.Lock()
			measured := cache.clips != nil
			cache.clipMu.Unlock()
			if measured {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("first scan did not finish")
			}
			time.Sleep(time.Millisecond)
		}
		if err := os.Rename(root, root+".offline"); err != nil {
			t.Fatal(err)
		}
		if _, err := r.StorageBreakdown(); err == nil {
			t.Fatal("missing disconnect error")
		}
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root+".offline", root); err != nil {
		t.Fatal(err)
	}
	writeDummyClip(t, root, "porch", "clip.mp4", 300)
	out, err := r.StorageBreakdown()
	if err != nil || out.Recording.ClipBytes != 300 {
		t.Fatalf("late breakdown hid the new clip size: %+v, error %v", out, err)
	}
}

func TestStorageWeekRollsAtUTCMidnight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, db := newTestRecorder(t)
		r.RegisterCamera("porch", "")
		today := time.Now().UTC().Truncate(24 * time.Hour)
		mustSaveSegmentRecord(t, db, "porch", "edge.mp4", today.AddDate(0, 0, -6), 500)
		midnight := today.AddDate(0, 0, 1)
		time.Sleep(time.Until(midnight) - time.Second)
		check := func(want int64) {
			t.Helper()
			out, err := r.StorageBreakdown()
			if err != nil {
				t.Fatal(err)
			}
			if got := out.Cameras[0].Last7dBytes; got != want {
				t.Fatalf("at %v got %d bytes for the week, want %d", time.Now().UTC(), got, want)
			}
		}
		check(500)
		// A clock correction can leave a fresh page dated tomorrow.
		cache := r.storageCache.Load()
		cache.pageAt = midnight
		cache.page.Cameras[0].Last7dBytes = 0
		check(500)
		time.Sleep(time.Second)
		check(0)
	})
}
