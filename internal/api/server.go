package api

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rvben/vedetta/internal/auth"
	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/metrics"
	"github.com/rvben/vedetta/internal/notify"
	"github.com/rvben/vedetta/internal/recording"
	"github.com/rvben/vedetta/internal/rtsp"
	"github.com/rvben/vedetta/internal/storage"
	"github.com/rvben/vedetta/internal/stream"
	"github.com/rvben/vedetta/internal/update"
)

//go:embed static/*
var staticFiles embed.FS

var startTime = time.Now()

// MQTTOwner is the API server's view of the process-wide MQTT client.
//
// The server does not publish; it reports broker connectivity in the settings
// and health readouts, and asks for a reconnect when an operator saves new
// broker settings. It deliberately holds no client of its own: the event loop,
// the presence tickers and the disk-status publisher all read the same client
// through this owner, so a second copy here would leave them publishing into a
// connection the settings handler had already closed, which looks like a
// working setup and delivers nothing.
//
// Connected is read on every request rather than cached, so a client that
// appears later from the background reconnect shows up without the handler
// being told.
type MQTTOwner interface {
	Connected() bool
	Replace(cfg config.MQTTConfig) error
}

type Server struct {
	version              string
	updateChecker        *update.Checker
	config               config.APIConfig
	auth                 *auth.Checker
	db                   *storage.DB
	cameras              *camera.Manager
	cameraControl        sync.Mutex
	recorder             *recording.Recorder
	hub                  *rtsp.Hub
	streams              *stream.StreamManager
	talkback             *stream.TalkbackManager
	mse                  *stream.MSEManager
	hls                  *stream.HLSManager
	faceRecognizer       faceRecognizer
	objectEmbedder       objectEmbedder
	ObjectMatchThreshold float64
	mqtt                 MQTTOwner
	mqttEnabled          bool
	configPath           string
	mqttConfig           config.MQTTConfig
	detector             *detect.Detector
	recordingConfig      config.RecordingConfig
	rtspServerConfig     config.RTSPServerConfig
	webrtcConfig         config.WebRTCConfig
	hlsCache             *media.HLSCache
	snapshotPath         string
	ptzClients           map[string]*camera.PTZClient
	// cameraEditMu serializes edits of config.yml with the list below, which
	// is replaced as a whole under cameraConfigMu.
	cameraEditMu    sync.Mutex
	cameraConfigMu  sync.RWMutex
	cameraConfigs   []config.CameraConfig
	restartRequired bool

	// srvMu guards httpSrv and closed. Start writes httpSrv after binding;
	// Shutdown reads it and sets closed. The flag closes a race where Shutdown
	// arrives before Start has assigned httpSrv: without it, Shutdown sees nil
	// and returns, then Start binds a listener that nothing can ever stop.
	srvMu   sync.Mutex
	httpSrv *http.Server
	closed  bool

	// activeHandler is the root handler installed on httpSrv. It delegates to
	// an atomically-swappable inner handler so TransitionToFull can replace the
	// setup-mode handler with the full handler without mutating the running
	// http.Server, which the serve goroutine reads concurrently.
	activeHandler swappableHandler

	mux          *http.ServeMux
	ready        atomic.Bool
	setupHandler *SetupHandler
	setupMode    bool

	// SSE event bus for real-time browser notifications
	sseMu      sync.Mutex
	sseClients map[chan []byte]struct{}

	// Per-camera detection-frame fan-out for the live overlay.
	detectionHub *detectionHub

	// Per-camera count of active MJPEG streaming connections, used by /metrics.
	mjpegViewers *mjpegViewers

	// Per-camera HLS viewer tracker. HLS is poll-based, so the count comes
	// from a TTL window over playlist/segment requests rather than connect/
	// disconnect events.
	hlsViewers *hlsViewers

	// Doorbell presses since startup. Unanswered rings come from storage.
	doorbellMetrics *doorbellMetrics

	objectRematchMu      sync.Mutex
	objectRematchRunning map[int64]bool
	objectRematchPending map[int64]bool
	faceBackfillRunning  atomic.Bool
	objectRematchFn      func(int64)

	// Push notification dispatcher and cached camera names. notifier is nil
	// when push is disabled (e.g. VAPID setup failed or operator opted out);
	// cameraNamesCached is populated by main.go after config load so the
	// prefs handler can render the full (camera × class) grid without
	// walking the live camera.Manager on every request.
	cryDelivery       atomic.Value // stores func(string) notify.DeliveryStatus
	notifier          *notify.NotificationDispatcher
	cameraNamesCached []string

	// ctx is the application lifetime context (cancelled on shutdown).
	ctx context.Context

	// tracingEnabled gates otelhttp request spans. False by default so there
	// is zero overhead when tracing is not configured.
	tracingEnabled bool
}

func New(cfg config.APIConfig, authChecker *auth.Checker, db *storage.DB) *Server {
	s := &Server{
		ctx:                  context.Background(),
		config:               cfg,
		auth:                 authChecker,
		db:                   db,
		mux:                  http.NewServeMux(),
		sseClients:           make(map[chan []byte]struct{}),
		detectionHub:         newDetectionHub(),
		mjpegViewers:         newMJPEGViewers(),
		hlsViewers:           newHLSViewers(),
		doorbellMetrics:      newDoorbellMetrics(),
		objectRematchRunning: make(map[int64]bool),
		objectRematchPending: make(map[int64]bool),
	}

	s.registerRoutes()

	return s
}

