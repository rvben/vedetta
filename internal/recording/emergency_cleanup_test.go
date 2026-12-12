package recording

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/storage"
)

func seedEmergencySegment(t *testing.T, rec *Recorder, name string, age time.Duration) string {
	t.Helper()
	dir := filepath.Join(rec.config.Path, "cam", "segments")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+".mp4")
	if err := os.WriteFile(path, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	end := time.Now().Add(-age)
	seedSegments(t, rec.segments, []storage.SegmentRecord{{
		Camera: "cam", Path: path, StartTime: end.Add(-10 * time.Minute), EndTime: end, SizeBytes: 5,
	}})
	return path
}

func TestUrgentCleanupPreservesIndexWhenVolumeDisappears(t *testing.T) {
	for _, tc := range []struct {
		name     string
		age      time.Duration
		replaced bool
	}{
		{"emergency", 2 * time.Hour, false},
		{"normal retention", 48 * time.Hour, false},
		{"empty mount point", 2 * time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, cfg := lowSpaceRecorder(t)
			rec.config.UrgentCleanup = cfg
			rec.config.RetainDays = 1
			path := seedEmergencySegment(t, rec, "old", tc.age)
			disk := rec.segments.Disk()
			if disk.Available() >= disk.MinRequired() {
				t.Fatal("expected low space before losing the volume")
			}
			offline := rec.config.Path + ".offline"
			if err := os.Rename(rec.config.Path, offline); err != nil {
				t.Fatal(err)
			}

			if tc.replaced {
				if err := os.Mkdir(rec.config.Path, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			rec.runUrgentCleanup(t.Context())
			if tc.replaced {
				if err := os.Rename(rec.config.Path, rec.config.Path+".replacement"); err != nil {
					t.Fatal(err)
				}
			}

			if err := os.Rename(offline, rec.config.Path); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal(err)
			}
			if seg, err := rec.db.GetSegmentByPath(path); err != nil {
				t.Fatal(err)
			} else if seg == nil {
				t.Fatal("recording lost its index entry while the volume was offline")
			}
		})
	}
}

