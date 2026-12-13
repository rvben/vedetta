package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/storage"
)

func TestObjectCropRegenerationStopsOnUnavailableDestination(t *testing.T) {
	fixture := newRecognitionEventFixture(t, "crop-source")
	srv := fixture.server
	for i := range 3 {
		_, err := srv.db.SaveObjectSighting(storage.ObjectSighting{
			ObjectID: fixture.bestID, EventID: fixture.event.ID, Camera: fixture.event.CameraName,
			Similarity: 0.9, Timestamp: fixture.event.Timestamp.Add(time.Duration(i) * time.Second),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	root := srv.recorder.Path()
	if err := os.Rename(root, root+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	logs := captureLogs(t)
	get := func() int {
		w := httptest.NewRecorder()
		srv.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/objects/%d/crop", fixture.bestID), nil))
		return w.Code
	}
	if code := get(); code != http.StatusNotFound {
		t.Fatalf("offline crop returned %d", code)
	}
	if n := strings.Count(logs.String(), "save identification crop"); n != 1 {
		t.Errorf("one request logged %d failed saves, want one", n)
	}
	if err := os.Rename(root, root+".other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root+".saved", root); err != nil {
		t.Fatal(err)
	}
	if code := get(); code != http.StatusOK {
		t.Errorf("crop after remount returned %d", code)
	}
}

func TestObjectThumbnailDuringRecordingDriveSwap(t *testing.T) {
	fixture := newRecognitionEventFixture(t, "crop-source")
	srv := fixture.server
	root := srv.recorder.Path()
	snapshots := filepath.Join(root, "snapshots")
	srv.objectEmbedder = &detect.ObjectEmbedder{}
	url := fmt.Sprintf("/api/objects/%d/thumbnail", fixture.bestID)
	set := func(want int) {
		t.Helper()
		w := httptest.NewRecorder()
		srv.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, url, strings.NewReader(`{"event_id":"crop-source"}`)))
		if w.Code != want {
			t.Errorf("thumbnail: got %d %s, want %d", w.Code, w.Body, want)
		}
	}
	read := func() string {
		t.Helper()
		obj, err := srv.db.GetKnownObject(fixture.bestID)
		if err != nil || obj == nil {
			t.Fatalf("read object: %v, %v", obj, err)
		}
		return obj.CropPath
	}
	set(http.StatusOK)
	refPath := read()
	refID, err := srv.db.SaveObjectReference(storage.ObjectReference{ObjectID: fixture.bestID, CropPath: refPath, Embedding: []byte{1}})
	if err != nil {
		t.Fatal(err)
	}
	selectRef := func(want int) {
		t.Helper()
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"reference_id":%d}`, refID)
		srv.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, url, strings.NewReader(body)))
		if w.Code != want {
			t.Errorf("reference thumbnail: got %d %s, want %d", w.Code, w.Body, want)
		}
	}
	set(http.StatusOK)
	original := read()
	if err := os.Rename(root, root+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	set(http.StatusInternalServerError)
	if path := read(); path != original {
		t.Errorf("changed thumbnail from %q to %q", original, path)
	}
	if _, err := os.Stat(snapshots); !os.IsNotExist(err) {
		t.Errorf("wrote to replacement drive: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(refPath), 0755); err != nil {
		t.Fatal(err)
	}
	writeRecognitionTestSnapshot(t, refPath)
	selectRef(http.StatusNotFound)
	if path := read(); path != original {
		t.Errorf("selected a reference on the replacement drive: %q", path)
	}
	if err := os.Rename(root, root+".other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root+".saved", root); err != nil {
		t.Fatal(err)
	}
	selectRef(http.StatusOK)
	if read() != refPath {
		t.Error("could not select the original reference after drive recovery")
	}
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/objects/%d/crop", fixture.bestID), nil))
	if _, err := jpeg.Decode(w.Body); w.Code != http.StatusOK || err != nil {
		t.Errorf("read new crop: %d, %v", w.Code, err)
	}
}

// stubObjectEmbedder satisfies the api.objectEmbedder interface without
// loading the real OSNet model. The recorded box lets tests assert
// the handler forwarded the correct pixel-space box to the embedder.
type stubObjectEmbedder struct {
	mu       sync.Mutex
	embedded [4]int
	embedRes []float32
	embedErr error
}

func (s *stubObjectEmbedder) Embed(_ *image.RGBA, box [4]int) ([]float32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.embedded = box
	if s.embedErr != nil {
		return nil, s.embedErr
	}
	if s.embedRes != nil {
		return s.embedRes, nil
	}
	return []float32{0.1, 0.2, 0.3}, nil
}

// postCreateObjectFromCameraTrack drives the endpoint through the registered
// mux so we exercise routing + handler together.
func postCreateObjectFromCameraTrack(t *testing.T, srv *Server, cameraName, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/cameras/"+cameraName+"/objects", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)
	return w
}

func TestCreateObjectFromCameraTrack_InvalidJSON(t *testing.T) {
	srv, _ := newTestServer(t)

	w := postCreateObjectFromCameraTrack(t, srv, "any", "not json")

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "invalid JSON") {
		t.Errorf("expected invalid JSON error, got %s", w.Body.String())
	}
}

func TestCreateObjectFromCameraTrack_EmptyName(t *testing.T) {
	srv, _ := newTestServer(t)

	body, _ := json.Marshal(map[string]any{
		"track_id": 7,
		"label":    "car",
		"name":     "   ",
		"x1":       0.1, "y1": 0.1, "x2": 0.5, "y2": 0.5,
	})
	w := postCreateObjectFromCameraTrack(t, srv, "any", string(body))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateObjectFromCameraTrack_MissingLabel(t *testing.T) {
	srv, _ := newTestServer(t)

	body, _ := json.Marshal(map[string]any{
		"track_id": 7,
		"label":    "",
		"name":     "Renault Trafic",
		"x1":       0.1, "y1": 0.1, "x2": 0.5, "y2": 0.5,
	})
	w := postCreateObjectFromCameraTrack(t, srv, "any", string(body))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "label is required") {
		t.Errorf("expected label-required error, got %s", w.Body.String())
	}
}

func TestCreateObjectFromCameraTrack_InvalidBox(t *testing.T) {
	srv, _ := newTestServer(t)

	cases := []struct {
		name           string
		x1, y1, x2, y2 float64
	}{
		{"negative_x1", -0.1, 0.1, 0.5, 0.5},
		{"y2_over_one", 0.1, 0.1, 0.5, 1.5},
		{"inverted_x", 0.5, 0.1, 0.4, 0.5},
		{"inverted_y", 0.1, 0.5, 0.5, 0.4},
		{"degenerate", 0.3, 0.3, 0.3, 0.3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{
				"track_id": 7,
				"label":    "car",
				"name":     "Renault Trafic",
				"x1":       tc.x1, "y1": tc.y1, "x2": tc.x2, "y2": tc.y2,
			})
			w := postCreateObjectFromCameraTrack(t, srv, "any", string(body))

			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), "invalid normalized box") {
				t.Errorf("expected invalid-box error, got %s", w.Body.String())
			}
		})
	}
}

func TestCreateObjectFromCameraTrack_HappyPath(t *testing.T) {
	srv, db := newTestServer(t)

	// Register a camera with a synthetic 320x240 frame so LiveFrame returns
	// a non-nil image without RTSP wiring.
	cam := camera.NewTestCamera("front")
	frame := image.NewRGBA(image.Rect(0, 0, 320, 240))
	for y := 0; y < 240; y++ {
		for x := 0; x < 320; x++ {
			frame.Set(x, y, color.RGBA{R: 100, G: 150, B: 200, A: 255})
		}
	}
	cam.SetTestFrame(frame)
	srv.cameras.RegisterForTest(cam)

	// Only the model is stubbed. The handler writes a real crop.
	stub := &stubObjectEmbedder{
		embedRes: []float32{0.5, 0.4, 0.3, 0.2, 0.1},
	}
	srv.objectEmbedder = stub
	// Block the rematch goroutine so the test stays deterministic.
	srv.objectRematchFn = func(int64) {}

	body, _ := json.Marshal(map[string]any{
		"track_id": 7,
		"label":    "car",
		"name":     "Renault Trafic",
		"x1":       0.10, "y1": 0.20, "x2": 0.50, "y2": 0.80,
	})
	w := postCreateObjectFromCameraTrack(t, srv, "front", string(body))

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var obj storage.KnownObject
	if err := json.Unmarshal(w.Body.Bytes(), &obj); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if obj.ID == 0 {
		t.Errorf("expected non-zero object id, got 0")
	}
	if obj.Name != "Renault Trafic" {
		t.Errorf("expected name=Renault Trafic, got %q", obj.Name)
	}
	if obj.Label != "car" {
		t.Errorf("expected label=car, got %q", obj.Label)
	}
	if filepath.Dir(obj.CropPath) != filepath.Join(srv.snapshotPath, "objects") || !strings.HasPrefix(filepath.Base(obj.CropPath), fmt.Sprintf("object_%d_", obj.ID)) {
		t.Fatalf("unexpected object crop location %q", obj.CropPath)
	}
	f, err := os.Open(obj.CropPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg, err := jpeg.DecodeConfig(f)
	if err != nil || cfg.Width != 128 || cfg.Height != 144 {
		t.Errorf("crop dimensions %dx%d, want 128x144: %v", cfg.Width, cfg.Height, err)
	}

	// Pixel-space box: 320*0.10..320*0.50, 240*0.20..240*0.80 = (32,48,160,192).
	if stub.embedded != [4]int{32, 48, 160, 192} {
		t.Errorf("expected embed box {32,48,160,192}, got %v", stub.embedded)
	}

	// DB should now hold the object plus a reference row.
	saved, err := db.GetKnownObject(obj.ID)
	if err != nil || saved == nil {
		t.Fatalf("expected saved object, got %v err=%v", saved, err)
	}
	if saved.CropPath != obj.CropPath {
		t.Errorf("expected DB crop path persisted, got %q", saved.CropPath)
	}
}

func TestCreateObjectFromCameraTrack_EmbedderUnavailable(t *testing.T) {
	srv, _ := newTestServer(t)
	cam := camera.NewTestCamera("front")
	srv.cameras.RegisterForTest(cam)

	body, _ := json.Marshal(map[string]any{
		"track_id": 7,
		"label":    "car",
		"name":     "Truck",
		"x1":       0.1, "y1": 0.1, "x2": 0.5, "y2": 0.5,
	})
	w := postCreateObjectFromCameraTrack(t, srv, "front", string(body))

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateObjectFromCameraTrack_NoLiveFrame(t *testing.T) {
	srv, _ := newTestServer(t)
	cam := camera.NewTestCamera("front") // no frame set
	srv.cameras.RegisterForTest(cam)
	srv.objectEmbedder = &stubObjectEmbedder{}

	body, _ := json.Marshal(map[string]any{
		"track_id": 7,
		"label":    "car",
		"name":     "Truck",
		"x1":       0.1, "y1": 0.1, "x2": 0.5, "y2": 0.5,
	})
	w := postCreateObjectFromCameraTrack(t, srv, "front", string(body))

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "no live frame") {
		t.Errorf("expected no-live-frame error, got %s", w.Body.String())
	}
}

func TestCreateObjectFromCameraTrack_CameraNotFound(t *testing.T) {
	srv, _ := newTestServer(t)

	body, _ := json.Marshal(map[string]any{
		"track_id": 7,
		"label":    "car",
		"name":     "Renault Trafic",
		"x1":       0.1, "y1": 0.1, "x2": 0.5, "y2": 0.5,
	})
	w := postCreateObjectFromCameraTrack(t, srv, "ghost_camera", string(body))

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "camera not found") {
		t.Errorf("expected camera-not-found error, got %s", w.Body.String())
	}
}
