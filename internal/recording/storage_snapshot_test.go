package recording

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/snapshot"
	"github.com/rvben/vedetta/internal/storage"
)

func TestStorageCachedSnapshotDrive(t *testing.T) {
	for _, drive := range []string{"nested", "former", "reserve"} {
		t.Run(drive, func(t *testing.T) {
			tmp := t.TempDir()
			db := openTestStorageDB(t)
			cfg := newTestRecConfig(tmp)
			primary, reserve := filepath.Join(tmp, "primary"), filepath.Join(tmp, "reserve")
			dir := reserve
			switch drive {
			case "nested":
				primary = filepath.Join(cfg.Path, "snapshots")
				dir = primary
			case "former":
				dir = filepath.Join(tmp, "previous")
				if err := os.Mkdir(dir, 0755); err != nil {
					t.Fatal(err)
				}
				New(cfg, config.EventConfig{}, nil, db, nil, dir, reserve, nil)
			}
			r := New(cfg, config.EventConfig{}, nil, db, nil, primary, reserve, nil)
			now := time.Now().UTC()
			path := filepath.Join(dir, "porch", "event.jpg")
			writeEventMedia(t, path, "original", now)
			mustInsertEvent(t, db, "porch", now, now, "", path)
			check := func(want int64) {
				t.Helper()
				out, err := r.StorageBreakdown()
				if err != nil {
					t.Fatal(err)
				}
				if out.Snapshots.UsedBytes != want {
					t.Errorf("snapshot bytes = %d, want %d", out.Snapshots.UsedBytes, want)
				}
			}
			check(8)
			if err := os.Rename(dir, dir+".offline"); err != nil {
				t.Fatal(err)
			}
			if out, err := r.StorageBreakdown(); err == nil {
				t.Errorf("offline %s drive reported %d cached snapshot bytes", drive, out.Snapshots.UsedBytes)
			}
			if err := os.Rename(dir+".offline", dir); err != nil {
				t.Fatal(err)
			}
			writeEventMedia(t, path, "back", now)
			check(4)
			if err := os.Rename(dir, dir+".old"); err != nil {
				t.Fatal(err)
			}
			writeEventMedia(t, path, "changed", now)
			if drive == "former" {
				if out, err := r.StorageBreakdown(); err == nil {
					t.Errorf("unpaired former drive reported %d snapshot bytes", out.Snapshots.UsedBytes)
				}
			} else {
				check(7)
			}
		})
	}
}

func TestStorageSnapshotDisconnectDuringRead(t *testing.T) {
	for _, kind := range []string{"regular", "link"} {
		t.Run(kind, func(t *testing.T) {
			checkSnapshotDisconnect(t, kind)
		})
	}
}

func checkSnapshotDisconnect(t *testing.T, kind string) {
	cfg := newTestRecConfig(t.TempDir())
	db := openTestStorageDB(t)
	dir := filepath.Join(cfg.Path, "snapshots")
	r := New(cfg, config.EventConfig{}, nil, db, nil, dir, "", nil)
	path := filepath.Join(dir, "porch", "event.jpg")
	now := time.Now().UTC()
	if kind == "link" {
		writeEventMedia(t, filepath.Join(dir, "porch", "real.jpg"), "image", now)
		if err := os.Symlink("real.jpg", path); err != nil {
			t.Fatal(err)
		}
	} else {
		writeEventMedia(t, path, "image", now)
	}
	mustInsertEvent(t, db, "porch", now, now, "", path)

	// Pause the snapshot query after the nested directory's free space
	// was measured. No cameras are registered, so this is the only query.
	pool := db.Raw()
	pool.SetMaxOpenConns(1)
	conn, err := pool.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waited := pool.Stats().WaitCount
	done := make(chan *StorageBreakdown, 1)
	go func() {
		out, _ := r.StorageBreakdown()
		done <- out
	}()
	deadline := time.Now().Add(3 * time.Second)
	for pool.Stats().WaitCount == waited {
		if time.Now().After(deadline) {
			t.Fatal("snapshot read never reached the connection pool")
		}
		time.Sleep(time.Millisecond)
	}
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if out := <-done; out != nil && out.Snapshots.UsedBytes != 5 {
		t.Errorf("disconnect produced %d snapshot bytes", out.Snapshots.UsedBytes)
	}
	if err := os.Rename(dir+".offline", dir); err != nil {
		t.Fatal(err)
	}
	out, err := r.StorageBreakdown()
	if err != nil || out.Snapshots.UsedBytes != 5 {
		t.Fatalf("incorrect usage after reconnect: %+v, error %v", out, err)
	}
}