func TestEmergencyDeleteSkipsHealthyDisk(t *testing.T) {
	rec, _ := newTestRecorder(t)
	path := seedEmergencySegment(t, rec, "old", 2*time.Hour)
	rec.segments.Disk().SetThreshold(1, nil)
	cfg := config.UrgentCleanupConfig{Enabled: true, MinRetention: time.Hour, BatchSize: 50}
	deleted, err := rec.EmergencyDelete(t.Context(), cfg)
	if err != nil || deleted != 0 {
		t.Fatalf("healthy disk: deleted %d, want 0, error %v", deleted, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestEmergencyDeleteRejectsCachedReadingAfterVolumeLoss(t *testing.T) {
	rec, cfg := lowSpaceRecorder(t)
	seedEmergencySegment(t, rec, "old", 2*time.Hour)
	if err := os.Rename(rec.config.Path, rec.config.Path+".offline"); err != nil {
		t.Fatal(err)
	}
	deleted, err := rec.EmergencyDelete(t.Context(), cfg)
	if deleted != 0 || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("offline volume: deleted %d, error %v, want 0 and a missing-path error", deleted, err)
	}
}

// Force low space without filling the host filesystem or depending on its size.
func lowSpaceRecorder(t *testing.T) (*Recorder, config.UrgentCleanupConfig) {
	t.Helper()
	rec, _ := newTestRecorder(t)
	disk := rec.segments.Disk()
	disk.SetThreshold(disk.Total()+1, nil)
	return rec, config.UrgentCleanupConfig{Enabled: true, MinRetention: time.Hour, BatchSize: 50}
}

func TestEmergencyDeleteHonorsMinRetention(t *testing.T) {
	rec, cfg := lowSpaceRecorder(t)
	seedEmergencySegment(t, rec, "oldest", 4*time.Hour)
	seedEmergencySegment(t, rec, "older", 3*time.Hour)
	seedEmergencySegment(t, rec, "eligible", 2*time.Hour)
	recent := seedEmergencySegment(t, rec, "recent", 30*time.Minute)
	newest := seedEmergencySegment(t, rec, "newest", 5*time.Minute)

	deleted, err := rec.EmergencyDelete(t.Context(), cfg)
	if err != nil || deleted != 3 {
		t.Fatalf("deleted %d, want 3, error %v", deleted, err)
	}
	remaining, err := rec.db.GetAllSegments("cam")
	if err != nil || len(remaining) != 2 {
		t.Fatalf("remaining %v, want two recent segments, error %v", remaining, err)
	}
	for _, path := range []string{recent, newest} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
		if seg, err := rec.db.GetSegmentByPath(path); err != nil || seg == nil {
			t.Fatalf("missing recent segment %q in index, error %v", path, err)
		}
	}
}

func TestEmergencyDeleteDisabled(t *testing.T) {
	rec, cfg := lowSpaceRecorder(t)
	path := seedEmergencySegment(t, rec, "old", 4*time.Hour)
	cfg.Enabled = false
	deleted, err := rec.EmergencyDelete(t.Context(), cfg)
	if err != nil || deleted != 0 {
		t.Fatalf("disabled: deleted %d, want 0, error %v", deleted, err)
	}
	if seg, err := rec.db.GetSegmentByPath(path); err != nil || seg == nil {
		t.Fatalf("missing segment with cleanup disabled, error %v", err)
	}
}

func TestEmergencyDeleteContextCanceled(t *testing.T) {
	rec, cfg := lowSpaceRecorder(t)
	seedEmergencySegment(t, rec, "old", 4*time.Hour)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	deleted, err := rec.EmergencyDelete(ctx, cfg)
	if err != nil || deleted != 0 {
		t.Fatalf("canceled: deleted %d, want 0, error %v", deleted, err)
	}
}

func TestEmergencyDeleteNoCandidates(t *testing.T) {
	rec, cfg := lowSpaceRecorder(t)
	seedEmergencySegment(t, rec, "recent", 30*time.Minute)
	deleted, err := rec.EmergencyDelete(t.Context(), cfg)
	if err != nil || deleted != 0 {
		t.Fatalf("inside retention floor: deleted %d, want 0, error %v", deleted, err)
	}
}

func TestEmergencyDeleteRechecksSpaceBetweenSegments(t *testing.T) {
	unavailable := errors.New("volume unavailable")
	for _, tc := range []struct {
		name       string
		afterFirst uint64
		err        error
		want       int
	}{
		{"at target", 1500, nil, 1},
		{"above target", 1600, nil, 1},
		{"below target", 1499, nil, 2},
		{"measurement failed", 0, unavailable, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, _ := newTestRecorder(t)
			rec.segments.Disk().SetThreshold(1000, nil)
			cfg := config.UrgentCleanupConfig{Enabled: true, MinRetention: time.Hour, BatchSize: 2}
			oldest := seedEmergencySegment(t, rec, "oldest", 4*time.Hour)
			next := seedEmergencySegment(t, rec, "next", 3*time.Hour)
			last := seedEmergencySegment(t, rec, "last", 2*time.Hour)
			freeSpace := func() (uint64, error) {
				if _, err := os.Stat(oldest); errors.Is(err, os.ErrNotExist) {
					return tc.afterFirst, tc.err
				} else if err != nil {
					t.Fatal(err)
				}
				return 0, nil
			}

			rec.segmentOpMu.Lock()
			deleted, err := rec.emergencyDeleteLocked(t.Context(), cfg, freeSpace)
			rec.segmentOpMu.Unlock()
			if deleted != tc.want || !errors.Is(err, tc.err) {
				t.Fatalf("deleted %d, error %v, want %d and %v", deleted, err, tc.want, tc.err)
			}
			for i, path := range []string{oldest, next, last} {
				_, err := os.Stat(path)
				if i < tc.want && !errors.Is(err, os.ErrNotExist) || i >= tc.want && err != nil {
					t.Errorf("unexpected file state for %s: %v", path, err)
				}
			}
		})
	}
}