// NewSetupMode creates a Server that only serves setup/onboarding endpoints.
// No auth middleware is applied. The setupDone channel is closed when setup completes.
// dataDir is the folder of the database, which the new config file has to name.
func NewSetupMode(cfg config.APIConfig, db *storage.DB, configPath, dataDir string, setupDone chan struct{}) *Server {
	cfg = SetupModeAPIConfig(cfg)
	s := &Server{
		config:               cfg,
		db:                   db,
		mux:                  http.NewServeMux(),
		sseClients:           make(map[chan []byte]struct{}),
		setupMode:            true,
		detectionHub:         newDetectionHub(),
		mjpegViewers:         newMJPEGViewers(),
		hlsViewers:           newHLSViewers(),
		doorbellMetrics:      newDoorbellMetrics(),
		objectRematchRunning: make(map[int64]bool),
		objectRematchPending: make(map[int64]bool),
	}

	sh := NewSetupHandler(configPath, db, setupDone)
	sh.dataDir = dataDir
	s.setupHandler = sh

	// Setup mode has no credentials to check yet, so the one-time code printed
	// at startup is the only thing standing between an open port and a stranger
	// creating the admin account. Everything that changes state or scans the
	// network is behind it; only the status probe and the wizard page itself
	// stay open, because the browser needs them before the operator can type
	// anything.
	sh.enableSetupCode()
	guard := sh.requireSetupCode

	s.mux.HandleFunc("POST /api/setup", guard(sh.HandleSetup))
	s.mux.HandleFunc("GET /api/setup/codecs/openh264", guard(sh.HandleOpenH264Status))
	s.mux.HandleFunc("POST /api/setup/codecs/openh264/install", guard(sh.HandleInstallOpenH264))
	s.mux.HandleFunc("GET /api/discover", guard(sh.HandleDiscover))
	s.mux.HandleFunc("POST /api/discover/probe", guard(sh.HandleProbe))
	s.mux.HandleFunc("GET /api/discover/thumbnail/{ip}", guard(sh.HandleThumbnail))
	s.mux.HandleFunc("POST /api/setup/test-rtsp", guard(sh.HandleTestRTSP))
	s.mux.HandleFunc("POST /api/cameras", guard(sh.HandleAddCameras))
	s.mux.HandleFunc("POST /api/setup/complete", guard(sh.HandleComplete))
	s.mux.HandleFunc("POST /api/setup/verify", guard(sh.HandleVerifySetupCode))
	s.mux.HandleFunc("GET /api/setup/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":           "setup",
			"admin_configured": sh.AdminConfigured(),
			// Whether the caller already holds this start's code decides which
			// screen the wizard opens on. A restart part-way through setup
			// leaves the account configured but invalidates the code, and the
			// page has to know that to offer the field for the new one.
			"setup_code_valid": sh.setupCodeValid(r),
		})
	})

	// Serve setup.html as default page
	staticSub, _ := fs.Sub(staticFiles, "static")
	fileServer := staticFileHandler(staticSub, http.FileServer(http.FS(staticSub)))
	s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			r = r.Clone(r.Context())
			r.URL.Path = "/setup.html"
		}
		fileServer.ServeHTTP(w, r)
	})

	// Catch-all: block non-setup API routes.
	// Uses GET and POST since those are the only methods not already covered by
	// setup-specific handlers above; this avoids mux conflict with "GET /".
	blockSetup := func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "setup not complete"})
	}
	s.mux.HandleFunc("GET /api/", blockSetup)
	s.mux.HandleFunc("POST /api/", blockSetup)
	s.mux.HandleFunc("DELETE /api/", blockSetup)
	s.mux.HandleFunc("PUT /api/", blockSetup)
	s.mux.HandleFunc("PATCH /api/", blockSetup)

	return s
}

// Compile-time check: *Server must implement the generated ServerInterface.
var _ ServerInterface = (*Server)(nil)

type recordingTimestampMux struct {
	*http.ServeMux
}

// Required empty timestamps are equivalent to missing timestamps. The
// generated binder accepts an empty date-time as the zero time, so normalize
// the query before it binds parameters and reports errors in declaration order.
func (m recordingTimestampMux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	var required []string
	switch pattern {
	case "GET /api/cameras/{name}/playback.m3u8":
		required = []string{"start"}
	case "GET /api/cameras/{name}/thumbnail":
		required = []string{"t"}
	case "GET /api/recordings/export/{camera}":
		required = []string{"start", "end"}
	default:
		m.ServeMux.HandleFunc(pattern, handler)
		return
	}

	m.ServeMux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		changed := false
		for _, name := range required {
			if query.Has(name) && query.Get(name) == "" {
				query.Del(name)
				changed = true
			}
		}
		if changed {
			r = r.Clone(r.Context())
			r.URL.RawQuery = query.Encode()
		}
		handler(w, r)
	})
}

