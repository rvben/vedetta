package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/recording"
	"github.com/rvben/vedetta/internal/storage"
)

// A maliciously crafted event label (or camera name embedded in the ID) must
// not break out of the quoted Content-Disposition filename. The download
// filename has to be sanitized to a single safe filename component.
func TestEventSnapshotDownloadFilenameSanitized(t *testing.T) {
	srv, db := newTestServer(t)

	dir := t.TempDir()
	snap := filepath.Join(dir, "snap.jpg")
	if err := os.WriteFile(snap, []byte{0xff, 0xd8, 0xff, 0xd9}, 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}

	ev := camera.Event{
		ID:                "evt1",
		CameraName:        "cam",
		Label:             `person"; attr="x`,
		Score:             0.9,
		Box:               [4]int{1, 2, 3, 4},
		Timestamp:         time.Now(),
		SnapshotPath:      snap,
		SnapshotAvailable: true,
	}
	if err := db.SaveEvent(ev); err != nil {
		t.Fatalf("save event: %v", err)
	}

	dl := "1"
	req := httptest.NewRequest(http.MethodGet, "/api/events/evt1/snapshot?download=1", nil)
	w := httptest.NewRecorder()
	srv.GetEventSnapshot(w, req, "evt1", GetEventSnapshotParams{Download: &dl})

	cd := w.Header().Get("Content-Disposition")
	if cd == "" {
		t.Fatal("missing Content-Disposition header")
	}
	if n := strings.Count(cd, `"`); n != 2 {
		t.Fatalf("Content-Disposition has %d quotes, want 2 (filename escaped out of quoting): %q", n, cd)
	}
	if strings.Contains(cd, "; attr=") {
		t.Fatalf("Content-Disposition allows header injection: %q", cd)
	}
}

