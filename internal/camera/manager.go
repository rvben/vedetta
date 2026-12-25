package camera

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/rtsp"
	"github.com/rvben/vedetta/internal/safepath"
)

const (
	// cameraStopTimeout bounds how long a stop waits for a camera to finish.
	// A camera wedged in a blocking read must not hold up the caller, which is
	// usually an HTTP request.
	cameraStopTimeout = 5 * time.Second
)

// ErrCameraStillStopping is returned by StartCamera while the goroutines of the
// camera's previous run are still finishing after a stop that timed out.
var ErrCameraStillStopping = errors.New("still stopping, try again shortly")

// CameraStartHook runs when a camera starts, receiving that camera's own
// context. Work started from it is cancelled when the camera is stopped.
type CameraStartHook func(ctx context.Context, name string)

// runningCamera is the live state of one started camera.
type runningCamera struct {
	ctx     context.Context
	cancel  context.CancelFunc
	stopped <-chan struct{}
}

// Manager manages all camera streams.
type Manager struct {
	cameras map[string]*Camera
	// running holds one entry per started camera. It carries the camera's own
	// context so per-camera background work can be bound to that camera's
	// lifetime, and a stopped channel so a stop can wait for the camera to
	// have actually finished.
	running map[string]*runningCamera
	// draining holds the stopped channel of a camera whose stop timed out,
	// until that channel closes. Its goroutines still use the camera's
	// tracker, motion state and frame cache, so the camera cannot be started
	// again before they are gone.
	draining        map[string]<-chan struct{}
	startHooks      []CameraStartHook
	order           []string // config-file order
	sceneStore      SceneStore
	detector        *detect.Detector
	motionCfg       config.MotionConfig
	events          chan<- Event
	eventEnds       chan<- EventEnd
	presenceEvents  chan<- PresenceEvent
	hub             *rtsp.Hub
	snapshotPath    string
	snapshotQuality int
	recording       config.RecordingConfig
	faceRecognizer  *detect.FaceRecognizer
	faceEvents      chan<- FaceEvent
	motionActivity  chan<- MotionActivity
	detections      chan<- DetectionFrame
	mu              sync.RWMutex
	faceMu          sync.Mutex // serializes UpdateFaceRecognition
}

func NewManager(configs []config.CameraConfig, detector *detect.Detector, motion config.MotionConfig, events chan<- Event, eventEnds chan<- EventEnd, presenceEvents chan<- PresenceEvent, hub *rtsp.Hub, snapshotPath string, snapshotQuality int, recording config.RecordingConfig, faceRecognizer *detect.FaceRecognizer, faceEvents chan<- FaceEvent, motionActivity chan<- MotionActivity, detections chan<- DetectionFrame) *Manager {
	m := &Manager{
		cameras:         make(map[string]*Camera),
		running:         make(map[string]*runningCamera),
		detector:        detector,
		motionCfg:       motion,
		events:          events,
		eventEnds:       eventEnds,
		presenceEvents:  presenceEvents,
		hub:             hub,
		snapshotPath:    snapshotPath,
		snapshotQuality: snapshotQuality,
		recording:       recording,
		faceRecognizer:  faceRecognizer,
		faceEvents:      faceEvents,
		motionActivity:  motionActivity,
		detections:      detections,
	}

	for _, cfg := range configs {
		if !cfg.IsEnabled() {
			continue
		}
		// A duplicate name would overwrite the first camera while leaving a
		// second entry in the start order, so the same camera would be started
		// twice and the first configuration silently discarded.
		if _, exists := m.cameras[cfg.Name]; exists {
			slog.Error("duplicate camera name in configuration, ignoring the later entry", "name", cfg.Name)
			continue
		}
		cam := NewCamera(cfg, detector, motion, events, eventEnds, presenceEvents, hub, snapshotPath, snapshotQuality, recording, faceRecognizer, faceEvents, motionActivity, detections)
		m.cameras[cfg.Name] = cam
		m.order = append(m.order, cfg.Name)
	}

	return m
}

// Start launches each active camera. The RTSP hub paces new connections.
func (m *Manager) Start(ctx context.Context, stoppedCameras map[string]bool) {
	m.mu.RLock()
	order := append([]string(nil), m.order...)
	m.mu.RUnlock()

	for _, name := range order {
		if stoppedCameras[name] {
			slog.Info("skipping stopped camera", "name", name)
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if err := m.StartCamera(ctx, name); err != nil {
			slog.Error("camera failed to start", "name", name, "error", err)
		}
	}
}

// UpdateFaceRecognition turns face recognition on when an enabled zone of any
// camera uses it, and off otherwise. Call it after changing a camera's zones.
func (m *Manager) UpdateFaceRecognition() {
	// Held across reading the zones and applying the result, so that of two
	// concurrent zone edits the later one decides.
	m.faceMu.Lock()
	defer m.faceMu.Unlock()
	if m.faceRecognizer == nil {
		return
	}
	m.faceRecognizer.SetEnabled(m.wantsFaceRecognition())
}

func (m *Manager) wantsFaceRecognition() bool {
	for _, name := range m.ListCameras() {
		cam := m.GetCamera(name)
		if cam == nil {
			continue
		}
		for _, zone := range cam.Zones() {
			if zone.Enabled && zone.FaceRecognition {
				return true
			}
		}
	}
	return false
}

func (m *Manager) GetCamera(name string) *Camera {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cameras[name]
}

func (m *Manager) ListCameras() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]string(nil), m.order...)
}