// registerRoutes registers all application routes on s.mux.
// Called from New() and TransitionToFull().
func (s *Server) registerRoutes() {
	// Generated API route wiring — registers all OpenAPI-defined endpoints.
	// Path param extraction and query param parsing are handled by generated wrappers.
	HandlerFromMux(s, recordingTimestampMux{s.mux})

	// Zone snapshot reuses camera snapshot handler (not in OpenAPI spec)
	s.mux.HandleFunc("GET /api/cameras/{name}/zones/snapshot", func(w http.ResponseWriter, r *http.Request) {
		s.GetCameraSnapshot(w, r, r.PathValue("name"))
	})

	// Runtime profiles (not in OpenAPI spec: the responses are pprof binaries)
	s.mux.HandleFunc("GET /api/debug/pprof/{name}", s.handlePprof)

	// HTML partial endpoints for htmx (not in OpenAPI spec)
	s.mux.HandleFunc("GET /partials/camera-grid", s.handleCameraGridPartial)
	s.mux.HandleFunc("GET /partials/dashboard-stats", s.handleDashboardStatsPartial)
	s.mux.HandleFunc("GET /partials/activities-gallery", s.handleActivitiesGalleryPartial)
	s.mux.HandleFunc("GET /partials/activity/{id}", s.handleActivityDetailPartial)
	s.mux.HandleFunc("GET /partials/events-gallery", s.handleEventsGalleryPartial)
	s.mux.HandleFunc("GET /partials/event/{id}", s.handleEventDetailPartial)
	s.mux.HandleFunc("GET /partials/system-status", s.handleSystemStatusPartial)
	s.mux.HandleFunc("GET /partials/system", s.handleSystemPartial)

	// Camera management CRUD endpoints
	s.mux.HandleFunc("GET /api/cameras/manage", s.ListCamerasManage)
	s.mux.HandleFunc("POST /api/cameras/manage", s.AddCameraManage)
	s.mux.HandleFunc("PUT /api/cameras/manage/{index}", s.UpdateCameraManage)
	s.mux.HandleFunc("DELETE /api/cameras/manage/{index}", s.RemoveCameraManage)
	s.mux.HandleFunc("POST /api/cameras/test-rtsp", s.TestRTSPConnection)
	s.mux.HandleFunc("GET /api/cameras/{name}/detections", s.StreamCameraDetections)

	// Browser-facing WebRTC ICE servers (not in OpenAPI spec). The browser is
	// the offerer; its ICE config is per-peer and not signaled by the answer.
	s.mux.HandleFunc("GET /api/streaming/ice-servers", s.GetWebRTCICEServers)

	// Camera discovery: reuse the setup-wizard handlers at runtime so the
	// Add Camera flow can scan/probe. setupDone is nil here, which is safe:
	// only signalComplete() closes it, and its callers (HandleAddCameras,
	// HandleComplete) are not registered on the runtime mux.
	if s.setupHandler == nil {
		s.setupHandler = NewSetupHandler(s.configPath, s.db, nil)
	}
	s.mux.HandleFunc("GET /api/discover", s.setupHandler.HandleDiscover)
	s.mux.HandleFunc("POST /api/discover/probe", s.setupHandler.HandleProbe)
	s.mux.HandleFunc("GET /api/discover/thumbnail/{ip}", s.setupHandler.HandleThumbnail)

	// Settings API endpoints
	s.mux.HandleFunc("GET /api/settings/mqtt", s.GetMQTTSettings)
	s.mux.HandleFunc("PUT /api/settings/mqtt", s.UpdateMQTTSettings)
	s.mux.HandleFunc("POST /api/settings/mqtt/test", s.TestMQTTConnection)
	s.mux.HandleFunc("GET /api/settings/mqtt/discover", s.DiscoverMQTTBrokers)
	s.mux.HandleFunc("GET /api/settings/recording", s.GetRecordingSettings)
	s.mux.HandleFunc("PUT /api/settings/recording", s.UpdateRecordingSettings)
	s.mux.HandleFunc("GET /api/settings/detect", s.GetDetectSettings)
	s.mux.HandleFunc("PUT /api/settings/detect", s.UpdateDetectSettings)
	s.mux.HandleFunc("GET /api/updates/status", s.GetUpdateStatus)
	s.mux.HandleFunc("GET /api/updates/check", s.CheckForUpdates)
	s.mux.HandleFunc("POST /api/updates/dismiss", s.DismissUpdate)
	s.mux.HandleFunc("GET /api/auth/info", s.GetAuthInfo)
	// POST /api/auth/password comes from the OpenAPI spec, not from here. A
	// hand-registered second route to the same handler is a route the scope
	// policy does not know about.
	s.mux.HandleFunc("GET /api/system/codecs/openh264", s.GetOpenH264Status)
	s.mux.HandleFunc("POST /api/system/codecs/openh264/install", s.InstallOpenH264)

	// Push notification endpoints
	s.mux.HandleFunc("GET /api/push/vapid-public-key", s.GetVAPIDPublicKey)
	s.mux.HandleFunc("POST /api/push/subscriptions", s.CreatePushSubscription)
	s.mux.HandleFunc("GET /api/push/subscriptions", s.ListPushSubscriptions)
	s.mux.HandleFunc("DELETE /api/push/subscriptions/{id}", s.DeletePushSubscription)
	s.mux.HandleFunc("GET /api/push/prefs", s.GetPushPrefs)
	s.mux.HandleFunc("PUT /api/push/prefs", s.PutPushPrefs)
	s.mux.HandleFunc("POST /api/push/test", s.TestPush)
	s.mux.HandleFunc("GET /api/push/snapshot/{id}", s.GetPushSnapshot)

	// Setup status endpoint (returns "running" in normal mode)
	s.mux.HandleFunc("GET /api/setup/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "running"})
	})

	// Ensure .webmanifest files are served with the correct Content-Type.
	// mime.AddExtensionType is process-global and idempotent; http.FileServer
	// consults the mime package lazily on first request.
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")

	// Serve static files at root, with extensionless-path redirects and an
	// app-shell 404 for unknown paths.
	staticSub, err := fs.Sub(staticFiles, "static")
	if err != nil {
		slog.Error("failed to create static sub filesystem", "error", err)
	} else {
		fileServer := http.FileServer(http.FS(staticSub))
		s.mux.Handle("GET /", staticFileHandler(staticSub, fileServer))
	}
}

