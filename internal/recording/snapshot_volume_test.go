package recording

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/snapshot"
)

func TestSeparateSnapshotDrive(t *testing.T) {
	tmp := t.TempDir()
	cfg := newTestRecConfig(tmp)
	db := openTestStorageDB(t)
	dir, reserve := filepath.Join(tmp, "external"), filepath.Join(tmp, "reserve")
	start := func() *Recorder {
		return New(cfg, config.EventConfig{}, nil, db, nil, dir, reserve, snapshot.NewSaver(dir, reserve, 85))
	}
	r := start()
	ev := camera.Event{ID: "first", CameraName: "porch", Timestamp: time.Now().UTC(), SnapshotPath: filepath.Join(dir, "porch", "first.jpg")}
	if err := db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 20, 20))
	if path, err := r.SaveEventSnapshot(ev, img, ev.SnapshotPath); err != nil || path != ev.SnapshotPath {
		t.Fatalf("initial save %q: %v", path, err)
	}
	info, err := os.Stat(ev.SnapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := r.StorageBreakdown(); err != nil || out.Snapshots.UsedBytes != info.Size() {
		t.Fatalf("initial usage %+v: %v", out, err)
	}
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if out, err := r.StorageBreakdown(); err == nil {
		t.Errorf("cached usage on replacement: %d", out.Snapshots.UsedBytes)
	}
	restarted := start()
	if out, err := restarted.StorageBreakdown(); err == nil {
		t.Errorf("usage on replacement after restart: %d", out.Snapshots.UsedBytes)
	}
	if err := os.Rename(dir, dir+".empty"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+".offline", dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(ev.SnapshotPath); err != nil {
		t.Fatal(err)
	}
	for _, rec := range []*Recorder{r, restarted} {
		if out, err := rec.StorageBreakdown(); err != nil || out.Snapshots.UsedBytes != 0 {
			t.Errorf("expired snapshot after recovery: %+v, %v", out, err)
		}
	}
}

func TestSeparateSnapshotOperations(t *testing.T) {
	tmp := t.TempDir()
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(tmp)
	cfg.EventRetain = 1
	dir, reserve := filepath.Join(tmp, "primary"), filepath.Join(tmp, "reserve")
	r := New(cfg, config.EventConfig{}, nil, db, nil, dir, reserve, snapshot.NewSaver(dir, reserve, 85))
	img := image.NewRGBA(image.Rect(0, 0, 20, 20))
	now := time.Now().UTC()
	save := func(id string) string {
		t.Helper()
		path := filepath.Join(dir, "porch", id+".jpg")
		ev := camera.Event{ID: id, CameraName: "porch", Timestamp: now, SnapshotPath: path}
		if err := db.SaveEvent(ev); err != nil {
			t.Fatal(err)
		}
		actual, err := r.SaveEventSnapshot(ev, img, path)
		if err != nil {
			t.Fatal(err)
		}
		return actual
	}
	original := save("first")
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-48 * time.Hour)
	writeEventMedia(t, original, "replacement", old)
	if f, err := r.OpenEventMedia(original); err == nil {
		f.Close()
		t.Error("opened replacement image")
	}
	if path := r.SaveFaceCrop(img); path != "" {
		t.Error("created crop on replacement")
	}
	if err := r.RemoveCrop(original); err == nil {
		t.Error("removed replacement image")
	}
	fallback := save("second")
	if fallback != filepath.Join(reserve, "porch", "second.jpg") {
		t.Errorf("offline save %s", fallback)
	}
	if f, err := r.OpenEventMedia(fallback); err != nil {
		t.Error(err)
	} else {
		f.Close()
	}
	r.runCleanup()
	if data, err := os.ReadFile(original); err != nil || string(data) != "replacement" {
		t.Errorf("changed replacement: %q, %v", data, err)
	}
	first, err := db.GetEventByID("first")
	if err != nil || first == nil || !first.SnapshotAvailable {
		t.Fatalf("lost original availability: %+v %v", first, err)
	}
	if err := os.Rename(dir, dir+".other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+".offline", dir); err != nil {
		t.Fatal(err)
	}
	if f, err := r.OpenEventMedia(original); err != nil {
		t.Error(err)
	} else {
		f.Close()
	}
	if path := save("third"); path != filepath.Join(dir, "porch", "third.jpg") {
		t.Errorf("save after recovery: %s", path)
	}
}

