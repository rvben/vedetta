package recording

import (
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/snapshot"
	"github.com/rvben/vedetta/internal/storage"
)

func eventVolumeFixture(t *testing.T) (*Recorder, camera.Event, func()) {
	t.Helper()
	db := openTestStorageDB(t)
	tmp := t.TempDir()
	cfg := newTestRecConfig(tmp)
	cfg.EventRetain = 1
	cfg.PostCapture = 10 * time.Second
	dir := filepath.Join(cfg.Path, "snapshots")
	fallback := filepath.Join(tmp, "fallback")
	start := func() *Recorder {
		return New(cfg, config.EventConfig{RetainDays: 90}, nil, db, nil, dir, fallback, snapshot.NewSaver(dir, fallback, 85))
	}
	start()
	ts := time.Now().UTC().Add(-48 * time.Hour)
	ev := camera.Event{ID: "event", CameraName: "front", Timestamp: ts, EndTime: ts.Add(time.Second),
		ClipPath: filepath.Join(cfg.Path, "front", "clips", ts.Format("2006-01-02"), "event.mp4"), ClipAvailable: true,
		SnapshotPath: filepath.Join(dir, "front", "event.jpg"), SnapshotAvailable: true}
	for _, path := range []string{ev.ClipPath, ev.SnapshotPath} {
		writeEventMedia(t, path, "original", ts)
	}
	if err := db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(cfg.Path, cfg.Path+".offline"); err != nil {
		t.Fatal(err)
	}
	r := start()
	return r, ev, func() {
		if err := os.Rename(cfg.Path, cfg.Path+".empty"); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(cfg.Path+".offline", cfg.Path); err != nil {
			t.Fatal(err)
		}
	}
}

func writeEventMedia(t *testing.T, path, contents string, ts time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, ts, ts); err != nil {
		t.Fatal(err)
	}
}

func assertEventMediaPreserved(t *testing.T, r *Recorder, ev camera.Event) {
	t.Helper()
	got, err := r.db.GetEventByID(ev.ID)
	if err != nil || got == nil {
		t.Fatalf("missing event: %v", err)
	}
	if got.ClipPath != ev.ClipPath || got.SnapshotPath != ev.SnapshotPath || !got.ClipAvailable || !got.SnapshotAvailable {
		t.Errorf("clip %q available %v, snapshot %q available %v", got.ClipPath, got.ClipAvailable, got.SnapshotPath, got.SnapshotAvailable)
	}
}

func TestEventDeleteWaitsForRecordingDrive(t *testing.T) {
	for _, target := range []DeleteTarget{DeleteClips, DeleteAll} {
		t.Run(string(target), func(t *testing.T) {
			r, ev, restore := eventVolumeFixture(t)
			req := DeleteRequest{Target: target, Camera: ev.CameraName, OlderThanDays: 1}
			if res, err := r.DeleteStorage(req); !errors.Is(err, errVolumeUnavailable) {
				t.Errorf("offline deletion: %+v, %v", res, err)
			}
			restore()
			assertEventMediaPreserved(t, r, ev)
			res, err := r.DeleteStorage(req)
			if err != nil || res.Clips != 1 || res.Snapshots != 1 || res.Bytes != 16 {
				t.Fatalf("after remount: %+v, %v", res, err)
			}
		})
	}
}

func TestEventRetentionRequiresOriginalRecordingDrive(t *testing.T) {
	for _, replacement := range []bool{false, true} {
		t.Run(fmt.Sprint("replacement=", replacement), func(t *testing.T) {
			r, ev, restore := eventVolumeFixture(t)
			if replacement {
				for _, path := range []string{ev.ClipPath, ev.SnapshotPath} {
					writeEventMedia(t, path, "other", ev.Timestamp)
				}
			}
			local := filepath.Join(r.snapshotFallbackPath, "front", "old.jpg")
			writeEventMedia(t, local, "local", ev.Timestamp)
			r.runCleanup()
			assertEventMediaPreserved(t, r, ev)
			if replacement {
				for _, path := range []string{ev.ClipPath, ev.SnapshotPath} {
					if data, err := os.ReadFile(path); err != nil || string(data) != "other" {
						t.Errorf("changed replacement file: %q, %v", data, err)
					}
				}
			}
			if _, err := os.Stat(local); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("local fallback did not expire: %v", err)
			}
			restore()
			r.runCleanup()
			got, err := r.db.GetEventByID(ev.ID)
			if err != nil || got == nil || got.ClipAvailable || got.SnapshotAvailable {
				t.Fatalf("expiry after remount: %+v, %v", got, err)
			}
			for _, path := range []string{ev.ClipPath, ev.SnapshotPath} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("did not expire", path, err)
				}
			}
		})
	}
}