// SetContext sets the application lifetime context used for background operations
// triggered by API requests (e.g. manual recompression).
func (s *Server) SetContext(ctx context.Context) {
	s.ctx = ctx
}

func (s *Server) Start() error {
	addr := fmt.Sprintf("%s:%d", s.config.Host, s.config.Port)

	var handler http.Handler
	if s.setupMode {
		handler = s.securityHeadersMiddleware(apiBodyLimitMiddleware(s.mux))
	} else {
		handler = s.readyMiddleware(authMiddleware(s, apiBodyLimitMiddleware(s.mux)))
	}
	handler = requestLogMiddleware(handler)
	handler = s.withTracing(handler)
	s.activeHandler.set(handler)

	srv := s.buildHTTPServer(addr, &s.activeHandler)
	useTLS := s.config.TLSCert != "" && s.config.TLSKey != ""
	if useTLS {
		srv.TLSConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
		}
	}

	s.srvMu.Lock()
	if s.closed {
		// Shutdown already ran. Do not bind a listener: nothing would stop it.
		s.srvMu.Unlock()
		return http.ErrServerClosed
	}
	s.httpSrv = srv
	s.srvMu.Unlock()

	if useTLS {
		slog.Info("API server listening (HTTPS)", "addr", addr)
		return srv.ListenAndServeTLS(s.config.TLSCert, s.config.TLSKey)
	}

	slog.Info("API server listening", "addr", addr)
	return srv.ListenAndServe()
}

// swappableHandler is an http.Handler whose delegate can be replaced
// atomically while the server is serving. It lets the setup-mode handler be
// swapped for the full handler on TransitionToFull without a data race on the
// running http.Server's Handler field.
type swappableHandler struct {
	h atomic.Pointer[http.Handler]
}

func (sh *swappableHandler) set(h http.Handler) { sh.h.Store(&h) }

func (sh *swappableHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if hp := sh.h.Load(); hp != nil {
		(*hp).ServeHTTP(w, r)
		return
	}
	http.Error(w, "server not ready", http.StatusServiceUnavailable)
}

// buildHTTPServer constructs the *http.Server with the timeouts that bound how
// long a client may take to send a request, mitigating slowloris-style attacks
// that hold connections open by trickling bytes.
//
// WriteTimeout is deliberately left at zero: SSE (/api/events/stream), MSE, and
// HLS responses stream for minutes, and a global write deadline would sever
// them mid-stream. Slow-body protection comes from ReadTimeout; per-handler
// MaxBytesReader caps the body size.
func (s *Server) buildHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// RecordDoorbellPress increments the doorbell press metric for a camera.
func (s *Server) RecordDoorbellPress(camera string) {
	if s.doorbellMetrics != nil {
		s.doorbellMetrics.recordPress(camera)
	}
}

func (s *Server) SetVersion(v string) {
	// Strip the -dirty suffix from version strings produced by `git describe
	// --dirty`. The full string (with -dirty) is useful for local diagnostics
	// but should not be shown to end users in the settings panel.
	s.version = strings.TrimSuffix(v, "-dirty")
}

// SetTracingEnabled toggles otelhttp request spans on the API handler. When
// false (the default) the handler is not wrapped, so there is zero overhead.
func (s *Server) SetTracingEnabled(enabled bool) {
	s.tracingEnabled = enabled
}

func (s *Server) SetUpdateChecker(checker *update.Checker) {
	s.updateChecker = checker
}

// SetMQTTOwner installs the process-wide MQTT client owner. It is called
// unconditionally at startup, including when the broker is unreachable, so the
// reconnect that installs a client minutes later is visible here too.
func (s *Server) SetMQTTOwner(owner MQTTOwner) {
	s.mqtt = owner
}

// mqttConnected reports whether a broker connection is live right now.
func (s *Server) mqttConnected() bool {
	return s.mqtt != nil && s.mqtt.Connected()
}

func (s *Server) SetMQTTEnabled(enabled bool) {
	s.mqttEnabled = enabled
}

func (s *Server) SetConfigPath(path string) {
	s.configPath = path
}

func (s *Server) SetMQTTConfig(cfg config.MQTTConfig) {
	s.mqttConfig = cfg
}

func (s *Server) SetDetector(d *detect.Detector) {
	s.detector = d
}

func (s *Server) SetRecordingConfig(cfg config.RecordingConfig) {
	s.recordingConfig = cfg
}

func (s *Server) SetRTSPServerConfig(cfg config.RTSPServerConfig) {
	s.rtspServerConfig = cfg
}

// SetNotifier wires the push notification dispatcher. May be called with nil
// to keep push disabled — for example, when VAPID setup failed but the
// operator still wants the rest of the API to come up.
func (s *Server) SetNotifier(n *notify.NotificationDispatcher) {
	s.notifier = n
}

