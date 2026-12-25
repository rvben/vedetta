package api

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/recording"
	"github.com/rvben/vedetta/internal/rtsp"
	"github.com/rvben/vedetta/internal/storage"
)

// silentCamera accepts connections and reports each of them.
func silentCamera(t *testing.T) (string, <-chan struct{}) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	dials := make(chan struct{}, 64)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
			dials <- struct{}{}
		}
	}()
	return "rtsp://" + ln.Addr().String() + "/live", dials
}

func serverWithCameras(t *testing.T, cameras []config.CameraConfig) (*Server, *rtsp.Hub) {
	t.Helper()
	db, err := storage.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	hub := rtsp.NewHub(t.Context())
	t.Cleanup(hub.Close)
	manager := camera.NewManager(cameras, nil, config.MotionConfig{}, nil, nil, nil, hub, "", 85, config.RecordingConfig{}, nil, nil, nil, nil)
	root := t.TempDir()
	recorder := recording.New(config.RecordingConfig{Path: root}, config.EventConfig{RetainDays: 90}, cameras, db, hub, root, "", nil)
	t.Cleanup(func() {
		for _, cam := range cameras {
			recorder.StopCameraRecording(cam.Name)
		}
		recorder.Close()
	})
	srv := New(config.APIConfig{Host: "127.0.0.1"}, nil, db)
	srv.SetSubsystems(manager, recorder, hub, nil, nil, root, cameras, nil, config.WebRTCConfig{})
	t.Cleanup(srv.hls.Close)
	return srv, hub
}

func dialed(t *testing.T, dials <-chan struct{}, within time.Duration) bool {
	t.Helper()
	select {
	case <-dials:
		return true
	case <-time.After(within):
		return false
	}
}

// Someone who switches a camera off expects nobody to see it until it is
// switched on again.
func TestStoppedCameraStaysDisconnected(t *testing.T) {
	url, dials := silentCamera(t)
	srv, _ := serverWithCameras(t, []config.CameraConfig{{Name: "room", URL: url}})
	srv.cameras.Start(t.Context(), nil)
	if !dialed(t, dials, 5*time.Second) {
		t.Fatal("the running camera was not opened")
	}
	if w := editCamera(srv, http.MethodPost, "/api/cameras/room/stop", ""); w.Code != http.StatusOK {
		t.Fatalf("stop: %d %s", w.Code, w.Body)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
	defer cancel()
	for _, quality := range []string{"low", "high"} {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/cameras/room/live.m3u8?quality="+quality, nil)
		go srv.mux.ServeHTTP(httptest.NewRecorder(), r)
	}
	if w := editCamera(srv, http.MethodPost, "/api/cameras/room/talkback/offer", `{"type":"offer","sdp":"v=0"}`); w.Code != http.StatusConflict {
		t.Errorf("talking through a stopped camera: %d %s", w.Code, w.Body)
	}
	if dialed(t, dials, time.Second) {
		t.Error("a viewer connected to a stopped camera")
	}

	if w := editCamera(srv, http.MethodPost, "/api/cameras/room/start", ""); w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	if !dialed(t, dials, 5*time.Second) {
		t.Error("the started camera was not opened again")
	}
}

// Two entries can share one stream, for example with different zones.
// Everything the other camera does hangs on that one connection.
func TestStoppingACameraKeepsASharedStream(t *testing.T) {
	url, dials := silentCamera(t)
	srv, hub := serverWithCameras(t, []config.CameraConfig{{Name: "gate", URL: url}, {Name: "street", URL: url}})
	srv.cameras.Start(t.Context(), nil)
	if !dialed(t, dials, 5*time.Second) {
		t.Fatal("the shared stream was not opened")
	}
	source := hub.Get(url)
	if w := editCamera(srv, http.MethodPost, "/api/cameras/gate/stop", ""); w.Code != http.StatusOK {
		t.Fatalf("stop gate: %d %s", w.Code, w.Body)
	}
	if hub.Get(url) != source {
		t.Error("stopping one camera took the stream away from the other")
	}
	if w := editCamera(srv, http.MethodPost, "/api/cameras/street/stop", ""); w.Code != http.StatusOK {
		t.Fatalf("stop street: %d %s", w.Code, w.Body)
	}
	if hub.Get(url) == source {
		t.Error("the stream stayed open with both cameras stopped")
	}
}