func TestSeparateSnapshotDelete(t *testing.T) {
	tmp := t.TempDir()
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(tmp)
	dir := filepath.Join(tmp, "primary")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	r := New(cfg, config.EventConfig{}, nil, db, nil, dir, "", nil)
	when := time.Now().UTC().Add(-48 * time.Hour)
	ev := camera.Event{ID: "delete", CameraName: "front", Timestamp: when, EndTime: when.Add(time.Minute),
		SnapshotPath: filepath.Join(dir, "first.jpg"), SnapshotAvailable: true,
		ClipPath: filepath.Join(cfg.Path, "first.mp4"), ClipAvailable: true}
	writeEventMedia(t, ev.SnapshotPath, "image", when)
	writeEventMedia(t, ev.ClipPath, "clip", when)
	if err := db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}
	seg := writeDummySegment(t, cfg.Path, "front", when, 100)
	mustSaveSegmentRecord(t, db, "front", seg, when, 100)
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	req := DeleteRequest{Target: DeleteAll, Camera: "front", OlderThanDays: 1}
	for _, dry := range []bool{true, false} {
		req.DryRun = dry
		if res, err := r.DeleteStorage(req); err == nil {
			t.Errorf("offline dry=%v: %+v", dry, res)
		}
	}
	assertEventMediaPreserved(t, r, ev)
	for _, p := range []string{seg, ev.ClipPath} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("partial delete: %v", err)
		}
	}
	if err := os.Rename(dir, dir+".empty"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+".offline", dir); err != nil {
		t.Fatal(err)
	}
	res, err := r.DeleteStorage(req)
	if err != nil || res.Segments != 1 || res.Clips != 1 || res.Snapshots != 1 || res.Bytes != 109 {
		t.Fatalf("after recovery: %+v %v", res, err)
	}
}

func TestSeparateSnapshotFirstUseRecovery(t *testing.T) {
	tmp := t.TempDir()
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(tmp)
	dir := filepath.Join(tmp, "primary")
	if err := os.WriteFile(dir, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	start := func() *Recorder { return New(cfg, config.EventConfig{}, nil, db, nil, dir, "", nil) }
	r := start()
	if out, err := r.StorageBreakdown(); err == nil {
		t.Fatalf("invalid primary accepted: %+v", out)
	}
	if err := os.Rename(dir, dir+".blocked"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if out, err := r.StorageBreakdown(); err != nil || out.Snapshots.DiskAvailable == nil {
		t.Errorf("first use did not recover: %v", err)
	}
	if _, err := start().StorageBreakdown(); err != nil {
		t.Errorf("restart failed: %v", err)
	}
}

func TestSeparateSnapshotUpgrade(t *testing.T) {
	tmp := t.TempDir()
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(tmp)
	dir, reserve := filepath.Join(tmp, "primary"), filepath.Join(tmp, "reserve")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	primary := filepath.Join(dir, "porch", "event.jpg")
	local := filepath.Join(reserve, "porch", "reserve.jpg")
	img := image.NewRGBA(image.Rect(0, 0, 20, 20))
	if err := snapshot.SaveSnapshot(img, local, 85); err != nil {
		t.Fatal(err)
	}
	mustInsertEvent(t, db, "porch", now, now, "", primary)
	mustInsertEvent(t, db, "front", now, now, "", local)
	start := func() *Recorder {
		return New(cfg, config.EventConfig{}, nil, db, nil, dir, reserve, snapshot.NewSaver(dir, reserve, 85))
	}
	r := start()
	if _, err := r.StorageBreakdown(); err == nil {
		t.Fatal("reserve image authorized unrelated primary")
	}
	if f, err := r.OpenEventMedia(local); err != nil {
		t.Error(err)
	} else {
		f.Close()
	}
	writeEventMedia(t, primary, "invalid", now)
	if _, err := start().StorageBreakdown(); err == nil {
		t.Fatal("invalid JPEG authorized primary")
	}
	if err := snapshot.SaveSnapshot(img, primary, 85); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(local)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := r.StorageBreakdown(); err != nil || out.Snapshots.UsedBytes != 2*info.Size() {
		t.Fatalf("failed to pair legacy primary: %+v, %v", out, err)
	}
	if err := os.Remove(primary); err != nil {
		t.Fatal(err)
	}
	if out, err := start().StorageBreakdown(); err != nil || out.Snapshots.UsedBytes != info.Size() {
		t.Fatalf("expired primary should leave reserve usage: %+v, %v", out, err)
	}
}

func TestSeparateSnapshotInterruptedFirstSave(t *testing.T) {
	tmp := t.TempDir()
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(tmp)
	dir := filepath.Join(tmp, "primary")
	start := func() *Recorder {
		return New(cfg, config.EventConfig{}, nil, db, nil, dir, "", snapshot.NewSaver(dir, "", 85))
	}
	start()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("created snapshot tree before first use", err)
	}
	ev := camera.Event{ID: "first", CameraName: "front", Timestamp: time.Now(), SnapshotPath: filepath.Join(dir, "front", "first.jpg")}
	if err := db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}
	// The process stops before the asynchronous image write.
	r := start()
	if _, err := r.SaveEventSnapshot(ev, image.NewRGBA(image.Rect(0, 0, 20, 20)), ev.SnapshotPath); err != nil {
		t.Fatal(err)
	}
}

