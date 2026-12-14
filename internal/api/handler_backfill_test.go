package api

import (
	"encoding/json"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/snapshot"
)

type backfillRecognizer struct{ calls int }

func (f *backfillRecognizer) MatchThreshold() float64 { return 0.55 }

func (f *backfillRecognizer) DetectAndEmbed(*image.RGBA, [4]int) []detect.FaceResult {
	f.calls++
	return []detect.FaceResult{{Embedding: []float32{1, 0}, Confidence: 0.95}}
}

func requestBackfill(s *Server) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/faces/backfill", nil))
	return w
}

func TestBackfillEventSnapshots(t *testing.T) {
	s, db := newTestServer(t)
	if got := requestBackfill(s).Code; got != http.StatusServiceUnavailable {
		t.Fatalf("disabled recognizer returned %d", got)
	}
	detector := &backfillRecognizer{}
	s.faceRecognizer = detector
	img := image.NewRGBA(image.Rect(0, 0, 112, 112))
	save := func(dir, file string) string {
		t.Helper()
		path := filepath.Join(s.snapshotPath, dir, file)
		if err := snapshot.SaveSnapshot(img, path, 85); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// The stored filename can differ from the event ID. The camera no
	// longer has to be in the current configuration.
	event := camera.Event{ID: "original", CameraName: "porch", Timestamp: time.Now().UTC(),
		SnapshotPath: save("porch", "archived.jpg"), SnapshotAvailable: true}
	if err := db.SaveEvent(event); err != nil {
		t.Fatal(err)
	}
	save("porch", "orphan.jpg")
	save("other", "original.jpg")
	if s.recorder.SaveFaceCrop(img) == "" || s.recorder.SaveObjectCrop(img, [4]int{0, 0, 112, 112}, 7) == "" {
		t.Fatal("expected saved identification crops")
	}
	for i, want := range []int{1, 0} {
		w := requestBackfill(s)
		var got struct{ Scanned, Faces, Skipped int }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("backfill returned %d: %s", w.Code, w.Body)
		}
		if detector.calls != 1 || got.Scanned != want || got.Faces != want || got.Skipped != i {
			t.Fatalf("run %d: %d inference calls, progress %+v", i+1, detector.calls, got)
		}
	}
	faces, err := db.ListUnmatchedFaces(10)
	if err != nil || len(faces) != 1 || faces[0].EventID != event.ID || faces[0].Camera != event.CameraName {
		t.Fatalf("saved faces %+v, error %v", faces, err)
	}
}

func TestBackfillUnrelatedDirectory(t *testing.T) {
	s, db := newTestServer(t)
	s.faceRecognizer = &backfillRecognizer{}
	path := filepath.Join(s.snapshotPath, "porch", "one.jpg")
	if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 112, 112)), path, 85); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveEvent(camera.Event{ID: "one", CameraName: "porch", Timestamp: time.Now(), SnapshotPath: path, SnapshotAvailable: true}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.snapshotPath, "unrelated")
	if err := os.Mkdir(dir, 0000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
	if _, err := os.ReadDir(dir); err == nil {
		t.Skip("host permits listing a mode 000 directory")
	}
	w := requestBackfill(s)
	var got struct{ Scanned, Faces int }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Scanned != 1 || got.Faces != 1 {
		t.Fatalf("backfill returned %d: %s", w.Code, w.Body)
	}
}

func TestBackfillRelativeSnapshotDirectory(t *testing.T) {
	s, db := newTestServer(t)
	detector := &backfillRecognizer{}
	s.faceRecognizer = detector
	dir := s.snapshotPath
	t.Chdir(filepath.Dir(dir))
	s.snapshotPath = filepath.Base(dir)
	for _, root := range []string{dir, s.snapshotPath, "reserve"} {
		id := filepath.Base(root)
		if filepath.IsAbs(root) {
			id = "absolute"
		}
		path := filepath.Join(root, "porch", id+".jpg")
		if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 112, 112)), path, 85); err != nil {
			t.Fatal(err)
		}
		if err := db.SaveEvent(camera.Event{ID: id, CameraName: "porch", Timestamp: time.Now(), SnapshotPath: path, SnapshotAvailable: true}); err != nil {
			t.Fatal(err)
		}
	}
	w := requestBackfill(s)
	if w.Code != http.StatusOK || detector.calls != 2 {
		t.Fatalf("expected two primary snapshots, got %d calls and HTTP %d: %s", detector.calls, w.Code, w.Body)
	}
}

func TestBackfillUnavailableFaceIndex(t *testing.T) {
	s, db := newTestServer(t)
	detector := &backfillRecognizer{}
	s.faceRecognizer = detector
	if err := os.Mkdir(s.snapshotPath, 0755); err != nil {
		t.Fatal(err)
	}
	dropTable(t, db, "faces")
	w := requestBackfill(s)
	if w.Code != http.StatusInternalServerError || detector.calls != 0 {
		t.Fatalf("unreadable face index returned %d: %s", w.Code, w.Body)
	}
}

func TestBackfillCameraDirectoryCase(t *testing.T) {
	s, db := newTestServer(t)
	detector := &backfillRecognizer{}
	s.faceRecognizer = detector
	dir := filepath.Join(s.snapshotPath, "Garage")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.snapshotPath, "garage", "one.jpg")
	if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 112, 112)), path, 85); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveEvent(camera.Event{ID: "one", CameraName: "garage", Timestamp: time.Now(), SnapshotPath: path, SnapshotAvailable: true}); err != nil {
		t.Fatal(err)
	}
	w := requestBackfill(s)
	if w.Code != http.StatusOK || detector.calls != 1 {
		t.Fatalf("camera snapshot skipped, got %d calls and HTTP %d: %s", detector.calls, w.Code, w.Body)
	}
}
