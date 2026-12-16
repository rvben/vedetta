package storage

import (
	"encoding/json"
	"testing"

	"github.com/rvben/vedetta/internal/camera"
)

// A zone saved without labels matches every label. Reading it back must give
// an empty list, which encodes as the JSON array the API contract promises,
// never nil, which encodes as null.
func TestZoneWithoutLabelsReadsAsEmptyList(t *testing.T) {
	db := newTestDB(t)
	if err := db.SaveZone(camera.Zone{Camera: "cam", Name: "all", Points: [][]float64{{0, 0}, {1, 0}, {1, 1}}}); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetZone("cam", "all")
	if err != nil || got == nil {
		t.Fatalf("GetZone: zone %v, err %v", got, err)
	}
	listed, err := db.ListZones("cam")
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListZones: %v, err %v", listed, err)
	}
	for name, z := range map[string]camera.Zone{"GetZone": *got, "ListZones": listed[0]} {
		data, _ := json.Marshal(z.Labels)
		if string(data) != "[]" {
			t.Errorf("%s labels encode as %s, want []", name, data)
		}
	}
}
