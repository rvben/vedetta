package recording

import (
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/snapshot"
)

func TestRecognitionCropsRequireOnlyTheirOwnDrive(t *testing.T) {
	db := openTestStorageDB(t)
	root := t.TempDir()
	cfg := config.RecordingConfig{Path: root}
	img := image.NewRGBA(image.Rect(0, 0, 112, 112))
	nested := filepath.Join(root, "snapshots")
	external := t.TempDir()
	rec := New(cfg, config.EventConfig{}, nil, db, nil, nested, "", nil)
	separate := New(cfg, config.EventConfig{}, nil, db, nil, external, "", nil)
	check := func(r *Recorder, dir string, online bool) {
		t.Helper()
		for folder, path := range map[string]string{
			"faces":   r.SaveFaceCrop(img),
			"objects": r.SaveObjectCrop(img, [4]int{0, 0, 112, 112}, 7),
		} {
			if !online {
				if path != "" {
					t.Errorf("published unavailable crop %q", path)
				}
				continue
			}
			if filepath.Dir(path) != filepath.Join(dir, folder) {
				t.Fatalf("unexpected %s crop path %q", folder, path)
			}
			f, err := r.OpenEventMedia(path)
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := jpeg.DecodeConfig(f)
			f.Close()
			if err != nil || cfg.Width != 112 || cfg.Height != 112 {
				t.Fatalf("invalid %s crop: %+v, %v", folder, cfg, err)
			}
			if err := r.RemoveCrop(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	check(rec, nested, true)
	if err := os.Rename(root, root+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	check(rec, nested, false)
	check(separate, external, true)
	if _, err := os.Stat(nested); !os.IsNotExist(err) {
		t.Errorf("created snapshots on replacement: %v", err)
	}
	if err := os.Rename(root, root+".other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root+".saved", root); err != nil {
		t.Fatal(err)
	}
	check(rec, nested, true)
}

func TestSaveEventSnapshot_WritesAndUpdatesRow(t *testing.T) {
	tmp := t.TempDir()
	_, db := newTestRecorder(t)

	saver := snapshot.NewSaver(
		filepath.Join(tmp, "snaps"),
		filepath.Join(tmp, "fallback"),
		85,
	)

	ev := camera.Event{
		ID:         "evt-1",
		CameraName: "cam-a",
		Label:      "person",
		Score:      0.9,
		Timestamp:  time.Now(),
	}
	if err := db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}

	r := &Recorder{db: db, snapshotSaver: saver}
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	primary := filepath.Join(tmp, "snaps", "cam-a", "evt-1.jpg")

	resolved, err := r.SaveEventSnapshot(ev, img, primary)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != primary {
		t.Errorf("resolved=%q, want %q", resolved, primary)
	}
	if _, err := os.Stat(resolved); err != nil {
		t.Fatalf("expected file at %q: %v", resolved, err)
	}

	got, err := db.GetEventByID("evt-1")
	if err != nil || got == nil {
		t.Fatal("event not found after save")
	}
	if got.SnapshotPath != primary {
		t.Errorf("snapshot_path = %q, want %q", got.SnapshotPath, primary)
	}
	if !got.SnapshotAvailable {
		t.Errorf("SnapshotAvailable not set true")
	}
}

func TestSaveEventSnapshot_NilSaver_ReturnsError(t *testing.T) {
	_, db := newTestRecorder(t)
	r := &Recorder{db: db, snapshotSaver: nil}
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))

	_, err := r.SaveEventSnapshot(camera.Event{ID: "x"}, img, "/tmp/x.jpg")
	if err == nil {
		t.Error("expected error when snapshotSaver is nil, got nil")
	}
}
