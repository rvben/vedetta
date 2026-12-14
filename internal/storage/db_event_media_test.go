package storage

import (
	"fmt"
	"testing"
	"time"
)

func TestEventMediaBatches(t *testing.T) {
	db := newTestDB(t)
	db.Raw().SetMaxOpenConns(1)
	for _, err := range db.EventMediaBatches() {
		t.Fatalf("unexpected page on empty database: %v", err)
	}
	const count = 1100
	if _, err := db.Raw().Exec(`
		WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<?)
		INSERT INTO events(rowid,id,camera,label,score,timestamp,snapshot_path,clip_path)
		SELECT i*2-4, printf('event-%04d', i), 'porch', 'person', 0.9, ?,
			CASE WHEN i%2=0 THEN 'image.jpg' END,
			CASE WHEN i%2=1 THEN 'event.mp4' END
		FROM seq`, count, time.Now()); err != nil {
		t.Fatal(err)
	}
	mustSaveEvent(t, db, makeEvent("no-media", "porch", "person", 0.9, time.Now()))
	seen := 0
	for batch, err := range db.EventMediaBatches() {
		if err != nil || len(batch) == 0 || len(batch) > 500 {
			t.Fatalf("unexpected batch length %d, error %v", len(batch), err)
		}
		if db.Raw().Stats().InUse != 0 {
			t.Fatal("media checks would hold the only connection")
		}
		if seen == 0 {
			later := makeEvent("later", "porch", "person", 0.9, time.Now())
			later.SnapshotPath = "later.jpg"
			mustSaveEvent(t, db, later)
		}
		for _, ref := range batch {
			seen++
			if ref.ID != fmt.Sprintf("event-%04d", seen) || (ref.SnapshotPath != "") != (seen%2 == 0) || (ref.ClipPath != "") != (seen%2 == 1) {
				t.Fatalf("unexpected entry %d: %+v", seen, ref)
			}
		}
	}
	if seen != count {
		t.Fatalf("visited %d of %d original events", seen, count)
	}
}
