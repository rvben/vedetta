package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/rvben/vedetta/internal/config"
)

func (s *Server) ListCamerasManage(w http.ResponseWriter, _ *http.Request) {
	type cameraEntry struct {
		Cry            config.CryCameraConfig    `json:"cry"`
		Index          int                       `json:"index"`
		Name           string                    `json:"name"`
		URL            string                    `json:"url"`
		RecordURL      string                    `json:"record_url"`
		HasCredentials bool                      `json:"has_credentials"`
		Enabled        bool                      `json:"enabled"`
		Detect         config.DetectStreamConfig `json:"detect"`
		Record         config.StreamConfig       `json:"record"`
	}

	globalCry := config.CryConfig{Threshold: .2, CooldownSeconds: 60}
	if cfg, err := config.Load(s.configPath); err == nil {
		globalCry = cfg.Cry
	}
	cameras, restartRequired := s.configuredCameras()
	entries := make([]cameraEntry, len(cameras))
	for i, cam := range cameras {
		// Never ship RTSP credentials to the browser. Return the
		// credential-stripped URLs plus a flag so the UI can show that a
		// secret exists; the server re-attaches it on save.
		cleanURL, urlHasCred := config.StripURLCredentials(cam.URL)
		cleanRecordURL, recordHasCred := config.StripURLCredentials(cam.RecordURL)
		entries[i] = cameraEntry{
			Cry:            cam.Cry.Effective(globalCry),
			Index:          i,
			Name:           cam.Name,
			URL:            cleanURL,
			RecordURL:      cleanRecordURL,
			HasCredentials: urlHasCred || recordHasCred,
			Enabled:        cam.IsEnabled(),
			Detect:         cam.Detect,
			Record:         cam.Record,
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"cameras":          entries,
		"restart_required": restartRequired,
	})
}

// configuredCameras returns the cameras as config.yml holds them and whether a
// restart is needed to apply them. The slice is replaced on every edit and
// never written to, so callers can read it without a lock.
func (s *Server) configuredCameras() ([]config.CameraConfig, bool) {
	s.cameraConfigMu.RLock()
	defer s.cameraConfigMu.RUnlock()
	return s.cameraConfigs, s.restartRequired
}

// saveConfiguredCameras publishes an edit after it reached config.yml. The
// caller holds cameraEditMu.
func (s *Server) saveConfiguredCameras(cameras []config.CameraConfig) {
	s.cameraConfigMu.Lock()
	defer s.cameraConfigMu.Unlock()
	s.cameraConfigs = cameras
	s.restartRequired = true
}

