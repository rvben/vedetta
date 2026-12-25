package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rvben/vedetta/internal/config"
)

func newTestServerWithCameras(t *testing.T) (*Server, string) {
	t.Helper()
	srv, _ := newTestServer(t)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yml")
	os.WriteFile(cfgPath, []byte("auth:\n  users:\n    - username: admin\n      password_hash: \"$2a$10$7EqJtq98hPqEX7fNZaFWoOHi8V6I5WJFlQ7Y7S6d6n9zQ0jD4S3yu\"\napi:\n  host: 0.0.0.0\n  port: 5050\n  exposure: lan\n"), 0644)
	srv.SetConfigPath(cfgPath)

	enabled := true
	srv.cameraConfigs = []config.CameraConfig{
		{Name: "front", URL: "rtsp://front", Enabled: &enabled},
		{Name: "back", URL: "rtsp://back", Enabled: &enabled},
	}
	for _, cam := range srv.cameraConfigs {
		config.AppendCamera(cfgPath, cam, "")
	}

	return srv, cfgPath
}

func TestListCamerasManage(t *testing.T) {
	srv, _ := newTestServerWithCameras(t)

	req := httptest.NewRequest(http.MethodGet, "/api/cameras/manage", nil)
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var body map[string]any
	json.NewDecoder(w.Body).Decode(&body)
	cameras := body["cameras"].([]any)
	if len(cameras) != 2 {
		t.Fatalf("expected 2 cameras, got %d", len(cameras))
	}
	if body["restart_required"] != false {
		t.Error("expected restart_required=false initially")
	}
}