// RunningCameraDetectURLs returns the DetectURL of every currently-running
// (not stopped) camera, in config order. A camera is running iff it has an
// active cancel func, mirroring CameraStatuses. Used to keep each running
// camera's live-HLS sub-stream consumer warm.
func (m *Manager) RunningCameraDetectURLs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	urls := make([]string, 0, len(m.order))
	for _, name := range m.order {
		if _, running := m.running[name]; !running {
			continue
		}
		if cam, ok := m.cameras[name]; ok {
			urls = append(urls, cam.DetectURL())
		}
	}
	return urls
}

// HoldStoppedStreams disconnects the streams of every stopped camera and keeps
// them disconnected, so no viewer can bring a stopped camera back on. A stream
// that a running camera shares stays connected. Which cameras run is read under
// the same lock, so that no camera can start in between and be held.
func (m *Manager) HoldStoppedStreams() {
	if m.hub == nil {
		return
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	inUse := make(map[string]bool, 2*len(m.running))
	for name := range m.running {
		if cam, ok := m.cameras[name]; ok {
			inUse[cam.DetectURL()] = true
			inUse[cam.RecordURL()] = true
		}
	}
	for _, cam := range m.cameras {
		for _, url := range []string{cam.DetectURL(), cam.RecordURL()} {
			if !inUse[url] {
				m.hub.Hold(url)
			}
		}
	}
}

// CameraStatuses returns the status of all managed cameras in config-file order.
func (m *Manager) CameraStatuses() []CameraStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()

	statuses := make([]CameraStatus, 0, len(m.order))
	for _, name := range m.order {
		if cam, ok := m.cameras[name]; ok {
			st := cam.Status()
			_, running := m.running[name]
			st.Stopped = !running
			// Stopped and Sleeping are mutually exclusive. Camera.Status sets
			// Sleeping from OnDemand plus the absence of frames, which a stopped
			// camera also satisfies; only the manager knows the difference between
			// a battery camera resting between events and one an operator turned
			// off, so it resolves the overlap here rather than leaving every
			// consumer to order the two states itself.
			if st.Stopped {
				st.Sleeping = false
			}
			statuses = append(statuses, st)
		}
	}
	return statuses
}

// AddCamera adds a new camera to the manager at runtime. If a camera with the
// same name already exists, the call is a no-op.
func (m *Manager) AddCamera(cfg config.CameraConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.cameras[cfg.Name]; exists {
		slog.Warn("camera already exists, not adding it again", "name", cfg.Name)
		return
	}
	cam := NewCamera(cfg, m.detector, m.motionCfg, m.events, m.eventEnds, m.presenceEvents,
		m.hub, m.snapshotPath, m.snapshotQuality, m.recording,
		m.faceRecognizer, m.faceEvents, m.motionActivity, m.detections)
	m.cameras[cfg.Name] = cam
	m.order = append(m.order, cfg.Name)
}

// StartCamera starts the named camera with its own derived context and runs
// every registered start hook against it. A camera has one set of goroutines
// at a time: the start is refused while the camera runs, and while a previous
// run that outlived its stop is still finishing.
func (m *Manager) StartCamera(ctx context.Context, name string) error {
	m.mu.Lock()
	cam, ok := m.cameras[name]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("camera %q not found", name)
	}
	if _, alreadyRunning := m.running[name]; alreadyRunning {
		m.mu.Unlock()
		return fmt.Errorf("camera %q is already running", name)
	}
	if previous, ok := m.draining[name]; ok {
		select {
		case <-previous:
			delete(m.draining, name)
		default:
			m.mu.Unlock()
			return fmt.Errorf("camera %q: %w", name, ErrCameraStillStopping)
		}
	}

	if m.hub != nil {
		m.hub.Release(cam.DetectURL())
		m.hub.Release(cam.RecordURL())
	}
	camCtx, camCancel := context.WithCancel(ctx)
	cam.sceneStore = m.sceneStore
	stopped := cam.Start(camCtx)
	m.running[name] = &runningCamera{ctx: camCtx, cancel: camCancel, stopped: stopped}
	hooks := append([]CameraStartHook(nil), m.startHooks...)
	m.mu.Unlock()

	// Hooks run outside the lock: they start per-camera background work that
	// may call back into the manager.
	for _, hook := range hooks {
		hook(camCtx, name)
	}
	return nil
}

