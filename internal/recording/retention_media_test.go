package recording

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/storage"
)

func TestRetentionMediaNestedDrive(t *testing.T) {
	cfg := newTestRecConfig(t.TempDir())
	db := openTestStorageDB(t)
	dir := filepath.Join(cfg.Path, "snapshots")
	r := New(cfg, config.EventConfig{}, nil, db, nil, dir, "", nil)
	now := time.Now().UTC()
	ev := camera.Event{ID: "one", CameraName: "porch", Timestamp: now,
		SnapshotPath: filepath.Join(dir, "porch", "one.jpg"), SnapshotAvailable: true,
		ClipPath: filepath.Join(cfg.Path, "porch", "clips", "expired.mp4"), ClipAvailable: true}
	writeEventMedia(t, ev.SnapshotPath, "photo", now)
	if err := db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		r.runCleanup()
		got, err := db.GetEventByID(ev.ID)
		if err != nil || got == nil {
			t.Fatal("event read", err)
		}
		if got.SnapshotAvailable != want || got.ClipAvailable {
			t.Errorf("snapshot %t, clip %t, want snapshot %t, clip false", got.SnapshotAvailable, got.ClipAvailable, want)
		}
	}
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := os.Rename(dir+".offline", dir); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := os.Remove(ev.SnapshotPath); err != nil {
		t.Fatal(err)
	}
	check(false)
	writeEventMedia(t, ev.SnapshotPath, "restored", now)
	check(true)
}

func TestRetentionMediaDisconnectDuringCleanup(t *testing.T) {
	cfg := newTestRecConfig(t.TempDir())
	cfg.RetainDays = 0
	cfg.EventRetain = 1
	db := openTestStorageDB(t)
	dir := filepath.Join(cfg.Path, "snapshots")
	r := New(cfg, config.EventConfig{}, nil, db, nil, dir, "", nil)
	now := time.Now().UTC()
	ev := camera.Event{ID: "one", CameraName: "porch", Timestamp: now,
		SnapshotPath: filepath.Join(dir, "porch", "one.jpg"), SnapshotAvailable: true}
	writeEventMedia(t, ev.SnapshotPath, "photo", now)
	if err := db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}

	// With segment expiry disabled, the first query reads protected crops
	// after opening the snapshot directory. Swap it before reconciliation.
	pool := db.Raw()
	pool.SetMaxOpenConns(1)
	conn, err := pool.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	waited := pool.Stats().WaitCount
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.runCleanup()
	}()
	defer func() {
		_ = conn.Close()
		<-done
	}()
	deadline := time.Now().Add(3 * time.Second)
	for pool.Stats().WaitCount == waited {
		if time.Now().After(deadline) {
			t.Fatal("cleanup did not reach the protected crop query")
		}
		time.Sleep(time.Millisecond)
	}
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	got, err := db.GetEventByID(ev.ID)
	if err != nil || got == nil || !got.SnapshotAvailable {
		t.Fatalf("snapshot hidden after a directory change during cleanup, error %v", err)
	}
}

func TestRetentionMediaWriteFailure(t *testing.T) {
	for _, action := range []string{"ABORT", "ROLLBACK"} {
		t.Run(action, func(t *testing.T) { checkMediaWriteFailure(t, action) })
	}
}

func checkMediaWriteFailure(t *testing.T, action string) {
	r, db := newTestRecorder(t)
	db.Raw().SetMaxOpenConns(1)
	missing := filepath.Join(r.config.Path, "missing")
	if _, err := db.Raw().Exec(`
		WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<1050)
		INSERT INTO events(id,camera,label,score,timestamp,clip_path,clip_available)
		SELECT printf('event-%04d', i), 'porch', 'person', 0.9, ?, ? || i || '.mp4', 1 FROM seq`,
		time.Now(), missing); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Raw().Exec(`CREATE TRIGGER reject_one BEFORE UPDATE OF clip_available ON events
		WHEN OLD.id='event-0002' BEGIN SELECT RAISE(` + action + `, 'clip update failed'); END`); err != nil {
		t.Fatal(err)
	}
	check := func(want int) {
		t.Helper()
		done := make(chan struct{})
		go func() {
			r.runCleanup()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			db.Raw().SetMaxOpenConns(2)
			t.Fatal("cleanup blocked with one database connection")
		}
		var count int
		if err := db.Raw().QueryRow("SELECT COUNT(*) FROM events WHERE clip_available").Scan(&count); err != nil || count != want {
			t.Fatalf("available clips = %d, want %d, error %v", count, want, err)
		}
	}
	check(1)
	if _, err := db.Raw().Exec("DROP TRIGGER reject_one"); err != nil {
		t.Fatal(err)
	}
	check(0)
}

