package recording

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/storage"
)

// saveFormerPathSegments indexes count segments, older than any other, whose
// paths belong to a recording directory that is no longer configured.
func saveFormerPathSegments(t *testing.T, db *storage.DB, count int, size int64) string {
	t.Helper()
	former := t.TempDir()
	for i := range count {
		start := time.Now().Add(-100*time.Hour + time.Duration(i)*time.Minute)
		mustSaveSegmentRecord(t, db, "cam", filepath.Join(former, "cam", "segments", fmt.Sprintf("old%d.mp4", i)), start, size)
	}
	return former
}

// Entries left by a changed recording.path are the oldest in the index. They
// must not stop the storage cap from reaching the recordings on this drive.
func TestStorageCapPassesEntriesFromAFormerPath(t *testing.T) {
	rec, db := newTestRecorder(t)
	setTestStorageCap(t, rec)
	path := seedEmergencySegment(t, rec, "current", 2*time.Hour)
	former := saveFormerPathSegments(t, db, 25, 10)
	kept := filepath.Join(former, "cam", "segments", "old0.mp4")
	if err := os.MkdirAll(filepath.Dir(kept), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}

	rec.runCleanup()

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("segment over the cap is still on disk, error %v", err)
	}
	if left, err := db.GetAllSegments("cam"); err != nil || len(left) != 0 {
		t.Errorf("%d index entries left, want 0, error %v", len(left), err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("a file outside the recording directory was removed: %v", err)
	}
}

func TestEmergencyDeletePassesEntriesFromAFormerPath(t *testing.T) {
	rec, cfg := lowSpaceRecorder(t)
	path := seedEmergencySegment(t, rec, "current", 2*time.Hour)
	saveFormerPathSegments(t, rec.db, cfg.BatchSize, 10)

	if _, err := rec.EmergencyDelete(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("emergency cleanup freed nothing, error %v", err)
	}
}

// Freeing an amount of space means space on this drive.
func TestFreeBytesPassesEntriesFromAFormerPath(t *testing.T) {
	rec, _ := newTestRecorder(t)
	path := seedEmergencySegment(t, rec, "current", 2*time.Hour)
	seg, err := rec.db.GetSegmentByPath(path)
	if err != nil || seg == nil {
		t.Fatalf("seeded segment missing, error %v", err)
	}
	saveFormerPathSegments(t, rec.db, 3, seg.SizeBytes)

	res, err := rec.DeleteStorage(DeleteRequest{Target: DeleteFreeBytes, FreeBytesTarget: seg.SizeBytes})
	if err != nil {
		t.Fatal(err)
	}
	if res.Segments != 1 || res.Bytes != seg.SizeBytes {
		t.Errorf("reported %d files and %d bytes, want 1 and %d", res.Segments, res.Bytes, seg.SizeBytes)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("nothing was freed, error %v", err)
	}
}

// A drive moved to a new path keeps its layout. The scan at startup covers
// enabled cameras only, so an entry can still name the former path when its
// file is due.
func TestCleanupFindsMovedFilesOfADisabledCamera(t *testing.T) {
	rec, db := newTestRecorder(t)
	setTestStorageCap(t, rec)
	path := seedEmergencySegment(t, rec, "moved", 2*time.Hour)
	seg, err := db.GetSegmentByPath(path)
	if err != nil || seg == nil {
		t.Fatalf("seeded segment missing, error %v", err)
	}
	if err := db.RelocateSegment(seg.ID, filepath.Join(t.TempDir(), "cam", "segments", filepath.Base(path))); err != nil {
		t.Fatal(err)
	}

	rec.runCleanup()

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the moved file was dropped from the index and left on the drive, error %v", err)
	}
}

// The confirmation names what the preview found. The deletion must not go on to
// recordings the preview left out, however many old entries have no file.
func TestFreeBytesPreviewNamesWhatIsDeleted(t *testing.T) {
	for _, tc := range []struct {
		name      string
		makeFirst func(t *testing.T, rec *Recorder)
		want      []string
	}{
		{"entries without a file", func(t *testing.T, rec *Recorder) {
			saveFormerPathSegments(t, rec.db, 300, 1000)
		}, []string{"garage"}},
		{"file that cannot be deleted", func(t *testing.T, rec *Recorder) {
			start := time.Now().Add(-90 * time.Hour)
			path := filepath.Join(rec.config.Path, "porch", "segments", "stuck.mp4")
			if err := os.MkdirAll(filepath.Join(path, "child"), 0o755); err != nil {
				t.Fatal(err)
			}
			mustSaveSegmentRecord(t, rec.db, "porch", path, start, 1000)
		}, []string{"porch"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, db := newTestRecorder(t)
			tc.makeFirst(t, rec)
			files := map[string]string{}
			for i, camera := range []string{"garage", "garden"} {
				start := time.Now().Add(-time.Duration(50-i) * time.Hour)
				files[camera] = writeDummySegment(t, rec.config.Path, camera, start, 1000)
				mustSaveSegmentRecord(t, db, camera, files[camera], start, 1000)
			}
			req := DeleteRequest{Target: DeleteFreeBytes, FreeBytesTarget: 1000, DryRun: true}

			preview, err := rec.DeleteStorage(req)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(preview.Cameras, tc.want) || preview.Segments != 1 || preview.Bytes != 1000 {
				t.Errorf("preview = %+v, want one segment of 1000 bytes from %v", preview, tc.want)
			}
			req.DryRun = false
			if _, err := rec.DeleteStorage(req); err != nil {
				t.Fatal(err)
			}
			for camera, path := range files {
				_, err := os.Stat(path)
				if gone := errors.Is(err, os.ErrNotExist); gone != slices.Contains(tc.want, camera) {
					t.Errorf("%s: deleted = %v, but the preview named %v", camera, gone, preview.Cameras)
				}
			}
		})
	}
}