func TestStorageSnapshotReferences(t *testing.T) {
	r, db := newTestRecorder(t)
	dir := filepath.Join(r.config.Path, "snapshots", "porch")
	path := filepath.Join(dir, "current.jpg")
	now := time.Now().UTC()
	writeEventMedia(t, path, "image", now)
	mustInsertEvent(t, db, "porch", now, now, "", path)
	mustInsertEvent(t, db, "porch", now.Add(time.Second), now.Add(time.Second), "", path)
	mustInsertEvent(t, db, "porch", now, now, "", filepath.Join(dir, "expired.jpg"))
	writeEventMedia(t, filepath.Join(dir, "orphan.jpg"), "unused", now)
	out, err := r.StorageBreakdown()
	if err != nil {
		t.Fatal(err)
	}
	if out.Snapshots.UsedBytes != 5 {
		t.Fatalf("one five-byte snapshot was counted as %d bytes", out.Snapshots.UsedBytes)
	}
}

func TestStorageSnapshotLinks(t *testing.T) {
	cfg := newTestRecConfig(t.TempDir())
	db := openTestStorageDB(t)
	dir := filepath.Join(cfg.Path, "snapshots")
	r := New(cfg, config.EventConfig{}, nil, db, nil, dir, "", nil)
	path := filepath.Join(dir, "porch", "event.jpg")
	now := time.Now().UTC()
	writeEventMedia(t, filepath.Join(cfg.Path, "saved.jpg"), "image", now)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	mustInsertEvent(t, db, "porch", now, now, "", path)
	if err := os.Symlink(filepath.Join(t.TempDir(), "outside.jpg"), path); err != nil {
		t.Fatal(err)
	}
	if _, err := r.StorageBreakdown(); err == nil {
		t.Fatal("snapshot outside the recording drive was treated as expired")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../saved.jpg", path); err != nil {
		t.Fatal(err)
	}
	out, err := r.StorageBreakdown()
	if err != nil || out.Snapshots.UsedBytes != 5 {
		t.Fatalf("snapshot linked within recording drive: %+v, error %v", out, err)
	}
}

func TestStorageExpiredSnapshotAllocations(t *testing.T) {
	r, first := pendingSnapshotLibrary(t, 512)
	if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 20, 20)), first, 85); err != nil {
		t.Fatal(err)
	}
	checkPendingSnapshot(t, r, first, true)
	if err := os.Rename(filepath.Dir(first), filepath.Dir(first)+".expired"); err != nil {
		t.Fatal(err)
	}
	// All rows refer to the same expired camera directory. Only the
	// index read should allocate per path.
	allocs := testing.AllocsPerRun(3, func() {
		r.storageCache.Store(&storageCache{})
		out, err := r.StorageBreakdown()
		if err != nil || out.Snapshots.UsedBytes != 0 {
			t.Fatalf("expired snapshots: %+v, error %v", out, err)
		}
	})
	t.Logf("allocations for 512 expired snapshots: %.0f", allocs)
	if allocs > 512*6 {
		t.Fatalf("expired snapshot directory caused %.0f allocations", allocs)
	}
}

func BenchmarkSnapshotStorageBreakdown(b *testing.B) {
	for _, present := range []int{0, 1000, 10000} {
		b.Run(fmt.Sprintf("present_%d", present), func(b *testing.B) {
			tmp := b.TempDir()
			db, err := storage.New(filepath.Join(tmp, "index.db"))
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = db.Close() })
			dir := filepath.Join(tmp, "snapshots")
			if err := os.Mkdir(dir, 0755); err != nil {
				b.Fatal(err)
			}
			r := New(newTestRecConfig(tmp), config.EventConfig{}, nil, db, nil, dir, filepath.Join(tmp, "reserve"), nil)
			tx, err := db.Raw().Begin()
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			insert, err := tx.Prepare("INSERT INTO events (id,camera,label,score,timestamp,snapshot_path,snapshot_available) VALUES (?,?,'person',0.9,?,?,?)")
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = insert.Close() }()
			cameras := []string{"front", "porch", "garage", "garden"}
			for _, cam := range cameras {
				r.RegisterCamera(cam, "")
				if err := os.Mkdir(filepath.Join(dir, cam), 0755); err != nil {
					b.Fatal(err)
				}
			}
			now := time.Now().UTC()
			for i := range 10000 {
				cam := cameras[i%len(cameras)]
				id := fmt.Sprintf("event-%06d", i)
				path := filepath.Join(dir, cam, id+".jpg")
				if i < present {
					if err := os.WriteFile(path, []byte("image"), 0600); err != nil {
						b.Fatal(err)
					}
				}
				if _, err := insert.Exec(id, cam, now, path, i < present); err != nil {
					b.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			for _, state := range []string{"cold", "warm"} {
				b.Run(state, func(b *testing.B) {
					if state == "warm" {
						if _, err := r.StorageBreakdown(); err != nil {
							b.Fatal(err)
						}
					}
					b.ReportAllocs()
					for b.Loop() {
						if state == "cold" {
							r.storageCache.Store(&storageCache{})
						}
						out, err := r.StorageBreakdown()
						if err != nil || out.Snapshots.UsedBytes != int64(present)*5 {
							b.Fatalf("unexpected snapshot usage: %+v, error %v", out, err)
						}
					}
				})
			}
		})
	}
}
