package recording

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/storage"
)

// Keep the same number of cameras and chart dates while increasing the
// number of older segments. A page refresh should allocate per camera and
// chart date, independent of how many files are in the archive.
func TestStorageBreakdownSegmentAllocations(t *testing.T) {
	r, db := newTestRecorder(t)
	r.RegisterCamera("porch", "")
	start := time.Date(2020, time.March, 1, 0, 0, 0, 0, time.UTC)
	measure := func(count int) float64 {
		t.Helper()
		var out *StorageBreakdown
		var err error
		allocs := testing.AllocsPerRun(3, func() {
			r.storageCache.Store(&storageCache{})
			out, err = r.StorageBreakdown()
			if err != nil {
				t.Fatal(err)
			}
		})
		if len(out.Cameras) != 1 || out.Recording.SegmentBytes != int64(count)*1024 {
			t.Fatalf("expected %d segments of 1 KiB, got %+v", count, out.Recording)
		}
		oldest := out.Cameras[0].OldestSegment
		if oldest == nil || !oldest.Equal(start) {
			t.Fatalf("oldest segment = %v, want %v", oldest, start)
		}
		return allocs
	}
	mustSaveSegmentRecord(t, db, "porch", "first.mp4", start, 1024)
	small := measure(1)
	for i := 1; i < 512; i++ {
		mustSaveSegmentRecord(t, db, "porch", fmt.Sprintf("%d.mp4", i), start.Add(time.Duration(i)*time.Minute), 1024)
	}
	large := measure(512)
	t.Logf("allocations per refresh: one segment %.0f, 512 segments %.0f", small, large)
	if large > small+128 {
		t.Fatalf("storage allocations grew with segment count: %.0f to %.0f", small, large)
	}
}

func TestStorageBreakdownActiveAndArchivedSegments(t *testing.T) {
	r, db := newTestRecorder(t)
	r.RegisterCamera("porch", "")
	r.RegisterCamera("empty", "")
	now := time.Now().UTC()
	oldest := now.AddDate(0, 0, -40)
	path := writeDummySegment(t, r.config.Path, "porch", now, 500)
	r.RegisterFakeOpenConsumer("porch", path)
	mustSaveSegmentRecord(t, db, "porch", path, now, 0)
	mustSaveSegmentRecord(t, db, "porch", "archive.mp4", oldest, 600)
	mustSaveSegmentRecord(t, db, "other", "other.mp4", oldest.Add(-time.Hour), 800)
	out, err := r.StorageBreakdown()
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Cameras) != 2 || out.Cameras[0].OldestSegment != nil || out.Recording.SegmentBytes != 1100 {
		t.Fatalf("unexpected camera totals: %+v", out)
	}
	cam := out.Cameras[1]
	if cam.OldestSegment == nil || !cam.OldestSegment.Equal(oldest) || cam.SegmentBytes != 1100 || cam.Last7dBytes != 0 {
		t.Fatalf("unexpected porch usage: %+v", cam)
	}
}

func TestStorageBreakdownInvalidSegmentSizes(t *testing.T) {
	for _, tc := range []struct {
		name string
		size any
	}{
		{"missing", nil},
		{"overflow", int64(math.MaxInt64)},
		{"negative", -1},
		{"non-integer", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, db := newTestRecorder(t)
			r.RegisterCamera("porch", "")
			now := time.Now().UTC()
			mustSaveSegmentRecord(t, db, "porch", "today.mp4", now, 2)
			mustSaveSegmentRecord(t, db, "porch", "old.mp4", now.AddDate(0, 0, -40), 1)
			if _, err := db.Raw().Exec("UPDATE segments SET size_bytes = ? WHERE path = 'old.mp4'", tc.size); err != nil {
				t.Fatal(err)
			}
			if out, err := r.StorageBreakdown(); err == nil {
				t.Fatalf("invalid size produced %d bytes", out.Recording.SegmentBytes)
			}
		})
	}
}

func TestStorageBreakdownCombinedOverflow(t *testing.T) {
	for _, source := range []string{"active", "camera", "clip"} {
		t.Run(source, func(t *testing.T) {
			r, db := newTestRecorder(t)
			r.RegisterCamera("porch", "")
			now := time.Now().UTC()
			mustSaveSegmentRecord(t, db, "porch", "old.mp4", now.AddDate(0, 0, -40), math.MaxInt64)
			switch source {
			case "active":
				r.RegisterFakeOpenConsumer("porch", writeDummySegment(t, r.config.Path, "porch", now, 1))
			case "camera":
				r.RegisterCamera("garage", "")
				mustSaveSegmentRecord(t, db, "garage", "garage.mp4", now, 1)
			case "clip":
				writeDummyClip(t, r.config.Path, "porch", "clip.mp4", 1)
			}
			if out, err := r.StorageBreakdown(); err == nil {
				t.Fatalf("overflow produced %d used bytes", out.Recording.UsedBytes)
			}
		})
	}
}

func BenchmarkStorageBreakdown(b *testing.B) {
	for _, days := range []int{1, 90} {
		b.Run(fmt.Sprintf("%dd", days), func(b *testing.B) {
			dir := b.TempDir()
			db, err := storage.New(filepath.Join(dir, "index.db"))
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = db.Close() })
			cfg := config.RecordingConfig{Path: filepath.Join(dir, "recordings"), SegmentLength: 10 * time.Minute, RetainDays: days}
			r := New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
			// Batch only the fixture inserts. Bind UTC time.Time values as SaveSegment does.
			tx, err := db.Raw().Begin()
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			insert, err := tx.Prepare("INSERT INTO segments (camera,path,start_time,end_time,size_bytes) VALUES (?,?,?,?,?)")
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = insert.Close() }()
			now := time.Now().UTC().Truncate(cfg.SegmentLength)
			count := days * 144
			cameras := []string{"front", "garage", "porch", "garden"}
			for _, cam := range cameras {
				r.RegisterCamera(cam, "")
				path := filepath.Join(cfg.Path, cam, "segments")
				if err := os.MkdirAll(path, 0755); err != nil {
					b.Fatal(err)
				}
				for i := count; i >= 0; i-- {
					start := now.Add(-time.Duration(i) * cfg.SegmentLength)
					file := filepath.Join(path, start.Format("2006-01-02T15-04-05")+".mp4")
					size := 64 << 20
					if i == 0 {
						size = 0
						if err := os.WriteFile(file, []byte("live"), 0600); err != nil {
							b.Fatal(err)
						}
						r.RegisterFakeOpenConsumer(cam, file)
					}
					if _, err := insert.Exec(cam, file, start, start.Add(cfg.SegmentLength), size); err != nil {
						b.Fatal(err)
					}
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			want := int64(len(cameras)) * (int64(count)*(64<<20) + 4)
			b.ReportAllocs()
			for b.Loop() {
				r.storageCache.Store(&storageCache{})
				out, err := r.StorageBreakdown()
				if err != nil {
					b.Fatal(err)
				}
				if out.Recording.SegmentBytes != want {
					b.Fatalf("segment bytes %d, want %d", out.Recording.SegmentBytes, want)
				}
			}
		})
	}
}