// A large deletion takes long enough for a recording to end while it runs. The
// preview left that recording out, so it stays.
func TestFreeBytesKeepsARecordingThatEndsMeanwhile(t *testing.T) {
	rec, db := newTestRecorder(t)
	start := time.Now().Add(-100 * time.Hour)
	var first string
	for i := range 300 {
		at := start.Add(time.Duration(i) * time.Minute)
		path := writeDummySegment(t, rec.config.Path, "garage", at, 10)
		mustSaveSegmentRecord(t, db, "garage", path, at, 10)
		if i == 0 {
			first = path
		}
	}
	now := time.Now()
	open := writeDummySegment(t, rec.config.Path, "garage", now, 10)
	mustSaveSegmentRecord(t, db, "garage", open, now, 0)
	recording := rec.RegisterFakeOpenConsumer("garage", open)

	ended := make(chan error, 1)
	go func() {
		for {
			if _, err := os.Stat(first); errors.Is(err, os.ErrNotExist) {
				break
			}
			time.Sleep(100 * time.Microsecond)
		}
		recording.SetTestState("garage", "")
		ended <- db.SaveSegment(storage.SegmentRecord{Camera: "garage", Path: open, StartTime: now, EndTime: now.Add(time.Minute), SizeBytes: 10})
	}()
	res, err := rec.DeleteStorage(DeleteRequest{Target: DeleteFreeBytes, FreeBytesTarget: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	if res.Segments != 300 {
		t.Errorf("deleted %d recordings, want 300", res.Segments)
	}
	if _, err := os.Stat(open); err != nil {
		t.Errorf("the recording that ended during the deletion is gone: %v", err)
	}
}

// A preview without the drive must not promise space.
func TestFreeBytesPreviewNeedsTheDrive(t *testing.T) {
	rec, _ := newTestRecorder(t)
	seedEmergencySegment(t, rec, "current", 2*time.Hour)
	if err := os.Rename(rec.config.Path, rec.config.Path+".offline"); err != nil {
		t.Fatal(err)
	}
	res, err := rec.DeleteStorage(DeleteRequest{Target: DeleteFreeBytes, FreeBytesTarget: 5, DryRun: true})
	if !errors.Is(err, errVolumeUnavailable) {
		t.Errorf("preview = %+v, error %v, want %v", res, err, errVolumeUnavailable)
	}
}

// Another program can free the space while the cleanup drops entries without a
// file. No recording may go after that.
func TestEmergencyDeleteStopsOnceThereIsSpace(t *testing.T) {
	rec, _ := newTestRecorder(t)
	rec.segments.Disk().SetThreshold(1000, nil)
	cfg := config.UrgentCleanupConfig{Enabled: true, MinRetention: time.Hour, BatchSize: 2}
	saveFormerPathSegments(t, rec.db, cfg.BatchSize, 10)
	path := seedEmergencySegment(t, rec, "current", 2*time.Hour)
	readings := []uint64{0, 1500, 1500}
	freeSpace := func() (uint64, error) {
		available := readings[0]
		if len(readings) > 1 {
			readings = readings[1:]
		}
		return available, nil
	}

	rec.segmentOpMu.Lock()
	deleted, err := rec.emergencyDeleteLocked(t.Context(), cfg, freeSpace)
	rec.segmentOpMu.Unlock()
	if err != nil || deleted != 0 {
		t.Errorf("deleted %d, want 0, error %v", deleted, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("a recording was deleted with enough space free: %v", err)
	}
}

// A file that is gone is gone, whatever happens to the index.
func TestDeletedFileCountsWhenTheIndexFails(t *testing.T) {
	rec, _ := newTestRecorder(t)
	path := seedEmergencySegment(t, rec, "current", 2*time.Hour)
	seg, err := rec.db.GetSegmentByPath(path)
	if err != nil || seg == nil {
		t.Fatalf("seeded segment missing, error %v", err)
	}
	if err := rec.db.Close(); err != nil {
		t.Fatal(err)
	}
	found, err := rec.deleteSegment(*seg, false)
	if err != nil || !found {
		t.Errorf("found = %v, error %v, want the deleted file counted", found, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("file is still there, error %v", err)
	}
}