// SetCameraNames caches the list of configured camera names used by the
// push preferences handler to seed its (camera × class) response grid.
// Called from main.go after config load.
func (s *Server) SetCameraNames(names []string) {
	s.cameraNamesCached = append([]string(nil), names...)
}

func (s *Server) Shutdown(ctx context.Context) error {
	if s.hls != nil {
		s.hls.Close()
	}

	s.srvMu.Lock()
	s.closed = true
	srv := s.httpSrv
	s.srvMu.Unlock()

	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}

// SetupModeAPIConfig returns the API config for setup mode.
func SetupModeAPIConfig(cfg config.APIConfig) config.APIConfig {
	return cfg
}

func (s *Server) TransitionToFull(authChecker *auth.Checker) {
	s.auth = authChecker
	s.setupMode = false

	newMux := http.NewServeMux()
	s.mux = newMux
	s.registerRoutes()

	s.activeHandler.set(s.withTracing(requestLogMiddleware(s.readyMiddleware(authMiddleware(s, apiBodyLimitMiddleware(newMux))))))
}

// warmReconcileInterval is how often the server reconciles which cameras' live
// HLS sub-streams are kept warm. Short enough that a runtime stop/start heals
// promptly, cheap enough to run unconditionally.
const warmReconcileInterval = 5 * time.Second

// startWarmHLSReconcile keeps each running camera's live-HLS sub-stream consumer
// warm so the first viewer (notably iOS native HLS) gets a ready playlist
// instead of the multi-second cold start. The loop is bounded by both the app
// context and the HLS manager lifetime, so either one ending stops it.
func (s *Server) startWarmHLSReconcile() {
	if s.hub == nil || s.cameras == nil || s.hls == nil {
		return
	}
	// Both startup paths call SetContext before SetSubsystems, so s.ctx is set
	// here in production. A server assembled without one (tests) still gets a
	// loop that stops at shutdown, via s.hls.Done().
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		s.reconcileWarmHLS()
		t := time.NewTicker(warmReconcileInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.hls.Done():
				return
			case <-t.C:
				s.reconcileWarmHLS()
			}
		}
	}()
}

func (s *Server) reconcileWarmHLS() {
	if s.hls == nil || s.cameras == nil {
		return
	}
	s.hls.SetWarmURLs(s.cameras.RunningCameraDetectURLs())
}

// PrimeLiveHLS starts filling live playlists while startup probes the
// cameras for PTZ support. SetSubsystems keeps the same segment rings.
func (s *Server) PrimeLiveHLS(hub *rtsp.Hub, urls []string) {
	s.hls = stream.NewHLSManager(hub)
	s.hls.SetWarmURLs(urls)
}

func (s *Server) SetSubsystems(cameras *camera.Manager, recorder *recording.Recorder, hub *rtsp.Hub, faceRecognizer *detect.FaceRecognizer, objectEmbedder *detect.ObjectEmbedder, snapshotPath string, cameraConfigs []config.CameraConfig, ptzClients map[string]*camera.PTZClient, webrtcCfg config.WebRTCConfig) {
	s.cameras = cameras
	s.recorder = recorder
	s.hlsCache = recorder.Playback()
	s.hub = hub
	s.webrtcConfig = webrtcCfg
	s.streams = stream.NewStreamManager(hub, webrtcCfg.ICEServers)
	s.talkback = stream.NewTalkbackManager(webrtcCfg.ICEServers)
	s.mse = stream.NewMSEManager(hub, s.config.AllowedOrigins, s.config.TrustedProxies)
	if s.hls == nil {
		s.hls = stream.NewHLSManager(hub)
	}
	if faceRecognizer != nil {
		s.faceRecognizer = faceRecognizer
	} else {
		s.faceRecognizer = nil
	}
	if objectEmbedder != nil {
		// Avoid the typed-nil-in-interface trap when callers pass a
		// nil *detect.ObjectEmbedder (the concrete type).
		s.objectEmbedder = objectEmbedder
	} else {
		s.objectEmbedder = nil
	}
	s.snapshotPath = snapshotPath
	s.cameraConfigMu.Lock()
	s.cameraConfigs = cameraConfigs
	s.cameraConfigMu.Unlock()
	s.ptzClients = ptzClients
	s.ready.Store(true)
	slog.Info("API server ready (all subsystems initialized)")

	// Keep each running camera's live-HLS sub-stream consumer warm so the
	// first viewer gets a ready playlist instead of the cold-start delay.
	s.startWarmHLSReconcile()
}

// readyMiddleware serves static files immediately but returns 503 for API/partial
// endpoints until subsystems are initialized.
func (s *Server) readyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.ready.Load() && !isHealthProbePath(r) && (r.URL.Path == "/metrics" || strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/partials/")) {
			// This 503 is the gate working, not a fault, and it says so: the
			// response carries Retry-After and a "starting" body. Without the
			// mark, every restart writes one error line per API request for the
			// whole startup window, which is precisely the misgraded noise the
			// access log grading exists to remove.
			markExpectedStatus(w)
			// Return JSON for API, HTML for partials
			if strings.HasPrefix(r.URL.Path, "/api/") {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "5")
				w.WriteHeader(http.StatusServiceUnavailable)
				w.Write([]byte(`{"status":"starting","message":"Vedetta is initializing..."}`))
			} else {
				w.Header().Set("Content-Type", "text/html")
				w.Header().Set("Retry-After", "5")
				w.WriteHeader(http.StatusServiceUnavailable)
				w.Write([]byte(`<div class="empty-state"><p>Vedetta is starting up...</p></div>`))
			}
			return
		}
		next.ServeHTTP(w, r)
	})
}

