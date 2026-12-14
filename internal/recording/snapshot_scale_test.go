package recording

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/snapshot"
	"github.com/rvben/vedetta/internal/storage"
)

// Start with an older index and no drive marker. The first startup has to
// establish that the missing directory belongs to a nonempty library.
func pendingSnapshotLibrary(t testing.TB, count int) (*Recorder, string) {
	t.Helper()
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "snapshots")
	db, err := storage.New(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Raw().Exec(`
		WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i < ?)
		INSERT INTO events (id, camera, label, score, timestamp, snapshot_path, snapshot_available)
		SELECT i, 'porch', 'person', 0.9, ?, ? || i || '.jpg', 1 FROM ids`,
		count, time.Now().UTC(), filepath.Join(dir, "porch")+"/")
	if err != nil {
		t.Fatal(err)
	}
	return New(newTestRecConfig(tmp), config.EventConfig{}, nil, db, nil, dir, "", nil), filepath.Join(dir, "porch", "1.jpg")
}

func checkPendingSnapshot(t testing.TB, r *Recorder, path string, available bool) {
	t.Helper()
	event := camera.Event{CameraName: "porch", SnapshotPath: path, SnapshotAvailable: true, ClipAvailable: true, ClipPath: filepath.Join(r.config.Path, "clip.mp4")}
	filter, online := r.EventMediaFilter()
	if filter != nil {
		filter(&event)
	}
	if !online || !event.ClipAvailable || event.SnapshotAvailable != available {
		t.Fatalf("recordings online %v, clip %v, snapshot %v (want %v)", online, event.ClipAvailable, event.SnapshotAvailable, available)
	}
}

func TestPendingSnapshotEventFilter(t *testing.T) {
	small, first := pendingSnapshotLibrary(t, 1)
	large, last := pendingSnapshotLibrary(t, 512)
	for _, state := range []string{"missing", "empty"} {
		if state == "empty" {
			for _, r := range []*Recorder{small, large} {
				if err := os.Mkdir(r.snapshotPath, 0755); err != nil {
					t.Fatal(err)
				}
			}
		}
		one := testing.AllocsPerRun(3, func() { checkPendingSnapshot(t, small, first, false) })
		many := testing.AllocsPerRun(3, func() { checkPendingSnapshot(t, large, last, false) })
		t.Logf("%s drive, one snapshot %.0f allocations, 512 snapshots %.0f", state, one, many)
		if many > one+128 {
			t.Errorf("%s drive checks grew with the library: %.0f to %.0f allocations", state, one, many)
		}
	}
	if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 20, 20)), last, 85); err != nil {
		t.Fatal(err)
	}
	checkPendingSnapshot(t, large, last, true)
}

func BenchmarkPendingSnapshotEventFilter(b *testing.B) {
	for _, count := range []int{1, 10000} {
		r, path := pendingSnapshotLibrary(b, count)
		for _, state := range []string{"missing", "empty"} {
			if state == "empty" {
				if err := os.Mkdir(r.snapshotPath, 0755); err != nil {
					b.Fatal(err)
				}
			}
			b.Run(fmt.Sprintf("%s/%d", state, count), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					checkPendingSnapshot(b, r, path, false)
				}
			})
		}
	}
}