func TestRetentionMediaExpiredDirectories(t *testing.T) {
	r, db := newTestRecorder(t)
	const count = 1024
	if _, err := db.Raw().Exec(`
		WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<?)
		INSERT INTO events(id,camera,label,score,timestamp,snapshot_path,clip_path)
		SELECT printf('old-%04d', i), 'porch', 'person', 0.9, ?,
			? || i || '.jpg', ? || i || '.mp4' FROM seq`,
		count, time.Now(), filepath.Join(r.config.Path, "snapshots", "porch", "old"),
		filepath.Join(r.config.Path, "porch", "clips", "expired", "old")); err != nil {
		t.Fatal(err)
	}
	// The same two expired directories should not require new handles
	// and file errors for every row in the history.
	allocs := testing.AllocsPerRun(3, r.runCleanup)
	t.Logf("allocations for %d expired pairs: %.0f", count, allocs)
	if allocs > 12*count {
		t.Fatalf("repeated directory lookups caused %.0f allocations", allocs)
	}
}

// Measure the entire pass under the recorder lock. The initial expiration
// pass writes changed flags. Subsequent passes still check for restored files.
func BenchmarkRetentionMedia(b *testing.B) {
	for _, state := range []string{"expired", "changed", "mixed"} {
		b.Run(state, func(b *testing.B) {
			tmp := b.TempDir()
			cfg := newTestRecConfig(tmp)
			cfg.EventRetain = 7
			db, err := storage.New(filepath.Join(tmp, "index.db"))
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = db.Close() })
			dir := filepath.Join(cfg.Path, "snapshots")
			r := New(cfg, config.EventConfig{RetainDays: 90}, nil, db, nil, dir, filepath.Join(tmp, "reserve"), nil)
			tx, err := db.Raw().Begin()
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			insert, err := tx.Prepare("INSERT INTO events (id,camera,label,score,timestamp,snapshot_path,snapshot_available,clip_path,clip_available) VALUES (?,?,'person',0.95,?,?,?,?,?)")
			if err != nil {
				b.Fatal(err)
			}
			defer insert.Close()
			now := time.Now().UTC()
			for i := range 10000 {
				cam := []string{"porch", "garage", "front", "garden"}[i%4]
				id := fmt.Sprintf("event-%05d", i)
				snap := filepath.Join(dir, cam, id+".jpg")
				clip := filepath.Join(cfg.Path, cam, "clips", now.Format("2006-01-02"), id+".mp4")
				present := state == "mixed" && i < 1000
				if present || i == 0 {
					for _, file := range []string{snap, clip} {
						if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
							b.Fatal(err)
						}
						if err := os.WriteFile(file, []byte("media"), 0600); err != nil {
							b.Fatal(err)
						}
					}
				}
				if _, err := insert.Exec(id, cam, now, snap, present || i == 0, clip, present || i == 0); err != nil {
					b.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			want := 1
			if state == "mixed" {
				want = 1000
			}
			b.ReportAllocs()
			for b.Loop() {
				b.StopTimer()
				if state == "changed" {
					if _, err := db.Raw().Exec("UPDATE events SET snapshot_available=1, clip_available=1"); err != nil {
						b.Fatal(err)
					}
				}
				b.StartTimer()
				r.runCleanup()
				b.StopTimer()
				var snaps, clips int
				if err := db.Raw().QueryRow("SELECT SUM(snapshot_available), SUM(clip_available) FROM events").Scan(&snaps, &clips); err != nil || snaps != want || clips != want {
					b.Fatalf("available snapshots %d, clips %d, want %d, error %v", snaps, clips, want, err)
				}
				b.StartTimer()
			}
		})
	}
}