// statusLoggingResponseWriter records the response status code while
// transparently forwarding everything to the underlying writer. It forwards
// Flush so SSE handlers that type-assert http.Flusher keep working, and
// forwards Hijack so WebSocket upgrades that type-assert http.Hijacker keep
// working.
type statusLoggingResponseWriter struct {
	http.ResponseWriter
	status  int
	written bool
	// expected marks a status the server chose deliberately as a temporary
	// answer. It travels outward on the writer rather than the request context
	// because the access log sits outside every handler that can set it, and a
	// context value set on the way in cannot be read on the way out.
	expected bool
}

// markExpectedStatus records that the response about to be written is a
// deliberate, temporary answer rather than a fault, so the access log grades it
// as the ordinary request it is.
//
// The assertion holds because requestLogMiddleware installs the writer directly
// outside the handlers that call this. TestReadinessGate503IsNotAnError drives
// the real chain, so inserting a wrapper that breaks the assertion fails a test
// rather than quietly restoring the noise.
func markExpectedStatus(w http.ResponseWriter) {
	if lw, ok := w.(*statusLoggingResponseWriter); ok {
		lw.expected = true
	}
}

func (w *statusLoggingResponseWriter) WriteHeader(code int) {
	if !w.written {
		w.status = code
		w.written = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusLoggingResponseWriter) Write(b []byte) (int, error) {
	if !w.written {
		w.status = http.StatusOK
		w.written = true
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusLoggingResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack satisfies http.Hijacker by delegating to the underlying writer.
// gorilla/websocket type-asserts http.Hijacker during the upgrade handshake,
// so WebSocket endpoints behind requestLogMiddleware (including the MSE
// live-video transport) require this method. After a successful hijack
// gorilla writes the 101 handshake directly on the raw connection, bypassing
// WriteHeader, so the status is recorded here to keep the access log
// truthful.
func (w *statusLoggingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("statusLoggingResponseWriter: underlying ResponseWriter does not implement http.Hijacker")
	}
	conn, rw, err := hj.Hijack()
	if err == nil && !w.written {
		w.status = http.StatusSwitchingProtocols
		w.written = true
	}
	return conn, rw, err
}

// slowRequestThreshold is the duration above which an otherwise successful
// request is still worth an operator's attention. Ordinary API work (dashboard
// partials, snapshots, timeline queries) completes in single-digit
// milliseconds, so a full second means something stalled rather than merely
// took a while.
const slowRequestThreshold = time.Second

// requestLogMiddleware emits one structured "http request" line per request, at
// a level reflecting what that request means.
//
// Health probes and the metrics scrape are the overwhelming majority of request
// volume on a running install (they outnumbered every other line in the log
// combined) and carry no information while they succeed, so they log at Debug.
// A request that failed or stalled logs at Warn or Error, carrying the
// User-Agent and cache-revalidation headers needed to identify the caller.
// Everything else logs at Info without those fields, which are most of a line's
// length and only matter while diagnosing one specific client. Set
// logging.level to debug to restore the full per-request record.
func requestLogMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lw := &statusLoggingResponseWriter{ResponseWriter: w}
		start := time.Now()
		next.ServeHTTP(lw, r)
		elapsed := time.Since(start)
		status := lw.status
		if status == 0 {
			status = http.StatusOK
		}
		// Record RED metrics for the same set of requests we trace: excludes
		// the metrics scrape (self-reference), health polls, and long-lived
		// SSE/WS streams whose durations would otherwise swamp the histogram.
		if shouldTraceRequest(r) {
			class := statusClass(status)
			metrics.HTTPRequestsTotal.Inc(class)
			metrics.HTTPRequestDuration.Observe(class, elapsed)
		}

		level := requestLogLevel(r, status, elapsed, lw.expected)
		logger := slog.Default()
		// Most requests on a running install are probes graded at Debug, which
		// the default Info threshold discards. Asking first means those never
		// pay for the attribute slice and the boxing behind it; slog would drop
		// the record anyway, just after the work was done.
		if !logger.Enabled(r.Context(), level) {
			return
		}

		attrs := []any{
			"method", r.Method,
			"uri", loggedRequestURI(r),
			"status", status,
			"remote", r.RemoteAddr,
			"dur_ms", elapsed.Milliseconds(),
		}
		// Client detail rides along only where it earns its size: on a request
		// that went wrong, and whenever the operator has asked for debug output
		// and therefore wants the full per-request record back.
		verbose := logger.Enabled(r.Context(), slog.LevelDebug)
		if verbose || level != slog.LevelInfo {
			attrs = append(attrs,
				"ua", r.UserAgent(),
				"if_none_match", r.Header.Get("If-None-Match"),
				"cache_control", r.Header.Get("Cache-Control"),
			)
		}
		logger.Log(r.Context(), level, "http request", attrs...)
	})
}

