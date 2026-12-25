package api

import (
	"fmt"
	"image"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/snapshot"
	"github.com/rvben/vedetta/internal/storage"
)

// A shared cache between Vedetta and the browser may keep anything marked
// public and hand it to someone who is not signed in.
func TestEventPicturesStayOutOfSharedCaches(t *testing.T) {
	srv, db := newTestServer(t)
	path := filepath.Join(srv.snapshotPath, "porch", "e1.jpg")
	if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 320, 240)), path, 85); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveEvent(camera.Event{ID: "e1", CameraName: "porch", Label: "person", Box: [4]int{10, 10, 200, 200},
		SnapshotPath: path, SnapshotAvailable: true, Timestamp: time.Now()}); err != nil {
		t.Fatal(err)
	}
	face, err := db.SaveFace(storage.Face{EventID: "e1", Camera: "porch", Timestamp: time.Now(), Embedding: []byte{1}, CropPath: path})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"/api/events/e1/snapshot", "/api/events/e1/snapshot?raw=true", "/api/events/e1/detection-crop", fmt.Sprintf("/api/faces/%d/crop", face)} {
		w := editCamera(srv, http.MethodGet, name, "")
		if w.Code != http.StatusOK {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		if got := w.Header().Get("Cache-Control"); strings.Contains(got, "public") || got == "" {
			t.Errorf("%s: Cache-Control %q", name, got)
		}
	}
}