func TestSeparateSnapshotOverlappingReserve(t *testing.T) {
	tmp := t.TempDir()
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(tmp)
	reserve := filepath.Join(tmp, "reserve")
	dir := filepath.Join(reserve, "porch")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	r := New(cfg, config.EventConfig{}, nil, db, nil, dir, reserve, snapshot.NewSaver(dir, reserve, 85))
	if err := os.Rename(dir, dir+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	ev := camera.Event{ID: "first", CameraName: "porch", Timestamp: time.Now(), SnapshotPath: filepath.Join(dir, "porch", "first.jpg")}
	if err := db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}
	if path, err := r.SaveEventSnapshot(ev, image.NewRGBA(image.Rect(0, 0, 20, 20)), ev.SnapshotPath); err == nil {
		t.Errorf("reserve wrote into replacement at %s", path)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
		t.Errorf("changed replacement directory: %v %v", entries, err)
	}
}

func TestSeparateSnapshotChangedDirectory(t *testing.T) {
	tmp := t.TempDir()
	cfg := newTestRecConfig(tmp)
	db := openTestStorageDB(t)
	start := func(dir string) *Recorder {
		return New(cfg, config.EventConfig{}, nil, db, nil, dir, filepath.Join(tmp, "reserve"), nil)
	}
	first := filepath.Join(tmp, "first")
	path := filepath.Join(first, "porch", "event.jpg")
	now := time.Now().UTC()
	writeEventMedia(t, path, "original", now)
	start(first)
	mustInsertEvent(t, db, "porch", now, now, "", path)
	if err := os.Rename(first, first+".mounted"); err != nil {
		t.Fatal(err)
	}
	writeEventMedia(t, path, "replacement", now)
	r := start(t.TempDir())
	if f, err := r.OpenEventMedia(path); err == nil {
		f.Close()
		t.Error("opened replacement at former snapshot path")
	}
	if _, err := r.DeleteStorage(DeleteRequest{Camera: "porch", Target: DeleteClips}); err == nil {
		t.Error("deleted unverified former snapshot")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "replacement" {
		t.Fatal("modified replacement", err)
	}
	if err := os.Rename(first, first+".other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(first+".mounted", first); err != nil {
		t.Fatal(err)
	}
	if f, err := r.OpenEventMedia(path); err != nil {
		t.Fatal(err)
	} else {
		f.Close()
	}
}

func TestSeparateSnapshotReserveAlias(t *testing.T) {
	for _, name := range []string{"root", "parent"} {
		t.Run(name, func(t *testing.T) {
			tmp := t.TempDir()
			cfg := newTestRecConfig(tmp)
			db := openTestStorageDB(t)
			dir, alias := filepath.Join(tmp, "primary"), filepath.Join(tmp, "alias")
			reserve := alias
			if name == "parent" {
				reserve = filepath.Join(alias, "reserve")
			}
			if err := os.Mkdir(dir, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(dir, alias); err != nil {
				t.Fatal(err)
			}
			r := New(cfg, config.EventConfig{}, nil, db, nil, dir, reserve, snapshot.NewSaver(dir, reserve, 85))
			if err := os.Rename(dir, dir+".saved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(dir, 0755); err != nil {
				t.Fatal(err)
			}
			ev := camera.Event{ID: "first", CameraName: "front", Timestamp: time.Now(), SnapshotPath: filepath.Join(dir, "front", "first.jpg")}
			if err := db.SaveEvent(ev); err != nil {
				t.Fatal(err)
			}
			if path, err := r.SaveEventSnapshot(ev, image.NewRGBA(image.Rect(0, 0, 20, 20)), ev.SnapshotPath); err == nil {
				t.Errorf("reserve wrote into replacement at %s", path)
			}
		})
	}
}

func TestSeparateSnapshotReserveCameraAlias(t *testing.T) {
	tmp := t.TempDir()
	cfg := newTestRecConfig(tmp)
	db := openTestStorageDB(t)
	dir, reserve := filepath.Join(tmp, "primary"), filepath.Join(tmp, "reserve")
	for _, p := range []string{dir, reserve} {
		if err := os.Mkdir(p, 0755); err != nil {
			t.Fatal(err)
		}
	}
	r := New(cfg, config.EventConfig{}, nil, db, nil, dir, reserve, snapshot.NewSaver(dir, reserve, 85))
	if err := os.Rename(dir, dir+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(reserve, "front")); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "first.jpg")
	writeEventMedia(t, other, "replacement", time.Now())
	ev := camera.Event{ID: "first", CameraName: "front", Timestamp: time.Now(), SnapshotPath: filepath.Join(reserve, "front", "first.jpg"), SnapshotAvailable: true}
	if err := db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}
	if f, err := r.OpenEventMedia(ev.SnapshotPath); err == nil {
		f.Close()
		t.Error("opened replacement through reserve")
	}
	if _, err := r.SaveEventSnapshot(ev, image.NewRGBA(image.Rect(0, 0, 20, 20)), filepath.Join(dir, "front", "first.jpg")); err == nil {
		t.Error("wrote through reserve")
	}
	if _, err := r.DeleteStorage(DeleteRequest{Camera: "front", Target: DeleteClips}); err == nil {
		t.Error("deleted through reserve")
	}
	if data, err := os.ReadFile(other); err != nil || string(data) != "replacement" {
		t.Error("changed unrelated JPEG", err)
	}
}

func TestSeparateSnapshotPendingMove(t *testing.T) {
	tmp := t.TempDir()
	cfg := newTestRecConfig(tmp)
	db := openTestStorageDB(t)
	old := filepath.Join(tmp, "old")
	path := filepath.Join(old, "front", "old.jpg")
	now := time.Now()
	mustInsertEvent(t, db, "front", now, now, "", path)
	first := New(cfg, config.EventConfig{}, nil, db, nil, old, "", nil)
	if _, err := first.StorageBreakdown(); err == nil {
		t.Fatal("missing legacy drive")
	}
	r := New(cfg, config.EventConfig{}, nil, db, nil, t.TempDir(), "", nil)
	if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 20, 20)), path, 85); err != nil {
		t.Fatal(err)
	}
	f, err := r.OpenEventMedia(path)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
}
