package recording

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
)

// A first start can fail to reach the directory, for example when it belongs
// to another user. Events saved in the meantime do not turn the empty
// directory into one that lost its recordings.
func TestFirstStartWithoutAccessPairsLater(t *testing.T) {
	for _, mode := range []os.FileMode{0o555, 0} {
		t.Run(mode.String(), func(t *testing.T) {
			db := openTestStorageDB(t)
			cfg := newTestRecConfig(t.TempDir())
			if err := os.Mkdir(cfg.Path, mode); err != nil {
				t.Fatal(err)
			}
			r := New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
			if root, err := r.segments.openVolume(); err == nil {
				root.Close()
				t.Fatal("paired a directory without write access, run this test unprivileged")
			}
			ev := camera.Event{ID: "first", CameraName: "front", Timestamp: time.Now(), SnapshotPath: filepath.Join(cfg.Path, "front", "first.jpg")}
			if err := db.SaveEvent(ev); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(cfg.Path, 0o755); err != nil {
				t.Fatal(err)
			}
			for name, r := range map[string]*Recorder{
				"same process": r,
				"restart":      New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil),
			} {
				root, err := r.segments.openVolume()
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				root.Close()
			}
		})
	}
}