// The management list must never ship RTSP credentials to the browser: it
// returns the credential-stripped URL plus a has_credentials flag so the UI
// can show that a secret exists without exposing it.
func TestListCamerasManage_StripsCredentials(t *testing.T) {
	srv, _ := newTestServerWithCameras(t)
	enabled := true
	srv.cameraConfigs = []config.CameraConfig{
		{Name: "front", URL: "rtsp://admin:s3cret@front.lan/stream1", RecordURL: "rtsp://admin:s3cret@front.lan/stream0", Enabled: &enabled},
		{Name: "plain", URL: "rtsp://plain.lan/stream1", Enabled: &enabled},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/cameras/manage", nil)
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if bytes.Contains(w.Body.Bytes(), []byte("s3cret")) {
		t.Fatalf("response leaked credentials: %s", w.Body.String())
	}

	var body struct {
		Cameras []struct {
			Name           string `json:"name"`
			URL            string `json:"url"`
			RecordURL      string `json:"record_url"`
			HasCredentials bool   `json:"has_credentials"`
		} `json:"cameras"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Cameras[0].URL != "rtsp://front.lan/stream1" {
		t.Errorf("url not stripped: %q", body.Cameras[0].URL)
	}
	if body.Cameras[0].RecordURL != "rtsp://front.lan/stream0" {
		t.Errorf("record_url not stripped: %q", body.Cameras[0].RecordURL)
	}
	if !body.Cameras[0].HasCredentials {
		t.Error("expected has_credentials=true for camera with userinfo")
	}
	if body.Cameras[1].HasCredentials {
		t.Error("expected has_credentials=false for camera without userinfo")
	}
}

// When the UI saves the credential-stripped URL unchanged, the server must
// re-attach the stored credentials so editing other fields does not silently
// wipe the camera's secret.
func TestUpdateCameraManage_PreservesStrippedCredentials(t *testing.T) {
	srv, _ := newTestServerWithCameras(t)
	enabled := true
	srv.cameraConfigs[0] = config.CameraConfig{
		Name: "front", URL: "rtsp://admin:s3cret@front.lan/stream1", Enabled: &enabled,
	}

	// UI sends back the stripped URL (no userinfo).
	payload := `{"name":"front","url":"rtsp://front.lan/stream1","enabled":true,"detect":{"width":640,"height":480,"fps":5},"record":{"width":1920,"height":1080,"fps":15}}`
	req := httptest.NewRequest(http.MethodPut, "/api/cameras/manage/0", bytes.NewBufferString(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if srv.cameraConfigs[0].URL != "rtsp://admin:s3cret@front.lan/stream1" {
		t.Fatalf("credentials not preserved on update: %q", srv.cameraConfigs[0].URL)
	}
}

// When the operator types a URL with fresh userinfo, the new credentials win.
func TestUpdateCameraManage_AcceptsNewCredentials(t *testing.T) {
	srv, _ := newTestServerWithCameras(t)
	enabled := true
	srv.cameraConfigs[0] = config.CameraConfig{
		Name: "front", URL: "rtsp://admin:s3cret@front.lan/stream1", Enabled: &enabled,
	}

	payload := `{"name":"front","url":"rtsp://newuser:newpass@front.lan/stream1","enabled":true,"detect":{"width":640,"height":480,"fps":5},"record":{"width":1920,"height":1080,"fps":15}}`
	req := httptest.NewRequest(http.MethodPut, "/api/cameras/manage/0", bytes.NewBufferString(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if srv.cameraConfigs[0].URL != "rtsp://newuser:newpass@front.lan/stream1" {
		t.Fatalf("new credentials not applied: %q", srv.cameraConfigs[0].URL)
	}
}

// A stored password belongs to the address it was entered for. An edit that
// points either stream somewhere else without credentials of its own is refused
// as a whole: nothing changes in memory or in config.yml, and the answer names
// the field without repeating the secret.
func TestUpdateCameraManage_RefusesToSendStoredCredentialsElsewhere(t *testing.T) {
	const mainURL = "rtsp://admin:s3cret@front.lan/stream1"
	const recordURL = "rtsp://admin:s3cret@front.lan/stream0"
	const refused = http.StatusBadRequest
	tests := []struct {
		name, url, recordURL string
		status               int
		field                string
		wantURL, wantRecord  string
	}{
		{name: "both streams elsewhere", url: "rtsp://192.0.2.66/stream1", recordURL: "rtsp://192.0.2.66/stream0", status: refused, field: "RTSP URL"},
		{name: "only the record stream elsewhere", url: "rtsp://front.lan/stream1", recordURL: "rtsp://192.0.2.66/stream0", status: refused, field: "Record URL"},
		{name: "other port on the same host", url: "rtsp://front.lan:8554/stream1", recordURL: "rtsp://front.lan/stream0", status: refused, field: "RTSP URL"},
		{name: "new credentials for one stream only", url: "rtsp://u:p@192.0.2.66/stream1", recordURL: "rtsp://192.0.2.66/stream0", status: refused, field: "Record URL"},
		{name: "new credentials for both", url: "rtsp://u:p@192.0.2.66/stream1", recordURL: "rtsp://u:p@192.0.2.66/stream0", status: http.StatusOK,
			wantURL: "rtsp://u:p@192.0.2.66/stream1", wantRecord: "rtsp://u:p@192.0.2.66/stream0"},
		{name: "camera without a password", url: "rtsp://@192.0.2.66/stream1", recordURL: "", status: http.StatusOK,
			wantURL: "rtsp://192.0.2.66/stream1", wantRecord: ""},
		{name: "same address, other paths", url: "rtsp://front.lan/a", recordURL: "rtsp://front.lan:554/b", status: http.StatusOK,
			wantURL: "rtsp://admin:s3cret@front.lan/a", wantRecord: "rtsp://admin:s3cret@front.lan:554/b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, cfgPath := newTestServerWithCameras(t)
			enabled := true
			stored := config.CameraConfig{Name: "front", URL: mainURL, RecordURL: recordURL, Enabled: &enabled}
			srv.cameraConfigs[0] = stored
			if err := config.UpdateCamera(cfgPath, 0, "front", stored); err != nil {
				t.Fatalf("seeding config: %v", err)
			}
			before, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}

			payload, err := json.Marshal(map[string]any{"name": "renamed", "url": tt.url, "record_url": tt.recordURL, "enabled": true})
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			srv.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/cameras/manage/0", bytes.NewReader(payload)))
			if w.Code != tt.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tt.status, w.Body.String())
			}

			after, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if tt.status != http.StatusOK {
				var body struct {
					Error string `json:"error"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
					t.Fatalf("decode: %v", err)
				}
				if !strings.Contains(body.Error, tt.field) {
					t.Errorf("error %q does not name the field %q", body.Error, tt.field)
				}
				if strings.Contains(body.Error, "s3cret") {
					t.Errorf("error repeats the stored password: %q", body.Error)
				}
				if !bytes.Equal(before, after) {
					t.Errorf("a refused edit changed config.yml:\n%s", after)
				}
				if got := srv.cameraConfigs[0]; got.Name != "front" || got.URL != mainURL || got.RecordURL != recordURL {
					t.Errorf("a refused edit changed the loaded camera: %+v", got)
				}
				if srv.restartRequired {
					t.Error("a refused edit asks for a restart")
				}
				return
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				t.Fatalf("reloading written config: %v", err)
			}
			if got := cfg.Cameras[0]; got.URL != tt.wantURL || got.RecordURL != tt.wantRecord {
				t.Errorf("written urls = (%q, %q), want (%q, %q)", got.URL, got.RecordURL, tt.wantURL, tt.wantRecord)
			}
		})
	}
}