// loggedRequestURI is the request line with credentials taken out of the query.
//
// The setup code authorizes every setup endpoint, and suppliedSetupCode accepts
// it as a query parameter so a link can carry it. Logging the request line
// verbatim would copy that working credential into the access log, which is
// retained long after setup is over, shipped to whatever log sink is configured,
// and readable by anyone who can read logs.
//
// Rewriting is the exception, not the rule: every request line that carries no
// setup code is returned byte-for-byte as the client sent it, and a line that
// does carry one keeps every other parameter byte-for-byte too. Only the code's
// own parameter is rewritten.
func loggedRequestURI(r *http.Request) string {
	uri := r.URL.RequestURI()
	if r.URL.RawQuery == "" {
		return uri
	}
	redactedQuery, found := redactSetupCodeInQuery(r.URL.RawQuery)
	if !found {
		return uri
	}
	redacted := *r.URL
	redacted.RawQuery = redactedQuery
	return redacted.RequestURI()
}

// redactSetupCodeInQuery replaces the value of every setup_code parameter in a
// raw query string and reports whether it found one, leaving every other byte
// as the client sent it.
//
// It reads the raw string rather than a parsed url.Values because neither the
// parsed query nor the raw bytes alone can see every setup code:
//
//   - Go decodes a parameter name before matching it, so "setup%5Fcode" is
//     accepted as the credential while the raw line holds no literal setup_code.
//     Searching the raw bytes for the name therefore misses it.
//   - url.ParseQuery treats a ';' inside a pair as an error and drops that pair,
//     so a code written as "setup_code=SECRET;step=cameras" is absent from the
//     parsed query. Deciding from the map therefore misses it, and re-encoding
//     the map would also delete the dropped pair from the logged line.
//
// Splitting on both separators and decoding each name catches both. Erring
// towards redaction is safe: the worst case is a parameter that was never a
// working credential being logged as "redacted".
func redactSetupCodeInQuery(rawQuery string) (string, bool) {
	var out strings.Builder
	out.Grow(len(rawQuery))
	found := false
	for rest := rawQuery; rest != ""; {
		pair := rest
		sep := ""
		if i := strings.IndexAny(rest, "&;"); i >= 0 {
			pair, sep, rest = rest[:i], rest[i:i+1], rest[i+1:]
		} else {
			rest = ""
		}
		name, _, _ := strings.Cut(pair, "=")
		// An undecodable name cannot be the credential: the credential is read
		// through a decoder that would reject it too.
		if decoded, err := url.QueryUnescape(name); err == nil && decoded == setupCodeQuery {
			// The canonical spelling goes into the log whatever spelling
			// arrived, so a reader searching for the parameter finds it.
			out.WriteString(setupCodeQuery)
			out.WriteString("=redacted")
			found = true
		} else {
			out.WriteString(pair)
		}
		out.WriteString(sep)
	}
	return out.String(), found
}

