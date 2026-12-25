package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/rvben/vedetta/internal/config"
)

// serverForConfig starts from a config file the way startup does.
func serverForConfig(t *testing.T, cameras string) (*Server, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte("auth:\n  users: [{username: admin, password_hash: unused}]\n"+cameras), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := newTestServer(t)
	srv.SetConfigPath(path)
	srv.cameraConfigs = cfg.Cameras
	return srv, path
}

func editCamera(srv *Server, method, target, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
	return w
}

func cameraNames(cameras []config.CameraConfig) string {
	names := make([]string, len(cameras))
	for i, c := range cameras {
		names[i] = c.Name
	}
	return strings.Join(names, " ")
}

const threeCameras = `cameras:
  - {name: porch, url: 'rtsp://u:porch-secret@192.0.2.10/s'}
  - {name: garden, url: 'rtsp://u:garden-secret@192.0.2.11/s'}
  - {name: nursery, url: 'rtsp://u:nursery-secret@192.0.2.12/s'}
`

// A settings page stays open while another tab removes a camera. The list
// shifts, and what the page then sends must not land on the next camera: that
// one would be removed, or lose its address and lend its password to another.
func TestCameraEditFromAStalePageChangesNothing(t *testing.T) {
	for _, tc := range []struct{ name, method, target, body string }{
		{"save", http.MethodPut, "/api/cameras/manage/1", `{"original_name":"garden","name":"garden","url":"rtsp://192.0.2.11/s","enabled":true}`},
		{"remove", http.MethodDelete, "/api/cameras/manage/1?name=garden", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, path := serverForConfig(t, threeCameras)
			if w := editCamera(srv, http.MethodDelete, "/api/cameras/manage/1?name=garden", ""); w.Code != http.StatusOK {
				t.Fatalf("first removal: %d %s", w.Code, w.Body)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if w := editCamera(srv, tc.method, tc.target, tc.body); w.Code != http.StatusConflict {
				t.Errorf("stale %s answered %d %s, want 409", tc.name, w.Code, w.Body)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Errorf("stale %s changed the configuration:\n%s", tc.name, after)
			}
		})
	}
}

// Another program can reorder the file while the server runs.
func TestCameraEditChecksTheFileItChanges(t *testing.T) {
	srv, path := serverForConfig(t, threeCameras)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(data), "\n")
	lines[3], lines[4] = lines[4], lines[3]
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := editCamera(srv, http.MethodDelete, "/api/cameras/manage/0", ""); w.Code != http.StatusConflict {
		t.Errorf("answered %d %s, want 409", w.Code, w.Body)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cameraNames(cfg.Cameras); got != "garden porch nursery" {
		t.Errorf("cameras %q, want all three", got)
	}
}

// The recorder keeps reading the list it started with, so an edit must not
// move entries in it.
func TestCameraEditLeavesTheRunningListAlone(t *testing.T) {
	srv, _ := serverForConfig(t, threeCameras)
	running := srv.cameraConfigs
	if w := editCamera(srv, http.MethodDelete, "/api/cameras/manage/0?name=porch", ""); w.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if got := cameraNames(running); got != "porch garden nursery" {
		t.Errorf("running list became %q", got)
	}
}

func TestCameraEditsAndReadsRunTogether(t *testing.T) {
	srv, _ := serverForConfig(t, threeCameras)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			editCamera(srv, http.MethodPut, "/api/cameras/manage/1", `{"original_name":"garden","name":"garden","url":"rtsp://192.0.2.11/s","enabled":true}`)
		})
		wg.Go(func() {
			editCamera(srv, http.MethodGet, "/api/cameras/manage", "")
			editCamera(srv, http.MethodGet, "/api/streaming/capabilities", "")
		})
	}
	wg.Wait()
}
