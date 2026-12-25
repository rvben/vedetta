package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/recording"
	"github.com/rvben/vedetta/internal/storage"
)

// The server that ran the setup wizard keeps running afterwards. Until the
// first restart it has to answer everything a normal start answers.
func TestLiveViewsWorkInTheRunThatDidSetup(t *testing.T) {
	db, err := storage.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	root := t.TempDir()
	srv := NewSetupMode(config.APIConfig{Host: "127.0.0.1"}, db, root+"/config.yml", root, make(chan struct{}))
	manager := camera.NewManagerForTest()
	manager.RegisterForTest(camera.NewTestCamera("porch"))
	recorder := recording.New(config.RecordingConfig{Path: root}, config.EventConfig{RetainDays: 90}, nil, db, nil, root, "", nil)
	srv.SetSubsystems(manager, recorder, nil, nil, nil, root, nil, nil, config.WebRTCConfig{})
	t.Cleanup(srv.hls.Close)
	srv.TransitionToFull(nil)

	for _, path := range []string{"/api/cameras/porch/mjpeg", "/api/cameras/porch/detections"} {
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		w := httptest.NewRecorder()
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Errorf("%s: %v", path, p)
				}
			}()
			srv.mux.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
		}()
		cancel()
		if w.Code != http.StatusOK {
			t.Errorf("%s answered %d", path, w.Code)
		}
	}
}