func TestEventClipDownloadFilenameSanitized(t *testing.T) {
	srv, db := newTestServer(t)

	dir := t.TempDir()
	clip := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(clip, []byte("fakemp4"), 0o600); err != nil {
		t.Fatalf("write clip: %v", err)
	}

	ev := camera.Event{
		ID:            "evt2",
		CameraName:    "cam",
		Label:         `car"; evil="1`,
		Score:         0.8,
		Box:           [4]int{1, 2, 3, 4},
		Timestamp:     time.Now(),
		ClipPath:      clip,
		ClipAvailable: true,
	}
	if err := db.SaveEvent(ev); err != nil {
		t.Fatalf("save event: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/events/evt2/clip?download=1", nil)
	w := httptest.NewRecorder()
	srv.GetEventClip(w, req, "evt2")

	cd := w.Header().Get("Content-Disposition")
	if cd == "" {
		t.Fatal("missing Content-Disposition header")
	}
	if n := strings.Count(cd, `"`); n != 2 {
		t.Fatalf("Content-Disposition has %d quotes, want 2: %q", n, cd)
	}
	if strings.Contains(cd, "; evil=") {
		t.Fatalf("Content-Disposition allows header injection: %q", cd)
	}
}

func TestEventMediaDuringRecordingDriveOutage(t *testing.T) {
	s, db := newTestServer(t)
	root := s.recorder.Path()
	ev := camera.Event{ID: "drive", CameraName: "front", Timestamp: time.Now(), Label: "person",
		ClipPath: filepath.Join(root, "clip.mp4"), ClipAvailable: true, SnapshotPath: filepath.Join(root, "snap.jpg"), SnapshotAvailable: true}
	if err := db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}
	faceID, err := db.SaveFace(storage.Face{EventID: ev.ID, Camera: ev.CameraName, Timestamp: ev.Timestamp, Embedding: []byte{1}, CropPath: ev.SnapshotPath})
	if err != nil {
		t.Fatal(err)
	}
	objectID, err := db.SaveKnownObject(storage.KnownObject{Name: "bicycle", Label: "bicycle", Centroid: []byte{1}, CropPath: ev.SnapshotPath})
	if err != nil {
		t.Fatal(err)
	}
	write := func(data string) {
		t.Helper()
		for _, p := range []string{ev.ClipPath, ev.SnapshotPath} {
			if err := os.WriteFile(p, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	check := func(online bool) {
		t.Helper()
		faceRoute := fmt.Sprintf("/api/faces/%d/crop", faceID)
		for _, route := range []string{
			"/api/events/drive/clip", "/api/events/drive/clip?download=1",
			"/api/events/drive/snapshot?raw=1", "/api/events/drive/snapshot",
			faceRoute, fmt.Sprintf("/api/objects/%d/crop", objectID),
		} {
			w := get(route)
			if !online && (w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Disposition") != "") {
				t.Errorf("%s served offline response with headers %v", route, w.Header())
			}
			if online && route == faceRoute && !strings.Contains(w.Header().Get("Cache-Control"), "max-age=86400") {
				t.Error("valid crop lost its cache lifetime")
			}
			if online && (w.Code != 200 || w.Body.String() != "original") || !online && w.Code != 404 {
				t.Errorf("online=%v %s: %d %q", online, route, w.Code, w.Body)
			}
		}
		w := get("/partials/event/drive")
		if w.Code != 200 || strings.Contains(w.Body.String(), "Play clip") != online || strings.Contains(w.Body.String(), "event-snapshot") != online {
			t.Errorf("online=%v: stale event detail (HTTP %d)", online, w.Code)
		}
		w = get("/api/events/drive")
		var got camera.Event
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.ID != ev.ID || got.ClipAvailable != online || got.SnapshotAvailable != online {
			t.Errorf("online=%v event %q: clip %v snapshot %v err %v", online, got.ID, got.ClipAvailable, got.SnapshotAvailable, err)
		}
	}
	write("original")
	check(true)
	if err := os.Rename(root, root+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	write("unrelated")
	check(false)
	if err := os.Rename(root, root+".other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root+".saved", root); err != nil {
		t.Fatal(err)
	}
	check(true)
}

func TestEventMediaDuringSeparateSnapshotOutage(t *testing.T) {
	checkSnapshotOutage(t, false)
}

func TestEventMediaDuringNestedSnapshotOutage(t *testing.T) {
	checkSnapshotOutage(t, true)
}

func checkSnapshotOutage(t *testing.T, nested bool) {
	s, db := newTestServer(t)
	root := s.recorder.Path()
	dir := filepath.Join(t.TempDir(), "primary")
	if nested {
		dir = filepath.Join(root, "snapshots")
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	s.recorder = recording.New(config.RecordingConfig{Path: root}, config.EventConfig{}, nil, db, nil, dir, "", nil)
	s.snapshotPath = dir
	ev := camera.Event{ID: "separate", CameraName: "front", Timestamp: time.Now(), Label: "person",
		ClipPath: filepath.Join(root, "clip.mp4"), ClipAvailable: true, SnapshotPath: filepath.Join(dir, "snap.jpg"), SnapshotAvailable: true}
	if err := db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{ev.SnapshotPath, ev.ClipPath} {
		if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	check := func(online bool) {
		t.Helper()
		var got camera.Event
		if err := json.Unmarshal(get("/api/events/separate").Body.Bytes(), &got); err != nil || !got.ClipAvailable || got.SnapshotAvailable != online {
			t.Errorf("online=%v: snapshot %v, clip %v, error %v", online, got.SnapshotAvailable, got.ClipAvailable, err)
		}
		media := get("/api/events/separate/snapshot?raw=1")
		if online && (media.Code != 200 || media.Body.String() != "original") || !online && media.Code != 404 {
			t.Errorf("online=%v snapshot HTTP %d", online, media.Code)
		}
		body := get("/partials/event/separate").Body.String()
		if !strings.Contains(body, "Play clip") || strings.Contains(body, "Recording drive unavailable") || strings.Contains(body, "Snapshot drive unavailable") == online || strings.Contains(body, "/api/cameras/front/snapshot") {
			t.Errorf("online=%v: incorrect event detail", online)
		}
		if got := get("/api/storage").Code; online && got != 200 || !online && got != 500 {
			t.Errorf("online=%v: storage HTTP %d", online, got)
		}
	}
	check(true)
	if err := os.Rename(dir, dir+".saved"); err != nil {
		t.Fatal(err)
	}
	check(false)
	if nested {
		if err := os.Rename(dir+".saved", dir); err != nil {
			t.Fatal(err)
		}
		check(true)
		return
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ev.SnapshotPath, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	check(false)
	s.faceRecognizer = &detect.FaceRecognizer{}
	w := httptest.NewRecorder()
	s.BackfillFaces(w, httptest.NewRequest(http.MethodPost, "/", nil))
	if w.Code != 500 {
		t.Errorf("backfill reported HTTP %d on replacement", w.Code)
	}
	if err := os.Rename(dir, dir+".other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+".saved", dir); err != nil {
		t.Fatal(err)
	}
	check(true)
}
