package config

import (
	"errors"
	"os"
	"testing"
)

const aliasAuth = "auth: {users: [{username: admin, password_hash: hash}]}\n"

func loadCameras(t *testing.T, path string) map[string]CameraConfig {
	t.Helper()
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("the saved file does not load: %v", err)
	}
	cameras := make(map[string]CameraConfig)
	for _, cam := range cfg.Cameras {
		cameras[cam.Name] = cam
	}
	return cameras
}

// YAML lets a file give an anchor name to a second value. A setting that moves
// past that place must keep the value it had.
func TestSharedSettingKeepsItsValuePastAReusedAnchor(t *testing.T) {
	path := writeConfig(t, aliasAuth+`cameras:
  - name: door
    url: rtsp://192.0.2.10/s
    detect: {width: &w 320, height: &h 240, fps: 3}
  - name: porch
    url: rtsp://192.0.2.11/s
    detect: &small {width: *w, height: *h, fps: 3}
  - name: garage
    url: rtsp://192.0.2.12/s
    detect: {width: &w 1280, height: &h 720, fps: 5}
  - name: nursery
    url: rtsp://192.0.2.13/s
    detect: *small
`)
	if err := RemoveCamera(path, 1, "porch"); err != nil {
		t.Fatal(err)
	}
	if got := loadCameras(t, path)["nursery"].Detect; got.Width != 320 || got.Height != 240 {
		t.Errorf("nursery detects at %dx%d, want 320x240", got.Width, got.Height)
	}
}

func TestSharedSettingOfAnEditedFieldStays(t *testing.T) {
	path := writeConfig(t, aliasAuth+"recording: {retain_days: &days 12}\nevents: {retain_days: *days}\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Recording.RetainDays = 5
	if err := UpdateRecording(path, cfg.Recording); err != nil {
		t.Fatal(err)
	}
	if cfg, err = Load(path); err != nil {
		t.Fatalf("the saved file does not load: %v", err)
	}
	if cfg.Recording.RetainDays != 5 || cfg.Events.RetainDays != 12 {
		t.Errorf("recordings %d days, events %d days, want 5 and 12", cfg.Recording.RetainDays, cfg.Events.RetainDays)
	}
}

// Sections can share all their settings. An edit of one leaves the other alone.
func TestSharedSectionStaysWhenItsOwnerIsEdited(t *testing.T) {
	for name, events := range map[string]string{
		"the whole section": "events: *retention\n",
		"merged":            "events: {<<: *retention}\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := writeConfig(t, aliasAuth+"recording: &retention {retain_days: 12}\n"+events)
			cfg, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			cfg.Recording.RetainDays = 5
			if err := UpdateRecording(path, cfg.Recording); err != nil {
				t.Fatal(err)
			}
			if cfg, err = Load(path); err != nil {
				t.Fatalf("the saved file does not load: %v", err)
			}
			if cfg.Recording.RetainDays != 5 || cfg.Events.RetainDays != 12 {
				t.Errorf("recordings %d days, events %d days, want 5 and 12", cfg.Recording.RetainDays, cfg.Events.RetainDays)
			}
		})
	}
}

// A setting that contains itself has no copy. The edit is refused and the file
// stays as it is.
func TestSettingThatContainsItselfIsRefused(t *testing.T) {
	path := writeConfig(t, `cameras:
  - {name: porch, url: rtsp://192.0.2.10/s, detect: &loop {width: 320, more: *loop}}
  - {name: garden, url: rtsp://192.0.2.11/s, detect: *loop}
`)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := RemoveCamera(path, 0, "porch"); err == nil {
		t.Error("the edit was accepted")
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
		t.Errorf("the file changed: %v\n%s", err, after)
	}
}

// Load follows shared settings to a camera's name, so edits have to as well.
func TestEditCameraWhoseNameIsShared(t *testing.T) {
	const cameras = aliasAuth + `cameras:
  - name: porch
    url: rtsp://192.0.2.10/s
    zones: [{name: &spot garden, points: [[0, 0], [1, 0], [1, 1]]}]
  - name: *spot
    url: rtsp://192.0.2.11/s
  - <<: {name: nursery, url: rtsp://192.0.2.12/s}
    detect: {fps: 7}
`
	for index, name := range map[int]string{1: "garden", 2: "nursery"} {
		t.Run(name, func(t *testing.T) {
			path := writeConfig(t, cameras)
			if err := UpdateCamera(path, index, name, CameraConfig{Name: name, URL: "rtsp://192.0.2.20/s"}); err != nil {
				t.Fatalf("save: %v", err)
			}
			if got := loadCameras(t, path)[name].URL; got != "rtsp://192.0.2.20/s" {
				t.Errorf("saved address %q", got)
			}
			if err := RemoveCamera(path, index, name); err != nil {
				t.Fatalf("removal: %v", err)
			}
			if _, left := loadCameras(t, path)[name]; left {
				t.Error("the camera is still there")
			}

			path = writeConfig(t, cameras)
			same := CameraConfig{Name: name, URL: "rtsp://192.0.2.30/s"}
			if err := AppendCamera(path, same, ""); !errors.Is(err, ErrDuplicateCameraName) {
				t.Errorf("adding another %s: %v", name, err)
			}
			if err := UpdateCamera(path, 0, "porch", same); !errors.Is(err, ErrDuplicateCameraName) {
				t.Errorf("renaming porch to %s: %v", name, err)
			}
		})
	}
}