// writeCameraEditError answers an edit that config.yml did not take.
func writeCameraEditError(w http.ResponseWriter, err error, action string) {
	if errors.Is(err, config.ErrDuplicateCameraName) || errors.Is(err, config.ErrCameraChanged) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	slog.Error("failed to "+action, "error", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to " + action})
}

func (s *Server) AddCameraManage(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	defer r.Body.Close()

	var req struct {
		Name      string                    `json:"name"`
		URL       string                    `json:"url"`
		RecordURL string                    `json:"record_url"`
		Enabled   bool                      `json:"enabled"`
		Detect    config.DetectStreamConfig `json:"detect"`
		Record    config.StreamConfig       `json:"record"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}

	name := config.SanitizeCameraName(req.Name)
	if err := config.ValidateCameraName(name); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid camera name: " + err.Error()})
		return
	}
	if req.URL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "url is required"})
		return
	}

	cam := config.CameraConfig{
		Name:      name,
		URL:       req.URL,
		RecordURL: req.RecordURL,
		Enabled:   &req.Enabled,
		Detect:    req.Detect,
		Record:    req.Record,
	}

	s.cameraEditMu.Lock()
	defer s.cameraEditMu.Unlock()
	cameras, _ := s.configuredCameras()
	if err := config.AppendCamera(s.configPath, cam, ""); err != nil {
		writeCameraEditError(w, err, "save camera")
		return
	}
	s.saveConfiguredCameras(append(slices.Clone(cameras), cam))

	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "restart_required": true})
}

func (s *Server) UpdateCameraManage(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	defer r.Body.Close()

	var req struct {
		// OriginalName is the camera the form was opened for. The list can
		// have shifted since, and the index then points at another camera.
		OriginalName string `json:"original_name"`

		Cry       *config.CryCameraConfig   `json:"cry"`
		Name      string                    `json:"name"`
		URL       string                    `json:"url"`
		RecordURL string                    `json:"record_url"`
		Enabled   bool                      `json:"enabled"`
		Detect    config.DetectStreamConfig `json:"detect"`
		Record    config.StreamConfig       `json:"record"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}

	name := config.SanitizeCameraName(req.Name)
	if err := config.ValidateCameraName(name); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid camera name: " + err.Error()})
		return
	}
	if req.URL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "url is required"})
		return
	}

	s.cameraEditMu.Lock()
	defer s.cameraEditMu.Unlock()
	cameras, index, ok := s.cameraToEdit(w, r, req.OriginalName)
	if !ok {
		return
	}

	// Start from the stored config and overwrite only what this form edits.
	// UpdateCamera replaces the camera's whole YAML entry, so every field left
	// out here is erased from config.yml: renaming a battery camera would drop
	// on_demand and turn it back into one that alarms every time it sleeps,
	// and editing a doorbell would drop its doorbell block.
	//
	// The UI edits credential-stripped URLs. Re-attach the stored secret when
	// the operator left the userinfo blank and the address is still the one the
	// secret was entered for; a URL with fresh userinfo replaces the credentials
	// instead.
	existing := cameras[index]
	cam := existing
	cam.Name = name
	var err error
	if cam.URL, err = config.MergeURLCredentials(req.URL, existing.URL); err != nil {
		writeCredentialsRequired(w, "RTSP URL")
		return
	}
	if cam.RecordURL, err = config.MergeURLCredentials(req.RecordURL, existing.RecordURL); err != nil {
		writeCredentialsRequired(w, "Record URL")
		return
	}
	cam.Enabled = &req.Enabled
	cam.Detect = req.Detect
	cam.Record = req.Record
	if req.Cry != nil {
		cam.Cry = *req.Cry
		cfg, err := config.Load(s.configPath)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Could not read recognition configuration"})
			return
		}
		if index >= len(cfg.Cameras) || cfg.Cameras[index].Name != existing.Name {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "Camera configuration changed. Reload before saving."})
			return
		}
		cfg.Cameras[index] = cam
		if err := config.ValidateCrySettings(cfg, filepath.Dir(s.configPath)); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}

	if err := config.UpdateCamera(s.configPath, index, existing.Name, cam); err != nil {
		writeCameraEditError(w, err, "save camera")
		return
	}
	cameras = slices.Clone(cameras)
	cameras[index] = cam
	s.saveConfiguredCameras(cameras)

	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "name": cam.Name, "restart_required": true})
}

// writeCredentialsRequired refuses an edit that moves a stream to another
// address without credentials. field is the label the settings form shows.
func writeCredentialsRequired(w http.ResponseWriter, field string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The " + field + " has a new address, so the stored password is not used for it. " +
		"Type the username and password again, as in rtsp://user:password@host/path. " +
		"If this camera needs no password, use rtsp://@host/path."})
}

func (s *Server) RemoveCameraManage(w http.ResponseWriter, r *http.Request) {
	s.cameraEditMu.Lock()
	defer s.cameraEditMu.Unlock()
	cameras, index, ok := s.cameraToEdit(w, r, r.URL.Query().Get("name"))
	if !ok {
		return
	}

	if err := config.RemoveCamera(s.configPath, index, cameras[index].Name); err != nil {
		writeCameraEditError(w, err, "remove camera")
		return
	}
	s.saveConfiguredCameras(slices.Delete(slices.Clone(cameras), index, index+1))

	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "restart_required": true})
}

// cameraToEdit resolves the index in the request path and answers the request
// itself when it names no camera, or a different one than the caller opened.
// The caller holds cameraEditMu.
func (s *Server) cameraToEdit(w http.ResponseWriter, r *http.Request, name string) ([]config.CameraConfig, int, bool) {
	cameras, _ := s.configuredCameras()
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || index < 0 || index >= len(cameras) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "camera not found"})
		return nil, 0, false
	}
	if name != "" && name != cameras[index].Name {
		writeCameraEditError(w, config.ErrCameraChanged, "save camera")
		return nil, 0, false
	}
	return cameras, index, true
}