func TestEventRecompressionWaitsForDrive(t *testing.T) {
	for _, action := range []string{"backfill", "recompress"} {
		t.Run(action, func(t *testing.T) {
			r, ev, restore := eventVolumeFixture(t)
			worker := r.recompressor
			switch action {
			case "backfill":
				worker.backfillClipSizes()
			case "recompress":
				if worker.processTarget(&recompressTarget{kind: kindClip, eventID: ev.ID, path: ev.ClipPath, camera: ev.CameraName}) {
					t.Error("advanced past offline clip")
				}
			}
			restore()
			assertEventMediaPreserved(t, r, ev)
			worker.backfillClipSizes()
			clips, err := r.db.GetClipsForRecompression(ev.CameraName, time.Now())
			if err != nil || len(clips) != 1 || clips[0].ClipSizeBytes != 8 {
				t.Fatalf("after remount: %+v, %v", clips, err)
			}
		})
	}
}

func TestEventClipCannotPublishFromReplacementDrive(t *testing.T) {
	r, ev, restore := eventVolumeFixture(t)
	path := filepath.Join(r.config.Path, "front", "segments", "source.mp4")
	for _, p := range []string{path, filepath.Join(r.config.Path+".offline", "front", "segments", "source.mp4")} {
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		writeProbeableSegment(t, p)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	mustSaveSegmentRecord(t, r.db, ev.CameraName, path, ev.Timestamp, info.Size())
	if _, err := r.SaveClip(t.Context(), ev); !errors.Is(err, errVolumeUnavailable) {
		t.Errorf("offline extraction: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(ev.ClipPath)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("created clip directory on replacement: %v", err)
	}
	restore()
	assertEventMediaPreserved(t, r, ev)
	if stats, err := r.SaveClip(t.Context(), ev); err != nil || stats.OutputBytes == 0 {
		t.Fatalf("after remount: %+v, %v", stats, err)
	}
}

func TestEventSnapshotUsesReserveDuringDriveLoss(t *testing.T) {
	r, ev, restore := eventVolumeFixture(t)
	ev.ID = "new"
	ev.SnapshotPath, ev.ClipPath = "", ""
	ev.SnapshotAvailable, ev.ClipAvailable = false, false
	if err := r.db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	primary := filepath.Join(r.snapshotPath, ev.CameraName, "new.jpg")
	expected := filepath.Join(r.snapshotFallbackPath, ev.CameraName, "new.jpg")
	got, err := r.SaveEventSnapshot(ev, img, primary)
	if err != nil || got != expected {
		t.Errorf("offline snapshot: %q, %v", got, err)
	}
	if _, err := os.Stat(primary); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("wrote to replacement: %v", err)
	}
	restore()
	r.runCleanup()
	event, err := r.db.GetEventByID(ev.ID)
	if err != nil || event == nil || !event.SnapshotAvailable || event.SnapshotPath != expected {
		t.Errorf("after remount: %+v, %v", event, err)
	}
	got, err = r.SaveEventSnapshot(ev, img, primary)
	if err != nil || got != primary {
		t.Fatalf("primary after remount: %q, %v", got, err)
	}
}

func TestCropOnlyUpgradeWaitsForOriginalDrive(t *testing.T) {
	for _, kind := range []string{"face", "object", "reference"} {
		t.Run(kind, func(t *testing.T) {
			db := openTestStorageDB(t)
			cfg := newTestRecConfig(t.TempDir())
			dir := filepath.Join(cfg.Path, "snapshots")
			path := filepath.Join(dir, "objects", "object_1_100.jpg")
			var err error
			switch kind {
			case "face":
				path = filepath.Join(dir, "faces", "face_100.jpg")
				_, err = db.SaveFace(storage.Face{Camera: "front", Timestamp: time.Now(), Embedding: []byte{1}, CropPath: path})
			case "object":
				_, err = db.SaveKnownObject(storage.KnownObject{Name: "car", Label: "car", CropPath: path})
			case "reference":
				id, saveErr := db.SaveKnownObject(storage.KnownObject{Name: "car", Label: "car"})
				if saveErr != nil {
					t.Fatal(saveErr)
				}
				_, err = db.SaveObjectReference(storage.ObjectReference{ObjectID: id, Embedding: []byte{1}, CropPath: path})
			}
			if err != nil {
				t.Fatal(err)
			}
			img := image.NewRGBA(image.Rect(0, 0, 112, 112))
			r := New(cfg, config.EventConfig{}, nil, db, nil, dir, "", nil)
			if got := r.SaveFaceCrop(img); got != "" {
				t.Errorf("paired empty mount and wrote %q", got)
			}
			if err := os.Rename(cfg.Path, cfg.Path+".empty"); err != nil {
				t.Fatal(err)
			}
			if err := snapshot.SaveSnapshot(img, path, 90); err != nil {
				t.Fatal(err)
			}
			if got := r.SaveFaceCrop(img); got == "" {
				t.Error("did not resume after mounting the indexed crop")
			}
		})
	}
}

func TestCropCannotOverrideMissingEventDuringUpgrade(t *testing.T) {
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(t.TempDir())
	dir := filepath.Join(cfg.Path, "snapshots")
	path := filepath.Join(dir, "objects", "object_1_100.jpg")
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	if err := snapshot.SaveSnapshot(img, path, 90); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveKnownObject(storage.KnownObject{Name: "car", Label: "car", CropPath: path}); err != nil {
		t.Fatal(err)
	}
	event := camera.Event{ID: "event", CameraName: "front", Timestamp: time.Now(), SnapshotPath: filepath.Join(dir, "missing.jpg"), SnapshotAvailable: true}
	if err := db.SaveEvent(event); err != nil {
		t.Fatal(err)
	}
	r := New(cfg, config.EventConfig{}, nil, db, nil, dir, "", nil)
	if err := r.RemoveCrop(path); !errors.Is(err, errVolumeUnavailable) {
		t.Errorf("crop authorized deletion without the indexed snapshot: %v", err)
	}
	if err := snapshot.SaveSnapshot(img, event.SnapshotPath, 90); err != nil {
		t.Fatal(err)
	}
	if err := r.RemoveCrop(path); err != nil {
		t.Fatal(err)
	}
}

func TestEventOnlyUpgradeWaitsForOriginalDrive(t *testing.T) {
	for _, available := range []bool{false, true} {
		t.Run(fmt.Sprint("available=", available), func(t *testing.T) {
			db := openTestStorageDB(t)
			cfg := newTestRecConfig(t.TempDir())
			path := filepath.Join(cfg.Path, "event.mp4")
			ev := camera.Event{ID: "event", CameraName: "cam", Timestamp: time.Now(), ClipPath: path, ClipAvailable: available}
			if err := db.SaveEvent(ev); err != nil {
				t.Fatal(err)
			}
			r := New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
			r.runCleanup()
			got, err := db.GetEventByID(ev.ID)
			if err != nil || got == nil || got.ClipAvailable != available {
				t.Errorf("lost event before drive mounted: %+v, %v", got, err)
			}
			if err := os.Rename(cfg.Path, cfg.Path+".empty"); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(cfg.Path, 0755); err != nil {
				t.Fatal(err)
			}
			writeProbeableSegment(t, path)
			file, err := r.OpenEventMedia(path)
			if err != nil {
				t.Fatal(err)
			}
			file.Close()
			r.runCleanup()
			got, err = db.GetEventByID(ev.ID)
			if err != nil || got == nil || !got.ClipAvailable {
				t.Fatal("clip did not recover", err)
			}
		})
	}
}

func TestEventCleanupSkipsUnreadableDirectory(t *testing.T) {
	r, _ := newTestRecorder(t)
	r.config.EventRetain = 1
	blocked := filepath.Join(r.config.Path, "a-blocked")
	if err := os.Mkdir(blocked, 0000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(blocked, 0755)
	if _, err := os.ReadDir(blocked); !errors.Is(err, os.ErrPermission) {
		t.Skip("requires unprivileged user")
	}
	path := filepath.Join(r.config.Path, "z-camera", "clips", "2025-01-01", "expired.mp4")
	writeEventMedia(t, path, "old", time.Now().Add(-48*time.Hour))
	r.runCleanup()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired clip remains: %v", err)
	}
}

func TestEventRestartPreservesReplacementExports(t *testing.T) {
	r, db := newTestRecorder(t)
	dir := r.config.Path
	if err := os.Rename(dir, dir+".saved"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".exports", "other.mp4")
	writeEventMedia(t, path, "other", time.Now())
	New(r.config, r.eventConfig, nil, db, nil, "", "", nil)
	if data, err := os.ReadFile(path); err != nil || string(data) != "other" {
		t.Fatal("replacement export changed", err)
	}
}

func TestEventDriveLostDuringTranscode(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint("failure=", fail), func(t *testing.T) {
			r, db := newTestRecorder(t)
			path := seedClip(t, db, r.config.Path, "id", "cam", 48*time.Hour, 8)
			ts := time.Unix(1600000000, 0)
			r.recompressor.transcodeFn = func(string, int, int) (media.TranscodeResult, error) {
				if err := os.Rename(r.config.Path, r.config.Path+".saved"); err != nil {
					t.Fatal(err)
				}
				writeEventMedia(t, path, "other", ts)
				if fail {
					return media.TranscodeResult{}, errors.New("drive disconnected")
				}
				return media.TranscodeResult{NewSize: 4}, nil
			}
			if r.recompressor.processTarget(&recompressTarget{kind: kindClip, eventID: "id", path: path, camera: "cam"}) {
				t.Error("continued after losing drive")
			}
			info, err := os.Stat(path)
			if err != nil || !info.ModTime().Equal(ts) {
				t.Error("replacement clip modified", err)
			}
			clips, err := db.GetClipsForRecompression("cam", time.Now())
			if err != nil || len(clips) != 1 || clips[0].RecompressFailures != 0 {
				t.Errorf("changed offline clip state: %+v %v", clips, err)
			}
		})
	}
}

