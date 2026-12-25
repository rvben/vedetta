package api

import (
	"net/http"
	"testing"

	"github.com/rvben/vedetta/internal/config"
)

// A setting shared through a YAML anchor must survive the camera that names it.
func TestCameraEditKeepsSharedYAMLSettings(t *testing.T) {
	const shared = `cameras:
  - name: porch
    url: rtsp://192.0.2.10/s
    detect: &small {width: 320, height: 240, fps: 3}
  - name: garden
    url: rtsp://192.0.2.11/s
    detect: *small
  - name: nursery
    url: rtsp://192.0.2.12/s
    detect:
      <<: *small
      fps: 7
`
	for _, tc := range []struct{ name, method, body string }{
		{"save", http.MethodPut, `{"original_name":"porch","name":"porch","url":"rtsp://192.0.2.10/s","enabled":true}`},
		{"remove", http.MethodDelete, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, path := serverForConfig(t, shared)
			if w := editCamera(srv, tc.method, "/api/cameras/manage/0?name=porch", tc.body); w.Code != http.StatusOK {
				t.Fatalf("answered %d %s", w.Code, w.Body)
			}
			cfg, err := config.Load(path)
			if err != nil {
				t.Fatalf("the recorder cannot start from the saved file: %v", err)
			}
			garden, nursery := cfg.Cameras[len(cfg.Cameras)-2], cfg.Cameras[len(cfg.Cameras)-1]
			if garden.Detect.Width != 320 || nursery.Detect.Width != 320 || nursery.Detect.FPS != 7 {
				t.Errorf("garden %+v, nursery %+v", garden.Detect, nursery.Detect)
			}
		})
	}
}
