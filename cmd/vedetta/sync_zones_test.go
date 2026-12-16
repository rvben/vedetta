package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/storage"
)

// A config zone seeds its enter delay into the database once, and a zone that
// leaves it unset gets the default every zone had before the setting existed.
func TestSyncConfigZones_SeedsEnterDelay(t *testing.T) {
	db, err := storage.New(filepath.Join(t.TempDir(), "vedetta.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	zero := time.Duration(0)
	points := [][]float64{{0, 0.75}, {0.62, 0.75}, {0.62, 1}, {0, 1}}
	cams := []config.CameraConfig{{
		Name: "front_door",
		URL:  "rtsp://192.0.2.10/stream",
		Zones: []config.Zone{
			{Name: "path", Points: points, EnterDelay: &zero},
			{Name: "drive", Points: points},
		},
	}}
	manager := &camera.Manager{}
	cam := camera.NewTestCamera("front_door")
	manager.RegisterForTest(cam)

	syncConfigZones(db, cams, manager)

	want := map[string]int{"path": 0, "drive": 3000}
	for name, ms := range want {
		z, err := db.GetZone("front_door", name)
		if err != nil || z == nil {
			t.Fatalf("GetZone(%s): zone %v, err %v", name, z, err)
		}
		if z.EnterDelayMS != ms {
			t.Errorf("stored %s enter_delay_ms = %d, want %d", name, z.EnterDelayMS, ms)
		}
	}
	for _, z := range cam.Zones() {
		if z.EnterDelayMS != want[z.Name] {
			t.Errorf("running %s enter_delay_ms = %d, want %d", z.Name, z.EnterDelayMS, want[z.Name])
		}
	}
	if len(cam.Zones()) != 2 {
		t.Errorf("running camera has %d zones, want 2", len(cam.Zones()))
	}
}
