package storage

import (
	"testing"

	"github.com/rvben/vedetta/internal/camera"
)

// A database from before schema 11 has zones without an enter delay. Upgrading
// must give each of them the 3 s debounce every zone had until then, so no
// existing zone changes behaviour.
func TestMigrate_V11BackfillsZoneEnterDelay(t *testing.T) {
	db, _ := openRaw(t)
	if err := migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// Turn the fresh database into a version 10 one holding a zone.
	if _, err := db.Exec(`ALTER TABLE zones DROP COLUMN enter_delay_ms`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO zones (camera, name, x1, y1, x2, y2) VALUES ('front_door', 'path', 0, 0.75, 0.62, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := setUserVersion(db, 10); err != nil {
		t.Fatal(err)
	}

	if err := migrate(db); err != nil {
		t.Fatalf("migrate from 10: %v", err)
	}
	if got := mustUserVersion(t, db); got != currentSchemaVersion {
		t.Errorf("user_version = %d, want %d", got, currentSchemaVersion)
	}
	z, err := (&DB{db: db}).GetZone("front_door", "path")
	if err != nil || z == nil {
		t.Fatalf("GetZone: zone %v, err %v", z, err)
	}
	if z.EnterDelayMS != 3000 {
		t.Errorf("enter_delay_ms after upgrade = %d, want 3000", z.EnterDelayMS)
	}
}

func TestSaveZone_EnterDelayRoundTrip(t *testing.T) {
	db := newTestDB(t)
	zone := camera.Zone{Camera: "front_door", Name: "path", Points: [][]float64{{0, 0.75}, {0.62, 0.75}, {0.62, 1}, {0, 1}}}

	for _, ms := range []int{0, 1500, 60000} {
		zone.EnterDelayMS = ms
		if err := db.SaveZone(zone); err != nil {
			t.Fatalf("SaveZone(enter_delay_ms=%d): %v", ms, err)
		}
		got, err := db.GetZone("front_door", "path")
		if err != nil || got == nil {
			t.Fatalf("GetZone: zone %v, err %v", got, err)
		}
		if got.EnterDelayMS != ms {
			t.Errorf("GetZone enter_delay_ms = %d, want %d", got.EnterDelayMS, ms)
		}
		listed, err := db.ListZones("front_door")
		if err != nil || len(listed) != 1 {
			t.Fatalf("ListZones: %v, err %v", listed, err)
		}
		if listed[0].EnterDelayMS != ms {
			t.Errorf("ListZones enter_delay_ms = %d, want %d", listed[0].EnterDelayMS, ms)
		}
	}
}

func TestSaveZone_RejectsEnterDelayOutOfRange(t *testing.T) {
	db := newTestDB(t)
	for _, ms := range []int{-1, 60001} {
		err := db.SaveZone(camera.Zone{Camera: "front_door", Name: "path", EnterDelayMS: ms})
		if err == nil {
			t.Errorf("SaveZone(enter_delay_ms=%d) = nil, want an error", ms)
		}
	}
	if zones, _ := db.ListZones("front_door"); len(zones) != 0 {
		t.Errorf("rejected zones were stored: %+v", zones)
	}
}