// The edit form exposes six fields; CameraConfig has eleven. UpdateCamera
// replaces the camera's entire YAML entry, so a handler that rebuilds the
// config from the request alone silently erases the rest. This asserts against
// the file on disk rather than the in-memory slice, because config.yml is what
// survives the restart the handler asks for.
func TestUpdateCameraManage_PreservesFieldsTheFormDoesNotEdit(t *testing.T) {
	srv, cfgPath := newTestServerWithCameras(t)
	enabled := true
	retain := 21
	stored := config.CameraConfig{
		Name:          "front",
		URL:           "rtsp://admin:s3cret@front.lan/stream1",
		RTSPTransport: "udp",
		Enabled:       &enabled,
		OnDemand:      true,
		RetainDays:    &retain,
		Doorbell:      config.DoorbellConfig{Enabled: true, WebhookURL: "http://hooks.invalid/ring"},
		Zones:         []config.Zone{{Name: "driveway", Points: [][]float64{{0, 0}, {1, 0}, {1, 1}}}},
	}
	srv.cameraConfigs[0] = stored
	if err := config.UpdateCamera(cfgPath, 0, "front", stored); err != nil {
		t.Fatalf("seeding config: %v", err)
	}

	payload := `{"name":"front","url":"rtsp://front.lan/stream1","enabled":true,"detect":{"width":640,"height":360,"fps":5},"record":{"width":1920,"height":1080,"fps":15}}`
	req := httptest.NewRequest(http.MethodPut, "/api/cameras/manage/0", bytes.NewBufferString(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reloading written config: %v", err)
	}
	var got *config.CameraConfig
	for i := range cfg.Cameras {
		if cfg.Cameras[i].Name == "front" {
			got = &cfg.Cameras[i]
		}
	}
	if got == nil {
		t.Fatal("camera front missing from written config")
	}

	if !got.OnDemand {
		t.Error("on_demand dropped: the battery camera would alarm on every sleep")
	}
	if got.RTSPTransport != "udp" {
		t.Errorf("rtsp_transport = %q, want udp", got.RTSPTransport)
	}
	if !got.Doorbell.Enabled || got.Doorbell.WebhookURL != "http://hooks.invalid/ring" {
		t.Errorf("doorbell dropped: %+v", got.Doorbell)
	}
	if got.RetainDays == nil || *got.RetainDays != 21 {
		t.Errorf("retain_days dropped: %v", got.RetainDays)
	}
	if len(got.Zones) != 1 || got.Zones[0].Name != "driveway" {
		t.Errorf("zones dropped: %+v", got.Zones)
	}

	// The edited fields must still take effect, or "preserve everything" would
	// pass by ignoring the request entirely.
	if got.Detect.Width != 640 || got.Detect.Height != 360 {
		t.Errorf("detect not applied: %+v", got.Detect)
	}
	if got.URL != "rtsp://admin:s3cret@front.lan/stream1" {
		t.Errorf("url = %q, want the stored credentials re-attached", got.URL)
	}
}

func TestAddCameraManage(t *testing.T) {
	srv, _ := newTestServerWithCameras(t)

	payload := `{"name":"garage","url":"rtsp://garage","enabled":true,"detect":{"width":640,"height":480,"fps":5},"record":{"width":1920,"height":1080,"fps":15}}`
	req := httptest.NewRequest(http.MethodPost, "/api/cameras/manage", bytes.NewBufferString(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if len(srv.cameraConfigs) != 3 {
		t.Fatalf("expected 3 cameras, got %d", len(srv.cameraConfigs))
	}
	if !srv.restartRequired {
		t.Error("expected restartRequired=true after add")
	}
}

func TestUpdateCameraManage(t *testing.T) {
	srv, _ := newTestServerWithCameras(t)

	payload := `{"name":"front_updated","url":"rtsp://front-new","enabled":true,"detect":{"width":640,"height":480,"fps":5},"record":{"width":1920,"height":1080,"fps":15}}`
	req := httptest.NewRequest(http.MethodPut, "/api/cameras/manage/0", bytes.NewBufferString(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if srv.cameraConfigs[0].Name != "front_updated" {
		t.Errorf("expected front_updated, got %s", srv.cameraConfigs[0].Name)
	}
}

func TestRemoveCameraManage(t *testing.T) {
	srv, _ := newTestServerWithCameras(t)

	req := httptest.NewRequest(http.MethodDelete, "/api/cameras/manage/0", nil)
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if len(srv.cameraConfigs) != 1 {
		t.Fatalf("expected 1 camera, got %d", len(srv.cameraConfigs))
	}
	if srv.cameraConfigs[0].Name != "back" {
		t.Errorf("expected back, got %s", srv.cameraConfigs[0].Name)
	}
}

func TestRemoveCameraManage_InvalidIndex(t *testing.T) {
	srv, _ := newTestServerWithCameras(t)

	req := httptest.NewRequest(http.MethodDelete, "/api/cameras/manage/99", nil)
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestAddCameraManage_InvalidJSON(t *testing.T) {
	srv, _ := newTestServerWithCameras(t)

	req := httptest.NewRequest(http.MethodPost, "/api/cameras/manage", bytes.NewBufferString("not json"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestAddCameraManage_MissingURL(t *testing.T) {
	srv, _ := newTestServerWithCameras(t)

	payload := `{"name":"test","url":"","enabled":true}`
	req := httptest.NewRequest(http.MethodPost, "/api/cameras/manage", bytes.NewBufferString(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestCrySettingsPersistValidateAndPreserveUneditedFields(t *testing.T) {
	s, path := newTestServerWithCameras(t)
	// Recognition provisioning remains explicit: settings cannot enable a camera without a pinned model.
	body := `{"name":"front","url":"rtsp://front","enabled":true,"cry":{"enabled":true,"alerts":true,"threshold":0.3,"cooldown_seconds":120}}`
	request := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/cameras/manage/0", bytes.NewBufferString(body)))
		return w
	}
	before, _ := os.ReadFile(path)
	if w := request(body); w.Code != 400 {
		t.Fatalf("enabled unprovisioned recognition: %d %s", w.Code, w.Body.String())
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("invalid settings changed config")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("\ncry:\n  model_path: /tmp/model/manifest.json\n  model_sha256: \"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\"\n")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if w := request(body); w.Code != 200 {
		t.Fatalf("valid settings: %d %s", w.Code, w.Body.String())
	}
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c := loaded.Cameras[0].Cry; !c.Enabled || !c.Alerts || c.Threshold != .3 || c.CooldownSeconds != 120 {
		t.Fatalf("lost settings: %+v", c)
	}
	for _, cry := range []string{`{"enabled":false,"alerts":true}`, `{"enabled":true,"threshold":1.1}`, `{"enabled":true,"cooldown_seconds":-1}`} {
		invalid := `{"name":"front","url":"rtsp://front","enabled":true,"cry":` + cry + `}`
		if w := request(invalid); w.Code != 400 {
			t.Fatalf("accepted invalid cry settings: %s %d", cry, w.Code)
		}
	}
	// Older clients must not wipe settings they do not send.
	if w := request(`{"name":"front","url":"rtsp://front","enabled":true}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	loaded, err = config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Cameras[0].Cry.Threshold != .3 {
		t.Fatal("legacy edit dropped crying settings")
	}
	// An external edit must not make a stale form overwrite another camera.
	if err := config.RemoveCamera(path, 0, "front"); err != nil {
		t.Fatal(err)
	}
	before, _ = os.ReadFile(path)
	if w := request(body); w.Code != http.StatusConflict {
		t.Fatalf("stale camera edit: %d %s", w.Code, w.Body.String())
	}
	after, _ = os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("stale form changed config")
	}
}
