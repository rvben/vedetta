package api

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/storage"
)

func TestRecognitionThumbnailUsesAvailableFace(t *testing.T) {
	srv, db := newTestServer(t)
	person, err := db.SavePersonWithEvent("visitor", false, nil, "expired")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "face.jpg")
	if err := os.WriteFile(file, []byte("crop"), 0600); err != nil {
		t.Fatal(err)
	}
	save := func(path string, c float64) int64 {
		id, err := db.SaveFace(storage.Face{Camera: "gate", PersonID: &person, Confidence: c, Timestamp: time.Now(), CropPath: path, Embedding: []byte{1}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	save(file+".missing", .99)
	good := save(file, .8)
	for _, want := range []int64{good, 0} {
		w := httptest.NewRecorder()
		srv.ListPeople(w, httptest.NewRequest("GET", "/api/people", nil))
		var page struct {
			Items []struct {
				Best      int64  `json:"best_face_id"`
				Source    string `json:"source_event_id"`
				Available *bool  `json:"source_snapshot_available"`
				Total     int    `json:"face_count"`
			} `json:"items"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Items) != 1 {
			t.Fatal(w.Body.String())
		}
		p := page.Items[0]
		if p.Best != want || p.Source != "expired" || p.Available == nil || *p.Available || p.Total != 2 {
			t.Errorf("want best %d, original source and two faces without an expired preview, got %s", want, w.Body.String())
		}
		if want != 0 {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestRecognitionThumbnailReportsReferenceAvailability(t *testing.T) {
	srv, db := newTestServer(t)
	id, path := seedObjectWithCrop(t, db, "van")
	ref := path + ".ref"
	if err := os.Rename(path, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveObjectReference(storage.ObjectReference{ObjectID: id, CropPath: ref, Embedding: []byte{1}}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/objects", nil)
	for _, want := range []bool{true, false, true} {
		objects, refs := httptest.NewRecorder(), httptest.NewRecorder()
		srv.ListObjects(objects, req)
		srv.ListObjectReferences(refs, req, id)
		for _, w := range []*httptest.ResponseRecorder{objects, refs} {
			var page struct {
				Items []struct {
					Available *bool `json:"crop_available"`
				} `json:"items"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Items) != 1 || page.Items[0].Available == nil || *page.Items[0].Available != want {
				t.Errorf("availability should be %t, got %s", want, w.Body.String())
			}
		}
		crop := httptest.NewRecorder()
		srv.GetObjectCrop(crop, req, id, GetObjectCropParams{})
		if (crop.Code == 200) != want {
			t.Fatalf("actual image status %d, want available %t", crop.Code, want)
		}
		from, to := ref, ref+".away"
		if !want {
			from, to = to, from
		}
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
}