// OnCameraStart registers fn to run each time a camera starts, with that
// camera's own context. Background work started from fn is therefore cancelled
// when that camera is stopped, instead of living until the process exits.
// Cameras that are already running when fn is registered get an immediate call,
// so registration order does not decide whether a camera is covered.
func (m *Manager) OnCameraStart(fn CameraStartHook) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	m.startHooks = append(m.startHooks, fn)
	type startedCamera struct {
		name string
		ctx  context.Context
	}
	existing := make([]startedCamera, 0, len(m.running))
	for name, run := range m.running {
		existing = append(existing, startedCamera{name: name, ctx: run.ctx})
	}
	m.mu.Unlock()

	for _, cam := range existing {
		fn(cam.ctx, cam.name)
	}
}

// StopCamera cancels the named camera and waits, bounded, for its goroutines
// to finish. Returning before the camera has stopped would let a caller restart
// it, or report it stopped, while its old RTSP consumer is still attached.
func (m *Manager) StopCamera(name string) error {
	m.mu.Lock()
	if _, ok := m.cameras[name]; !ok {
		m.mu.Unlock()
		return fmt.Errorf("camera %q not found", name)
	}
	run, ok := m.running[name]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("camera %q is already stopped", name)
	}
	delete(m.running, name)
	// The run is draining from the moment it leaves running, in the same
	// critical section, so a start that arrives while this stop is still
	// waiting is refused too.
	if m.draining == nil {
		m.draining = make(map[string]<-chan struct{})
	}
	draining := run.stopped
	m.draining[name] = draining
	m.mu.Unlock()

	// The wait happens outside the lock so one unresponsive camera cannot block
	// every other manager operation while it drains.
	run.cancel()
	select {
	case <-run.stopped:
		m.mu.Lock()
		if m.draining[name] == draining {
			delete(m.draining, name)
		}
		m.mu.Unlock()
	case <-time.After(cameraStopTimeout):
		slog.Warn("camera did not stop within the timeout; it cannot be started again until it has",
			"camera", name, "timeout", cameraStopTimeout)
	}
	return nil
}

// IsStopped returns true when the named camera exists but has no active context.
// Returns false for unknown camera names.
func (m *Manager) IsStopped(name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, exists := m.cameras[name]; !exists {
		return false
	}
	_, running := m.running[name]
	return !running
}

// SubmitDoorbellPress synthesizes a doorbell event for the named camera and
// injects it into the event pipeline. It selects an already-scored visitor
// image from the preceding two seconds, falling back to the latest main-stream
// frame or detection frame when no suitable visitor image is available.
// Returns the event ID and true on success,
// or an empty string and false when the camera is unknown or has no frame yet.
func (m *Manager) SubmitDoorbellPress(cameraName string) (string, bool) {
	cam := m.GetCamera(cameraName)
	if cam == nil {
		return "", false
	}

	now := time.Now()
	rgba, preview := cam.doorbellFrame(now)
	if rgba == nil {
		return "", false
	}

	eventID := fmt.Sprintf("%s-doorbell-%d", cameraName, now.UnixMilli())

	bounds := rgba.Bounds()
	w, h := bounds.Dx(), bounds.Dy()

	snapPath, err := safepath.Join(m.snapshotPath, cameraName, safepath.FileComponent(eventID)+".jpg")
	if err != nil {
		slog.Error("invalid doorbell snapshot path", "camera", cameraName, "event", eventID, "error", err)
		snapPath = ""
	}

	ev := Event{
		ID:               eventID,
		CameraName:       cameraName,
		Label:            "doorbell",
		Kind:             EventKindDoorbell,
		Category:         CategoryAlert,
		Score:            1.0,
		Box:              [4]int{0, 0, w, h},
		Timestamp:        now,
		SnapshotImage:    rgba,
		NotificationJPEG: preview,
		SnapshotPath:     snapPath,
	}

	select {
	case m.events <- ev:
	default:
		slog.Warn("doorbell event dropped: events channel full", "camera", cameraName)
		return "", false
	}

	if url := cam.config.Doorbell.WebhookURL; url != "" {
		go fireDoorbellWebhook(url, cameraName, eventID, "")
	}

	if m.faceRecognizer != nil {
		fr := m.faceRecognizer
		fe := m.faceEvents
		go func() {
			results := fr.DetectAndEmbed(rgba, [4]int{0, 0, w, h})
			if len(results) == 0 {
				return
			}
			fev := FaceEvent{
				Camera:  cameraName,
				EventID: eventID,
				Results: results,
				Kind:    EventKindDoorbell,
			}
			select {
			case fe <- fev:
			default:
				slog.Warn("doorbell face event dropped: faceEvents channel full", "camera", cameraName)
			}
		}()
	}

	return eventID, true
}

// SetSceneStore configures persistence before cameras start.
func (m *Manager) SetSceneStore(store SceneStore) { m.sceneStore = store }

// RefreshFeedback coalesces edits until the detector's worker reads them.
func (m *Manager) RefreshFeedback(name string) {
	if c := m.GetCamera(name); c != nil {
		select {
		case c.refreshFeedback <- struct{}{}:
		default:
		}
	}
}
