package api

import (
	"net/http"
	"testing"

	"github.com/rvben/vedetta/internal/config"
)

func TestAddedCameraKeepsItsSettings(t *testing.T) {
	for _, cameras := range []string{threeCameras, "cameras:\n", "cameras: []\n", ""} {
		srv, path := serverForConfig(t, cameras)
		w := editCamera(srv, http.MethodPost, "/api/cameras/manage", `{"name":"attic","url":"rtsp://192.0.2.13/s","enabled":false,
			"detect":{"width":1280,"height":720,"fps":10,"enabled":false},"record":{"width":2560,"height":1440,"fps":20}}`)
		if w.Code != http.StatusOK {
			t.Fatalf("%q: add: %d %s", cameras, w.Code, w.Body)
		}
		cfg, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(cfg.Cameras) == 0 || cfg.Cameras[len(cfg.Cameras)-1].Name != "attic" {
			t.Errorf("%q: camera was reported saved and is not in the file", cameras)
			continue
		}
		cam := cfg.Cameras[len(cfg.Cameras)-1]
		if cam.IsEnabled() || cam.DetectEnabled() || cam.Detect.Width != 1280 || cam.Detect.FPS != 10 || cam.Record.Height != 1440 {
			t.Errorf("%q: saved as enabled=%v detect=%+v record=%+v", cameras, cam.IsEnabled(), cam.Detect, cam.Record)
		}
	}
}

// A program that adds a camera without saying so gets the default: switched on.
func TestAddedCameraIsOnUnlessToldOtherwise(t *testing.T) {
	srv, path := serverForConfig(t, threeCameras)
	if w := editCamera(srv, http.MethodPost, "/api/cameras/manage", `{"name":"attic","url":"rtsp://192.0.2.13/s"}`); w.Code != http.StatusOK {
		t.Fatalf("add: %d %s", w.Code, w.Body)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cam := cfg.Cameras[len(cfg.Cameras)-1]; cam.Name != "attic" || !cam.IsEnabled() {
		t.Errorf("saved %q, enabled=%v", cam.Name, cam.IsEnabled())
	}
}
