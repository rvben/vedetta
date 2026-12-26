package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/storage"
)

func requestJSON(s *Server, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	return w
}

func unitVector(dim, i int) []byte {
	v := make([]float32, dim)
	v[i] = 1
	return detect.Float32ToBytes(v)
}

func saveTestFace(t *testing.T, db *storage.DB, person *int64, embedding []byte) int64 {
	t.Helper()
	id, err := db.SaveFace(storage.Face{Camera: "porch", PersonID: person, Embedding: embedding,
		Confidence: 0.9, Timestamp: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A person made from a face that nobody was matched to must be recognized the
// next time they come by.
func TestPersonNamedFromAFaceIsRecognized(t *testing.T) {
	s, db := newTestServer(t)
	vector := unitVector(detect.FaceEmbeddingDim, 3)
	face := saveTestFace(t, db, nil, vector)

	w := requestJSON(s, http.MethodPut, fmt.Sprintf("/api/faces/%d/assign", face), `{"name":"Sam"}`)
	var got struct {
		PersonID int64 `json:"person_id"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.PersonID == 0 {
		t.Fatalf("assign returned %d: %s", w.Code, w.Body)
	}
	var matched int64
	if err := db.FaceTransaction(t.Context(), func(store storage.FaceStore) error {
		var err error
		matched, _, err = matchFaceToPerson(store, detect.BytesToFloat32(vector), 0.62)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if matched != got.PersonID {
		t.Fatalf("the same face matches person %d, want %d", matched, got.PersonID)
	}
}

// Faces of an earlier model stay in the database until they expire. Their
// vectors have another length.
func TestMergePeopleWithFacesOfTwoModels(t *testing.T) {
	s, db := newTestServer(t)
	vector := unitVector(detect.FaceEmbeddingDim, 3)
	target, err := db.SavePerson("Sam", false, vector)
	if err != nil {
		t.Fatal(err)
	}
	source, err := db.SavePerson("", false, unitVector(512, 400))
	if err != nil {
		t.Fatal(err)
	}
	saveTestFace(t, db, &target, vector)
	saveTestFace(t, db, &source, unitVector(512, 400))
	saveTestFace(t, db, &target, vector)

	w := requestJSON(s, http.MethodPost, "/api/people/merge", fmt.Sprintf(`{"target_id":%d,"source_id":%d}`, target, source))
	if w.Code != http.StatusOK {
		t.Fatalf("merge returned %d: %s", w.Code, w.Body)
	}
	person, err := db.GetPerson(target)
	if err != nil {
		t.Fatal(err)
	}
	if similarity := detect.CosineSimilarity(detect.BytesToFloat32(person.Centroid), detect.BytesToFloat32(vector)); similarity < 0.999 {
		t.Fatalf("after the merge the person resembles their own face for %v", similarity)
	}
}

func TestAssignAndMergeWithSomeoneWhoDoesNotExist(t *testing.T) {
	s, db := newTestServer(t)
	person, err := db.SavePerson("Sam", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	face := saveTestFace(t, db, nil, unitVector(detect.FaceEmbeddingDim, 3))
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPut, "/api/faces/9999/assign", `{"name":"Nobody"}`},
		{http.MethodPut, fmt.Sprintf("/api/faces/%d/assign", face), `{"person_id":9999}`},
		{http.MethodPost, "/api/people/merge", fmt.Sprintf(`{"target_id":9999,"source_id":%d}`, person)},
		{http.MethodPost, "/api/people/merge", fmt.Sprintf(`{"target_id":%d,"source_id":9999}`, person)},
	} {
		if w := requestJSON(s, tc.method, tc.path, tc.body); w.Code != http.StatusNotFound {
			t.Errorf("%s %s %s returned %d: %s", tc.method, tc.path, tc.body, w.Code, w.Body)
		}
	}
	people, err := db.ListPeople()
	if err != nil || len(people) != 1 || people[0].ID != person {
		t.Fatalf("people afterwards: %+v, %v", people, err)
	}
}

// An event can show several people, and carries the name of one of them.
func TestRenamingAndAssigningKeepTheNamesOfOthers(t *testing.T) {
	s, db := newTestServer(t)
	person, err := db.SavePerson("Ana", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	labels := func() map[string]string {
		t.Helper()
		got := make(map[string]string)
		for _, id := range []string{"hers", "with-bob", "ignored", "new"} {
			ev, err := db.GetEventByID(id)
			if err != nil || ev == nil {
				t.Fatalf("event %s: %v, %v", id, ev, err)
			}
			got[id] = ev.SubLabel
		}
		return got
	}
	addFace := func(event string, person *int64) int64 {
		t.Helper()
		id, err := db.SaveFace(storage.Face{EventID: event, Camera: "porch", PersonID: person,
			Embedding: unitVector(detect.FaceEmbeddingDim, 3), Timestamp: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	for id, label := range map[string]string{"hers": "Ana", "with-bob": "Bob", "ignored": "_ignored", "new": ""} {
		if err := db.SaveEvent(camera.Event{ID: id, CameraName: "porch", Label: "person", SubLabel: label, Timestamp: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if id != "new" {
			addFace(id, &person)
		}
	}
	unmatched := addFace("new", nil)

	if w := requestJSON(s, http.MethodPut, fmt.Sprintf("/api/people/%d", person), `{"name":"Anna"}`); w.Code != http.StatusOK {
		t.Fatalf("rename returned %d: %s", w.Code, w.Body)
	}
	if got, want := labels(), (map[string]string{"hers": "Anna", "with-bob": "Bob", "ignored": "_ignored", "new": ""}); !maps.Equal(got, want) {
		t.Errorf("events after the rename: %v, want %v", got, want)
	}

	if w := requestJSON(s, http.MethodPut, fmt.Sprintf("/api/faces/%d/assign", unmatched), fmt.Sprintf(`{"person_id":%d}`, person)); w.Code != http.StatusOK {
		t.Fatalf("assign returned %d: %s", w.Code, w.Body)
	}
	if got, want := labels(), (map[string]string{"hers": "Anna", "with-bob": "Bob", "ignored": "_ignored", "new": "Anna"}); !maps.Equal(got, want) {
		t.Errorf("events after the assignment: %v, want %v", got, want)
	}
}

func TestUpdatingSomeoneWhoDoesNotExist(t *testing.T) {
	s, _ := newTestServer(t)
	for _, body := range []string{`{"name":"Nobody"}`, `{"ignore":true}`} {
		if w := requestJSON(s, http.MethodPut, "/api/people/9999", body); w.Code != http.StatusNotFound {
			t.Errorf("PUT /api/people/9999 %s returned %d: %s", body, w.Code, w.Body)
		}
	}
}
