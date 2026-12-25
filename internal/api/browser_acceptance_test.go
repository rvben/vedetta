package api

import (
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/pmp4"
	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/auth"
	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/recording"
	"github.com/rvben/vedetta/internal/rtsp"
	"github.com/rvben/vedetta/internal/storage"
	"golang.org/x/crypto/bcrypt"
)

// TestBrowserAcceptanceServer is an opt-in local server for Playwright. It uses
// the production routes, auth/CSRF middleware, SQLite, config persistence and
// media handlers. Only hardware is absent; no browser API routes are mocked.
func TestBrowserAcceptanceServer(t *testing.T) {
	if os.Getenv("VEDETTA_BROWSER_ACCEPTANCE") != "1" {
		t.Skip("started by Playwright only")
	}
	dir := t.TempDir()
	db, err := storage.New(filepath.Join(dir, "vedetta.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	srv := New(config.APIConfig{Exposure: "lan", Host: "127.0.0.1"}, nil, db)
	mgr := camera.NewManager(nil, nil, config.MotionConfig{}, nil, nil, nil, nil, "", 85, config.RecordingConfig{}, nil, nil, nil, nil)
	rec := recording.New(config.RecordingConfig{Path: dir}, config.EventConfig{RetainDays: 90}, nil, db, nil, "", "", nil)
	hub := rtsp.NewHub(t.Context())
	t.Cleanup(hub.Close)
	sendPictures := seedLiveCamera(t, mgr, hub)
	srv.SetSubsystems(mgr, rec, hub, nil, nil, dir, nil, nil, config.WebRTCConfig{})
	t.Cleanup(srv.hls.Close)
	t.Cleanup(srv.mse.Close)
	hash, err := bcrypt.GenerateFromPassword([]byte("secret"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	srv.config.Exposure = "lan"
	srv.auth = auth.New(config.AuthConfig{Users: []config.AuthUser{{Username: "admin", PasswordHash: string(hash)}}}, srv.config, db)
	t.Cleanup(srv.auth.Close)
	cfgPath := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(cfgPath, []byte("auth:\n  users:\n    - username: admin\n      password_hash: '"+string(hash)+"'\napi:\n  exposure: lan\nrecording:\n  retain_days: 7\n  event_retain_days: 90\n"), 0600); err != nil {
		t.Fatal(err)
	}
	srv.SetConfigPath(cfgPath)
	enabled := true
	seek := config.CameraConfig{Name: "seek", URL: "rtsp://viewer:stored-secret@192.0.2.10/stream2", RecordURL: "rtsp://viewer:stored-secret@192.0.2.10/stream1", Enabled: &enabled}
	if err := config.AppendCamera(cfgPath, seek, ""); err != nil {
		t.Fatal(err)
	}
	srv.cameraConfigs = []config.CameraConfig{seek}
	recordingConfig := config.Defaults().Recording
	recordingConfig.Path = dir
	srv.SetRecordingConfig(recordingConfig)
	seedBrowserRecordings(t, srv, db)
	snapshotPath := filepath.Join(dir, "snapshot.jpg")
	img := image.NewRGBA(image.Rect(0, 0, 320, 180))
	for y := 0; y < 180; y++ {
		for x := 0; x < 320; x++ {
			img.Set(x, y, color.RGBA{uint8(x % 255), uint8(y), 80, 255})
		}
	}
	file, err := os.Create(snapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(file, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	clipPath, err := filepath.Abs("../../e2e/fixtures/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(clipPath); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(-time.Minute)
	if err := db.SaveEvent(camera.Event{ID: "browser-event", CameraName: "front_door", Label: "person", Score: .92, Timestamp: now, EndTime: now.Add(2 * time.Second), Box: [4]int{20, 20, 120, 160}, SnapshotPath: snapshotPath, SnapshotAvailable: true, ClipPath: clipPath, ClipAvailable: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveEvent(camera.Event{ID: "browser-ring", CameraName: "doorbell", Label: "doorbell", Kind: camera.EventKindDoorbell, Timestamp: now.Add(-time.Minute), SnapshotPath: snapshotPath, SnapshotAvailable: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveEvent(camera.Event{ID: "browser-bike", CameraName: "garage", Label: "bicycle", Score: .83, Category: camera.CategoryDetection, Timestamp: now, EndTime: now.Add(2 * time.Second), Box: [4]int{20, 20, 120, 160}, SnapshotPath: snapshotPath, SnapshotAvailable: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SavePerson("Visitor", false, nil); err != nil {
		t.Fatal(err)
	}
	id, err := db.SaveKnownObject(storage.KnownObject{Name: "Family car", Label: "car"})
	if err != nil {
		t.Fatal(err)
	}
	threshold := .72
	if err := db.UpdateKnownObjectThreshold(id, &threshold); err != nil {
		t.Fatal(err)
	}
	// Recognition states: a person with no name, one whose crop loads, one
	// whose source event is gone, and an object with one sighting that still
	// has its event and two whose event was removed.
	if _, err := db.SavePerson("", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SavePersonWithEvent("Resident", false, nil, "browser-event"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SavePersonWithEvent("Anna de Vries", false, nil, "browser-removed"); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveEvent(camera.Event{ID: "browser-expiring", CameraName: "front_door", Label: "car", Score: .8, Timestamp: now.Add(-48 * time.Hour), EndTime: now.Add(-48*time.Hour + time.Second)}); err != nil {
		t.Fatal(err)
	}
	for _, sighting := range []storage.ObjectSighting{
		{EventID: "browser-event", Camera: "front_door", ObjectID: id, Similarity: .91, Timestamp: now},
		{EventID: "browser-expiring", Camera: "front_door", ObjectID: id, Similarity: .84, Timestamp: now.Add(-48 * time.Hour)},
		{EventID: "browser-expiring", Camera: "front_door", ObjectID: id, Similarity: .79, Timestamp: now.Add(-48 * time.Hour)},
	} {
		if _, err := db.SaveObjectSighting(sighting); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.DeleteEvent("browser-expiring"); err != nil {
		t.Fatal(err)
	}
	setupPath := filepath.Join(dir, "setup.yml")
	setupDB, err := storage.New(filepath.Join(dir, "setup.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = setupDB.Close() })
	setupDone := make(chan struct{})
	setup := NewSetupMode(config.APIConfig{Host: "127.0.0.1", Exposure: "lan"}, setupDB, setupPath, filepath.Dir(setupPath), setupDone)
	setupHTTP := httptest.NewServer(setup.securityHeadersMiddleware(apiBodyLimitMiddleware(setup.mux)))
	t.Cleanup(setupHTTP.Close)
	handler := srv.securityHeadersMiddleware(srv.readyMiddleware(authMiddleware(srv, apiBodyLimitMiddleware(srv.mux))))
	fixtureHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__browser/setup" && r.Method == http.MethodGet {
			completed := false
			select {
			case <-setupDone:
				completed = true
			default:
			}
			validAccount := false
			if cfg, err := config.Load(setupPath); err == nil && len(cfg.Auth.Users) == 1 {
				validAccount = cfg.Auth.Users[0].Username == "browser-admin" && bcrypt.CompareHashAndPassword([]byte(cfg.Auth.Users[0].PasswordHash), []byte("browser-password")) == nil
			}
			writeJSON(w, http.StatusOK, map[string]any{"url": setupHTTP.URL, "code": setup.setupHandler.setupCode(), "completed": completed, "valid_account": validAccount})
			return
		}
		handler.ServeHTTP(w, r)
		if r.URL.Path == "/api/cameras/live_test/mse/ws" {
			sendPictures()
		}
	})
	listener, err := net.Listen("tcp", "127.0.0.1:4175")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: fixtureHandler, ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errors := make(chan error, 1)
	go func() { errors <- server.Serve(listener) }()
	select {
	case <-ctx.Done():
	case err := <-errors:
		t.Fatal(err)
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		t.Error(err)
	}
}

// Two files separated by a gap fill the first playback window. The third
// starts exactly where that window ends. Each fixture lasts 197.8 seconds.
func seedBrowserRecordings(t *testing.T, srv *Server, db *storage.DB) {
	t.Helper()
	srv.cameras.RegisterForTest(camera.NewTestCamera("seek"))
	data, err := os.ReadFile(playbackSample)
	if err != nil {
		t.Fatal(err)
	}
	const duration = 197800 * time.Millisecond
	base := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	for _, offset := range []time.Duration{0, time.Hour - duration, time.Hour} {
		start := base.Add(offset)
		path := filepath.Join(srv.recorder.Path(), start.Format("150405")+".mp4")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		seedSegment(t, db, "seek", path, start, start.Add(duration), int64(len(data)))
	}
}

// Each connection gets a short burst of pictures, then the source goes
// silent while the production WebSocket stays open.
func seedLiveCamera(t *testing.T, mgr *camera.Manager, hub *rtsp.Hub) func() {
	t.Helper()
	file, err := os.Open("../../e2e/fixtures/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var movie pmp4.Presentation
	if err := movie.Unmarshal(file); err != nil {
		t.Fatal(err)
	}
	track := movie.Tracks[0]
	codec := track.Codec.(*codecs.H264)
	cam := camera.NewTestCamera("live_test")
	cam.SetTestOnline(true)
	mgr.RegisterForTest(cam)
	src := rtsp.NewSource(cam.RecordURL())
	src.SetVideoTrack(&rtsp.TrackInfo{Codec: "H264", ClockRate: 90000, IsVideo: true, SPS: codec.SPS, PPS: codec.PPS})
	hub.SetSourceForTest(cam.RecordURL(), src)

	enc := rtph264.Encoder{PayloadType: 96, PacketizationMode: 1}
	if err := enc.Init(); err != nil {
		t.Fatal(err)
	}
	var packets []*rtp.Packet
	var dts int64
	for _, sample := range track.Samples {
		payload, err := sample.GetPayload()
		if err != nil {
			t.Fatal(err)
		}
		var unit h264.AVCC
		if err := unit.Unmarshal(payload); err != nil {
			t.Fatal(err)
		}
		frame, err := enc.Encode(unit)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range frame {
			p.Timestamp = uint32((dts + int64(sample.PTSOffset)) * 90000 / int64(track.TimeScale))
		}
		packets = append(packets, frame...)
		dts += int64(sample.Duration)
	}
	return func() {
		for _, pkt := range packets {
			src.SimulateVideoRTPForTest(pkt)
		}
	}
}