// requestLogLevel grades one completed request. Failure outranks everything, so
// a health probe that returns 500 is still an Error rather than being demoted
// to Debug for being a probe; server faults outrank client errors, so a slow
// 500 reports as a fault rather than as slowness.
//
// expected is set when the server chose the status deliberately as a temporary
// answer (see markExpectedStatus). Such a response is graded as the ordinary
// request it is: a status code alone cannot tell a fault from an intended one,
// and only the handler that produced it knows which this was.
func requestLogLevel(r *http.Request, status int, elapsed time.Duration, expected bool) slog.Level {
	if !expected {
		switch {
		case status >= http.StatusInternalServerError:
			return slog.LevelError
		case status >= http.StatusBadRequest:
			return slog.LevelWarn
		}
	}

	class := classifyRequest(r)
	// A stream is meant to stay open, so its duration measures how well it is
	// working, not how slow it is. Grading these by elapsed time would report
	// every healthy live view as a stalled request.
	if class == classStream {
		return slog.LevelDebug
	}
	// A probe is boring only while it is fast. One that takes a second is
	// reporting that the server is struggling, which is the whole point of
	// having it, so the slow rule is applied before the probe demotion.
	if elapsed >= slowRequestThreshold {
		return slog.LevelWarn
	}
	if class == classProbe {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

// statusClass maps an HTTP status code to its class label (e.g. 404 -> "4xx").
// Codes outside 100-599 render as "other".
func statusClass(code int) string {
	if code < 100 || code > 599 {
		return "other"
	}
	return fmt.Sprintf("%dxx", code/100)
}

// formatBytes renders a byte count for display: one decimal below 10 of a
// unit, none from 10 up ("4.4 GB", "270 GB"). static/app.js formatBytes and
// static/storage.js fmtBytes apply the same rule, so a figure reads the same
// whether the server or the page formats it.
func formatBytes(bytes int64) string {
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	value := float64(bytes) / 1024
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if value >= 10 {
		return fmt.Sprintf("%.0f %s", value, units[unit])
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}

func displayName(name string) string {
	// Replace hyphens with underscores so both separators split uniformly.
	normalized := strings.ReplaceAll(name, "-", "_")
	parts := strings.Split(normalized, "_")
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

// cameraStatuses is the single source of camera state for every HTTP surface.
// It delegates to the manager rather than looping over cameras itself, because
// Camera.Status cannot know whether the camera is administratively stopped -
// only the manager holds the running set, and it fills Stopped in.
func (s *Server) cameraStatuses() []camera.CameraStatus {
	if s.cameras == nil {
		return nil
	}
	return s.cameras.CameraStatuses()
}

// staticFileHandler serves page URLs directly from the embedded HTML files.
// Keep the original URL intact for request logging and serve legacy bookmarks
// without redirecting back through a potentially cached permanent redirect.
func staticFileHandler(fsys fs.FS, fileServer http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name != "" && !strings.ContainsAny(name, "./") {
			if _, err := fs.Stat(fsys, name+".html"); err == nil {
				r = r.Clone(r.Context())
				r.URL.Path += ".html"
			}
		}

		// Intercept 404s from the file server. We buffer the response so that
		// we can substitute our app-shell page before anything is flushed to
		// the client.
		rr := &bufferedResponseWriter{code: http.StatusOK, header: make(http.Header)}
		fileServer.ServeHTTP(rr, r)
		if rr.code == http.StatusNotFound {
			// Discard the "404 page not found" plain-text body and replace it
			// with a styled app-shell page.
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(appShell404HTML))
			return
		}
		// Flush the buffered response to the real writer.
		for k, vals := range rr.header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}

		// Embedded FS files all have a zero ModTime, so the standard file
		// server emits no Last-Modified or ETag and no caching middleware
		// runs. iOS WebKit then falls back to heuristic freshness and serves
		// a stale app.js indefinitely, so a deploy never reaches the device.
		// Derive a content ETag from the buffered body and force revalidation.
		if rr.code == http.StatusOK && len(rr.body) > 0 {
			sum := sha256.Sum256(rr.body)
			etag := `"` + hex.EncodeToString(sum[:16]) + `"`
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", "no-cache")
			if match := r.Header.Get("If-None-Match"); match != "" && etagMatches(match, etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}

		w.WriteHeader(rr.code)
		_, _ = w.Write(rr.body)
	})
}

// etagMatches reports whether an If-None-Match header value satisfies the
// current ETag. It handles comma-separated lists, the "*" wildcard, and a
// weak-validator ("W/") prefix on either side.
func etagMatches(ifNoneMatch, etag string) bool {
	strip := func(s string) string {
		return strings.TrimPrefix(strings.TrimSpace(s), "W/")
	}
	want := strip(etag)
	for _, tok := range strings.Split(ifNoneMatch, ",") {
		tok = strip(tok)
		if tok == "*" || tok == want {
			return true
		}
	}
	return false
}

// bufferedResponseWriter captures the entire response (status + body) so the
// caller can inspect it before deciding whether to pass it through or replace it.
type bufferedResponseWriter struct {
	header http.Header
	body   []byte
	code   int
}

func (b *bufferedResponseWriter) Header() http.Header  { return b.header }
func (b *bufferedResponseWriter) WriteHeader(code int) { b.code = code }
func (b *bufferedResponseWriter) Write(p []byte) (int, error) {
	b.body = append(b.body, p...)
	return len(p), nil
}

// appShell404HTML is an app-shell page returned for unknown paths so that the
// user sees the Vedetta navigation rather than the bare Go default 404.
const appShell404HTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0, viewport-fit=cover">
  <title>Page not found - Vedetta</title>
  <link rel="stylesheet" href="/style.css">
  <meta name="theme-color" content="#0a0e14">
  <link rel="icon" type="image/svg+xml" href="/favicon.svg">
</head>
<body>
  <nav class="topnav" role="navigation" aria-label="Main">
    <a href="/" class="topnav-brand" aria-label="Vedetta home">
      <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7S2 12 2 12z"/><circle cx="12" cy="12" r="3"/></svg>
      <span>vedetta</span>
    </a>
    <div class="topnav-links">
      <a href="/">Dashboard</a>
      <a href="/events">Events</a>
      <a href="/recordings">Recordings</a>
      <a href="/settings">Settings</a>
    </div>
  </nav>
  <main class="main-content" style="display:flex;align-items:center;justify-content:center;min-height:calc(100vh - var(--nav-h,52px))">
    <div class="card" style="text-align:center;padding:2.5rem 3rem;max-width:420px">
      <div style="font-size:3rem;margin-bottom:1rem">404</div>
      <h1 style="font-size:var(--text-lg,1.25rem);margin-bottom:.5rem">Page not found</h1>
      <p style="color:var(--text-secondary,#8b95a5);margin-bottom:1.5rem">The page you requested does not exist.</p>
      <a href="/" class="btn btn-primary">Go to Dashboard</a>
    </div>
  </main>
</body>
</html>`

// serverError logs the underlying error with request context and returns a
// generic 500 to the client. Internal details (raw SQLite errors, file paths,
// schema names) stay in the server log and are never leaked in the response.
func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.serverErrorMsg(w, r, err, "internal server error")
}

// serverErrorMsg behaves like serverError but lets the caller supply a
// meaningful, non-sensitive client message (e.g. "embedding failed"). The
// raw error is logged server-side and never written to the response body.
func (s *Server) serverErrorMsg(w http.ResponseWriter, r *http.Request, err error, clientMsg string) {
	s.logRequestError(r, err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": clientMsg})
}

// serverErrorText is the text/plain analogue of serverError for HTML partial
// handlers that respond via http.Error rather than JSON. The raw error stays
// in the server log; the client sees only a generic message.
func (s *Server) serverErrorText(w http.ResponseWriter, r *http.Request, err error) {
	s.logRequestError(r, err)
	http.Error(w, "internal server error", http.StatusInternalServerError)
}

// logRequestError records a failed request with method/path context, tolerating
// a nil request (some call sites are in closures without a request in scope).
func (s *Server) logRequestError(r *http.Request, err error) {
	method, path := "", ""
	if r != nil {
		method, path = r.Method, r.URL.Path
	}
	slog.Error("request failed", "method", method, "path", path, "error", err)
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		slog.Error("failed to write JSON response", "error", err)
	}
}