func TestEventBackfillSkipsUnreadableClip(t *testing.T) {
	r, db := newTestRecorder(t)
	dir := r.config.Path
	for _, id := range []string{"a", "b"} {
		path := filepath.Join(dir, id+".mp4")
		writeEventMedia(t, path, "clip", time.Now())
		if err := db.SaveEvent(camera.Event{ID: id, CameraName: "cam", Timestamp: time.Now().Add(-time.Hour), EndTime: time.Now().Add(-time.Minute), ClipPath: path, ClipAvailable: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../unreadable", filepath.Join(dir, "broken")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "broken"), filepath.Join(dir, "a.mp4")); err != nil {
		t.Fatal(err)
	}
	if r.recompressor.backfillClipSizes() {
		t.Error("did not schedule retry")
	}
	clips, err := db.GetClipRecompressionCandidatesBySize("cam", time.Now(), 2)
	if err != nil || len(clips) != 2 || clips[0].ClipSizeBytes != 4 {
		t.Fatalf("readable clip not sized: %+v %v", clips, err)
	}
}

func TestEventSnapshotCleanupAboveDrive(t *testing.T) {
	r, ev, _ := eventVolumeFixture(t)
	r.snapshotPath = filepath.Dir(r.config.Path)
	writeEventMedia(t, ev.SnapshotPath, "other", ev.Timestamp)
	r.runCleanup()
	if data, err := os.ReadFile(ev.SnapshotPath); err != nil || string(data) != "other" {
		t.Fatal("deleted replacement snapshot", err)
	}
}

func TestEventOnlyUpgradeStaysPendingAfterExpiry(t *testing.T) {
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(t.TempDir())
	ev := camera.Event{ID: "old", CameraName: "front", Timestamp: time.Now().Add(-48 * time.Hour), SnapshotPath: filepath.Join(cfg.Path, "event.jpg"), SnapshotAvailable: true}
	if err := db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}
	r := New(cfg, config.EventConfig{RetainDays: 1}, nil, db, nil, "", "", nil)
	r.runCleanup()
	if got, err := db.GetEventByID(ev.ID); err != nil || got != nil {
		t.Fatal("metadata should expire", err)
	}
	r = New(cfg, r.eventConfig, nil, db, nil, "", "", nil)
	if root, err := r.segments.openVolume(); err == nil {
		root.Close()
		t.Fatal("paired wrong drive after expiry")
	}
}
