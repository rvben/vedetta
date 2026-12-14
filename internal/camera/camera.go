package camera

import (
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/cry"
	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/metrics"
	"github.com/rvben/vedetta/internal/rtsp"
	"github.com/rvben/vedetta/internal/safepath"
	"github.com/rvben/vedetta/internal/snapshot"
)

// Event represents a detected object event from a camera.
type Event struct {
	ID                string      `json:"id"`
	CameraName        string      `json:"camera"`
	Label             string      `json:"label"`
	Score             float32     `json:"score"`
	TrackID           int         `json:"track_id"`
	Box               [4]int      `json:"box"` // x1, y1, x2, y2
	Timestamp         time.Time   `json:"timestamp"`
	EndTime           time.Time   `json:"end_time,omitempty"` // when the tracked object left the frame
	SnapshotPath      string      `json:"snapshot_path,omitempty"`
	SnapshotAvailable bool        `json:"snapshot_available"`
	ClipPath          string      `json:"clip_path,omitempty"`
	ClipAvailable     bool        `json:"clip_available"`
	ZoneName          string      `json:"zone_name,omitempty"`
	ObjectName        string      `json:"object_name,omitempty"`
	SubLabel          string      `json:"sub_label,omitempty"`
	Kind              string      `json:"kind"`                  // "object" (default) or "doorbell"
	AnsweredAt        time.Time   `json:"answered_at,omitempty"` // doorbell rings: when acknowledged (zero = unanswered)
	AnsweredBy        string      `json:"answered_by,omitempty"` // doorbell rings: who acknowledged
	Category          string      `json:"category,omitempty"`    // "alert" (notify) or "detection" (low priority)
	SnapshotImage     *image.RGBA `json:"-"`                     // clean frame for disk/embeddings
	NotificationJPEG  []byte      `json:"-"`                     // immutable, bounded inline notification attachment
	AnnotatedImage    *image.RGBA `json:"-"`                     // annotated frame for MQTT display

	// Only the tracker and event processor share these lifecycle fields.
	VehicleMotion       *VehicleMotion `json:"-"`
	PreviousDetectionID string         `json:"-"`
}

// WithoutImages returns a copy for consumers that need only event metadata.
// The original keeps its frames and inline preview for image processing.
func (e Event) WithoutImages() Event {
	e.SnapshotImage = nil
	e.AnnotatedImage = nil
	e.NotificationJPEG = nil
	return e
}

// Event categories set review/notification priority: alerts are noteworthy
// (people, animals, and vehicles that are actually traveling); detections are
// low-priority (a parked/stationary vehicle, including one re-detected after a
// restart). Consumers (MQTT/Home Assistant, the dashboard) use this to avoid
// alert fatigue without ever hiding an event.
const (
	CategoryAlert     = "alert"
	CategoryDetection = "detection"
)

// Event kinds distinguish ordinary detection events from doorbell rings. A ring
// is injected directly into the event pipeline rather than produced by the
// detector, and is exempt from the per-(camera,label,zone) cooldown.
const (
	EventKindObject   = "object"
	EventKindDoorbell = "doorbell"
	EventKindCry      = "cry"
)

// stationaryTierLabels are the labels whose events drop to the detection tier
// while the object has not moved. Motor vehicles dominate the parked-object
// case; people and animals are always alerts because a stationary person is
// security-relevant.
var stationaryTierLabels = map[string]bool{
	"car":        true,
	"truck":      true,
	"bus":        true,
	"motorcycle": true,
}

// eventCategory classifies an event by review/notification priority. A vehicle
// that has not moved (parked) is a detection; everything else is an alert.
func eventCategory(label string, moved bool) string {
	if stationaryTierLabels[label] && !moved {
		return CategoryDetection
	}
	return CategoryAlert
}

type confirmedTrack struct {
	eventID string
	motion  *VehicleMotion
}

// VehicleMotion links the camera's first qualifying movement to the event
// processor's decision to close or decline the parked detection.
type VehicleMotion struct {
	deadline time.Time
	state    atomic.Uint32
}

const (
	vehicleParked uint32 = iota
	vehicleMoved
	vehicleClosed
)

// NewVehicleMotion fixes the deadline before the event enters the queue.
func NewVehicleMotion(deadline time.Time) *VehicleMotion {
	return &VehicleMotion{deadline: deadline}
}

// MarkMoved reports whether the existing event covers this movement.
// Once recorded, movement stays with that event even after its timeout.
func (m *VehicleMotion) MarkMoved() bool {
	if m.state.Load() == vehicleParked && !time.Now().After(m.deadline) {
		m.state.CompareAndSwap(vehicleParked, vehicleMoved)
	}
	return m.state.Load() == vehicleMoved
}

// Finish closes the observation window and reports whether the vehicle moved.
func (m *VehicleMotion) Finish() bool {
	m.state.CompareAndSwap(vehicleParked, vehicleClosed)
	return m.state.Load() == vehicleMoved
}

// Discard detaches a track whose start was suppressed or failed to persist.
func (m *VehicleMotion) Discard() {
	m.state.Store(vehicleClosed)
}

// EventEnd signals that a tracked object has left the frame.
type EventEnd struct {
	EventID    string
	CameraName string
	EndTime    time.Time
}

// MotionActivity carries per-minute motion intensity for timeline display.
type MotionActivity struct {
	CameraName string
	Bucket     time.Time
	Score      float64
}

// FaceEvent carries face detection results from the camera detection loop.
type FaceEvent struct {
	Camera  string
	EventID string
	Results []detect.FaceResult
	// Kind is the event kind that triggered face recognition (e.g. EventKindDoorbell).
	// Zero value means a standard object-detection event.
	Kind string
}

// DetectionBox is a single tracked object for the live overlay.
// Coords are normalized (0..1) against the detector frame.
type DetectionBox struct {
	Label   string  `json:"label"`
	Score   float32 `json:"score"`
	TrackID int     `json:"track_id"`
	Name    string  `json:"name,omitempty"` // user-assigned object name when this track has been re-IDed
	X1      float32 `json:"x1"`
	Y1      float32 `json:"y1"`
	X2      float32 `json:"x2"`
	Y2      float32 `json:"y2"`
}

// DetectionFrame is a snapshot of currently tracked objects for a camera,
// emitted once per detector run for use by the live bounding-box overlay.
type DetectionFrame struct {
	Camera    string         `json:"camera"`
	Timestamp time.Time      `json:"ts"`
	Boxes     []DetectionBox `json:"boxes"`
}

// Camera manages a single RTSP camera stream.
type Camera struct {
	cry                *cry.Monitor
	config             config.CameraConfig
	detector           *detect.Detector
	tracker            *detect.Tracker
	motionDetector     *detect.MotionDetector
	events             chan<- Event
	eventEnds          chan<- EventEnd
	presenceEvents     chan<- PresenceEvent
	hub                *rtsp.Hub
	eventSnapDir       string
	eventSnapQuality   int
	latestSnapshotPath string
	snapConsumer       *media.SnapshotConsumer
	doorbellSnapshots  *doorbellSnapshots
	// reattachInterval overrides consumerReattachInterval. Zero means the
	// production interval; only tests set it.
	reattachInterval     time.Duration
	detectConsumer       *media.DetectConsumer // set while the detect goroutine is running
	detectEnabled        bool
	motionMinRegionScore float64
	motionActivity       chan<- MotionActivity
	motionBucketTime     time.Time
	motionBucketMax      float64
	// lastDetectAt is when detection (YOLO) last ran. Accessed only on the
	// detect goroutine; drives periodic re-confirmation of stationary objects.
	lastDetectAt time.Time

	// detectRGB is the detection goroutine's own RGB24 copy of the frame it is
	// working on, filled on demand. Only that goroutine touches it.
	detectRGB []byte

	mu sync.RWMutex
	// The latest frame, guarded by mu. A frame from the detection stream is
	// kept as it arrives, in rawPlanes, and rawFrame holds its RGB24 pixels only
	// once a reader has asked for them (rawStale says it does not yet). A frame
	// from elsewhere, such as the snapshot cached on disk, is RGB24 from the
	// start. Readers go through rgbFrameLocked. rawSeq counts the frames taken
	// from the detection stream.
	rawFrame         []byte
	rawPlanes        media.RawFrame
	rawStale         bool
	rawSeq           uint64
	frameW, frameH   int
	lastMotion       time.Time
	lastFrameTime    time.Time
	lastSnapshotSave time.Time
	snapshotPending  bool
	writeCache       func(*image.RGBA, string, int, time.Time) error
	// cachedSnapshotTime is the mtime of the snapshot loaded from disk at
	// startup. It dates the last-known frame for a camera that has not yet
	// decoded a live frame this session (e.g. just after a restart) so the UI
	// can show "last seen". It is deliberately separate from lastFrameTime so a
	// stale disk frame never counts toward IsOnline.
	cachedSnapshotTime time.Time
	confirmedTracks    map[int]confirmedTrack
	maxEventDuration   time.Duration
	trackNames         map[int]string // trackID → display name (from re-ID match or click-to-name); guarded by mu

	zones           []Zone
	presenceTracker *PresenceTracker

	faceRecognizer *detect.FaceRecognizer
	faceEvents     chan<- FaceEvent
	faceProcessed  map[int]time.Time
	detections     chan<- DetectionFrame
	degradedReason string

	// reconnects is the cumulative RTSP reconnect count for this camera. The
	// camera outlives its rtsp.Source objects (stop/start removes the source
	// from the hub and creates a fresh one with a zeroed counter), so the
	// monotonic total lives here. Each source feeds it via SetReconnectSink.
	reconnects atomic.Int64

	// testOnlineOverride forces IsOnline to return the given value regardless
	// of hub state. Set via SetTestOnline in tests only; nil in production.
	testOnlineOverride *bool
}

// CameraStatus represents the current status of a camera.
type CameraStatus struct {
	Cry       *cry.Status `json:"cry,omitempty"`
	Name      string      `json:"name"`
	Online    bool        `json:"online"`
	HasMotion bool        `json:"has_motion"`
	LastFrame time.Time   `json:"last_frame"`
	// LastSeen dates the last-known frame still available to display (live
	// decode time, or the cached disk snapshot's mtime after a restart). Unlike
	// LastFrame it is non-zero for an offline camera whose only frame came from
	// disk, so the dashboard can caption offline tiles with "last seen".
	LastSeen       time.Time `json:"last_seen"`
	Degraded       bool      `json:"degraded"`
	DegradedReason string    `json:"degraded_reason,omitempty"`
	PTZ            bool      `json:"ptz"`
	Stopped        bool      `json:"stopped"`
	SourceFPS      float64   `json:"source_fps"`
	// Sleeping distinguishes an on-demand camera resting between events from one
	// that is genuinely unreachable. Both are Online=false, because no frames are
	// arriving and that is the honest reading, but only the latter is a fault
	// worth alerting on. Always false for a normal mains-powered camera, whose
	// stream really should be there.
	Sleeping bool `json:"sleeping"`
	// LastConnected dates the last time this camera's RTSP source reached PLAY.
	// Omitted when it has not connected since Vedetta started, which is a
	// different fact from a zero time and must not be rendered as an age.
	//
	// For an on-demand camera this is the only signal separating one napping
	// between events from one that has been unplugged or removed from its
	// bridge: both answer "no such stream" indefinitely, so a stale timestamp
	// here is the whole warning.
	LastConnected time.Time `json:"last_connected,omitempty"`
	// StreamError carries the most recent RTSP connection failure when it is
	// something other than the stream not being published, with credentials
	// redacted. Empty while connected, and empty for an on-demand camera
	// resting between events, because that is not a fault.
	StreamError string `json:"stream_error,omitempty"`
}

func NewCamera(cfg config.CameraConfig, detector *detect.Detector, motion config.MotionConfig, events chan<- Event, eventEnds chan<- EventEnd, presenceEvents chan<- PresenceEvent, hub *rtsp.Hub, snapshotPath string, snapshotQuality int, recording config.RecordingConfig, faceRecognizer *detect.FaceRecognizer, faceEvents chan<- FaceEvent, motionActivity chan<- MotionActivity, detections chan<- DetectionFrame) *Camera {
	if snapshotQuality <= 0 {
		snapshotQuality = 85
	}
	latestSnapshotPath, err := safepath.Join(recording.Path, cfg.Name, "latest.jpg")
	if err != nil {
		slog.Error("invalid latest snapshot path", "camera", cfg.Name, "error", err)
	}
	cam := &Camera{
		config:               cfg,
		maxEventDuration:     recording.MaxEventDuration,
		detector:             detector,
		tracker:              detect.NewTracker(30, 3),
		motionDetector:       detect.NewMotionDetector(motion.PixelThreshold, motion.MinArea, motion.BackgroundAlpha),
		events:               events,
		eventEnds:            eventEnds,
		presenceEvents:       presenceEvents,
		hub:                  hub,
		eventSnapDir:         snapshotPath,
		eventSnapQuality:     snapshotQuality,
		latestSnapshotPath:   latestSnapshotPath,
		detectEnabled:        cfg.DetectEnabled(),
		motionMinRegionScore: motion.MinRegionScore,
		motionActivity:       motionActivity,
		confirmedTracks:      make(map[int]confirmedTrack),
		trackNames:           make(map[int]string),
		presenceTracker:      NewPresenceTracker(),
		faceRecognizer:       faceRecognizer,
		faceEvents:           faceEvents,
		faceProcessed:        make(map[int]time.Time),
		detections:           detections,
	}
	if cfg.Doorbell.Enabled {
		cam.doorbellSnapshots = newDoorbellSnapshots(detector, faceRecognizer)
	}
	if cam.detectEnabled && !detector.Available() {
		cam.degradedReason = "object detector unavailable"
	}
	// Route reconnects on both streams into this camera's monotonic counter at
	// construction, before any subsystem can open the streams. Continuous
	// recording opens the record source during startup (ahead of the camera's
	// own goroutines), so registering here rather than in Start ensures no
	// early reconnect is missed. The Hub re-wires the sink onto sources created
	// or recreated later, so this single registration covers the source's whole
	// lifetime, including stop/start churn.
	if hub != nil {
		hub.RegisterReconnectSink(cam.DetectURL(), &cam.reconnects)
		hub.RegisterReconnectSink(cam.RecordURL(), &cam.reconnects)
	}
	return cam
}

// broadcastDetections sends a snapshot of the current tracked objects onto
// the detections channel for the live-overlay SSE hub. Non-blocking: drops
// the frame if the channel is full or nil.
func (c *Camera) broadcastDetections(tracked []detect.TrackedObject, w, h int) {
	if c.detections == nil || w <= 0 || h <= 0 {
		return
	}
	boxes := make([]DetectionBox, len(tracked))
	fw := float32(w)
	fh := float32(h)
	c.mu.RLock()
	for i, obj := range tracked {
		boxes[i] = DetectionBox{
			Label:   obj.Label,
			Score:   obj.Score,
			TrackID: obj.TrackID,
			Name:    c.trackNames[obj.TrackID],
			X1:      float32(obj.Box[0]) / fw,
			Y1:      float32(obj.Box[1]) / fh,
			X2:      float32(obj.Box[2]) / fw,
			Y2:      float32(obj.Box[3]) / fh,
		}
	}
	c.mu.RUnlock()
	frame := DetectionFrame{
		Camera:    c.config.Name,
		Timestamp: time.Now(),
		Boxes:     boxes,
	}
	select {
	case c.detections <- frame:
	default:
	}
}

// SetTrackName attaches a display name to a live track so subsequent overlay
// frames render it as a known object. Called from the central event loop after
// re-ID matching, and from the click-to-name API handler. Safe to call from
// any goroutine; a no-op once the track is deleted.
func (c *Camera) SetTrackName(trackID int, name string) {
	if name == "" {
		return
	}
	c.mu.Lock()
	c.trackNames[trackID] = name
	c.mu.Unlock()
}

// SetZones replaces the camera's zone list and returns the old zones.
func (c *Camera) SetZones(zones []Zone) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.zones = zones
}

// Zones returns the current zones for this camera.
func (c *Camera) Zones() []Zone {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]Zone(nil), c.zones...)
}

// PresenceTracker returns the camera's presence tracker for API access.
func (c *Camera) PresenceTracker() *PresenceTracker {
	return c.presenceTracker
}

func (c *Camera) Name() string {
	return c.config.Name
}

// DoorbellEnabled reports whether this camera is configured as a doorbell, so
// callers can decide whether to start doorbell-specific background work.
func (c *Camera) DoorbellEnabled() bool {
	return c.config.Doorbell.Enabled
}

func (c *Camera) DetectURL() string {
	return c.config.URL
}

func (c *Camera) RecordURL() string {
	if c.config.RecordURL != "" {
		return c.config.RecordURL
	}
	return c.config.URL
}

// Reconnects returns the cumulative number of times this camera's RTSP
// source(s) have lost an established connection. The count is monotonic across
// camera stop/start: sources feed this counter via SetReconnectSink, so it
// survives the source being removed from the hub and recreated.
func (c *Camera) Reconnects() int64 {
	return c.reconnects.Load()
}

// rgbFrameLocked returns the RGB24 pixels of the latest frame, converting it
// first when no reader has asked since it arrived, and nil when there is no
// frame. The caller holds mu for writing and does not keep the slice past
// the unlock.
func (c *Camera) rgbFrameLocked() []byte {
	if c.rawStale {
		c.rawFrame = c.rawPlanes.RGB24(c.rawFrame)
		c.rawStale = false
	}
	return c.rawFrame
}

// LastSnapshot converts the latest frame to RGBA on demand.
func (c *Camera) LastSnapshot() *image.RGBA {
	c.mu.Lock()
	defer c.mu.Unlock()
	rgb := c.rgbFrameLocked()
	if rgb == nil {
		return nil
	}
	return rawToRGBA(rgb, c.frameW, c.frameH)
}

// LastFrameTime returns the wall-clock time at which the most recent frame was
// decoded. Zero value means no frame has ever been seen.
func (c *Camera) LastFrameTime() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastFrameTime
}

// LastSnapshotTime returns the age of the last-known frame available to show:
// the live decode time when one exists this session, otherwise the mtime of
// the snapshot loaded from disk. Zero value means no frame is available at all.
func (c *Camera) LastSnapshotTime() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.lastFrameTime.IsZero() {
		return c.lastFrameTime
	}
	return c.cachedSnapshotTime
}

// LiveFrame returns the highest-quality recent decoded frame for downstream
// processing (e.g. on-demand OSNet embedding from the live overlay). Prefers
// the main-stream snapshot consumer's full-res frame; falls back to the
// detect-resolution frame when the snap consumer has nothing yet. Returns nil
// if no frame has been decoded.
func (c *Camera) LiveFrame() *image.RGBA {
	if sc := c.snapshotConsumer(); sc != nil {
		if f := sc.LastFrame(); f != nil {
			return f
		}
	}
	return c.LastSnapshot()
}

// snapshotPath returns the path for the cached latest snapshot.
func (c *Camera) snapshotPath() string {
	return c.latestSnapshotPath
}

// loadCachedSnapshot loads the last saved snapshot from disk so offline cameras
// still have an image to show.
func (c *Camera) loadCachedSnapshot() {
	path := c.snapshotPath()
	if path == "" {
		return
	}

	type loaded struct {
		rgb   []byte
		w, h  int
		mtime time.Time
	}
	result := make(chan loaded, 1)
	go func() {
		f, err := os.Open(path)
		if err != nil {
			return
		}
		defer f.Close()

		var mtime time.Time
		if fi, statErr := f.Stat(); statErr == nil {
			mtime = fi.ModTime()
		}

		img, err := jpeg.Decode(f)
		if err != nil {
			slog.Warn("failed to decode cached snapshot", "camera", c.config.Name, "error", err)
			return
		}

		bounds := img.Bounds()
		w, h := bounds.Dx(), bounds.Dy()
		rgb := make([]byte, w*h*3)
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				r, g, b, _ := img.At(x, y).RGBA()
				off := ((y-bounds.Min.Y)*w + (x - bounds.Min.X)) * 3
				rgb[off] = byte(r >> 8)
				rgb[off+1] = byte(g >> 8)
				rgb[off+2] = byte(b >> 8)
			}
		}
		result <- loaded{rgb, w, h, mtime}
	}()

	select {
	case res := <-result:
		c.mu.Lock()
		c.rawFrame = res.rgb
		c.rawStale = false
		c.frameW = res.w
		c.frameH = res.h
		c.cachedSnapshotTime = res.mtime
		c.mu.Unlock()
		slog.Info("loaded cached snapshot", "camera", c.config.Name)
	case <-time.After(cachedSnapshotLoadTimeout):
		slog.Warn("cached snapshot load timed out", "camera", c.config.Name, "path", path)
	}
}

// saveCachedSnapshot gives one writer a private copy of the current frame.
// A stalled volume can block open indefinitely. Keep processing live frames
// without queuing images or starting another writer while that call is stuck.
func (c *Camera) saveCachedSnapshot() {
	path := c.snapshotPath()
	if path == "" {
		return
	}
	c.mu.Lock()
	if c.snapshotPending || time.Since(c.lastSnapshotSave) < 30*time.Second {
		c.mu.Unlock()
		return
	}
	rgb := c.rgbFrameLocked()
	if rgb == nil {
		c.mu.Unlock()
		return
	}
	img := rawToRGBA(rgb, c.frameW, c.frameH)
	c.snapshotPending = true
	captured := c.lastFrameTime
	c.mu.Unlock()

	go func() {
		write := c.writeCache
		if write == nil {
			write = snapshot.SaveCachedSnapshot
		}
		err := write(img, path, 80, captured)
		c.mu.Lock()
		c.snapshotPending = false
		// Throttle only successful captures. A transient failure can retry
		// on the next frame. A long stall uses up the throttle interval.
		if err == nil {
			c.lastSnapshotSave = captured
		}
		c.mu.Unlock()
		if err != nil {
			slog.Warn("failed to save cached snapshot", "camera", c.config.Name, "path", path, "error", err)
		}
	}()
}

// Start returns a channel closed when frame processing and the stream
// consumers have stopped. The camera's single cache writer can outlive a
// stream restart so cancellation never waits on the recordings volume.
func (c *Camera) Start(ctx context.Context) <-chan struct{} {
	slog.Info("starting camera", "name", c.config.Name, "url", rtsp.SanitizeURL(c.config.URL))

	var running sync.WaitGroup
	running.Add(2)
	if c.cry != nil {
		running.Add(1)
		go func() { defer running.Done(); c.runCry(ctx) }()
	}
	if c.doorbellSnapshots != nil {
		running.Add(1)
		go func() {
			defer running.Done()
			c.doorbellSnapshots.run(ctx)
		}()
	}

	// Load the cached snapshot off the start path. Manager.Start calls
	// Camera.Start synchronously inside initSubsystems before the API is
	// marked ready, so a blocking read here (stalled recordings volume)
	// would gate the entire NVR's readiness on one camera's disk I/O.
	go func() {
		defer running.Done()
		c.loadCachedSnapshot()
	}()

	go func() {
		defer running.Done()
		c.readFrames(ctx)
	}()

	stopped := make(chan struct{})
	go func() {
		running.Wait()
		close(stopped)
	}()
	return stopped
}

// readFrames connects to the RTSP stream via the Hub and processes detection frames.
func (c *Camera) readFrames(ctx context.Context) {
	if c.hub == nil {
		return
	}

	w := c.config.Detect.Width
	h := c.config.Detect.Height
	fps := c.config.Detect.FPS

	source := c.hub.GetOrCreateWithTransport(c.config.URL, c.config.RTSPTransport)

	// Wait for the source to connect and provide track info
	var videoTrack *rtsp.TrackInfo
	for {
		videoTrack = source.VideoTrack()
		if videoTrack != nil {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}

	newConsumer := func() (*media.DetectConsumer, bool) {
		dc := media.NewDetectConsumer(c.config.Name, w, h, fps, source.VideoTrack())
		if dc == nil || !dc.Available() {
			return nil, false
		}
		return dc, true
	}

	consumer := media.NewDetectConsumer(c.config.Name, w, h, fps, videoTrack)
	if !consumer.Available() {
		c.setDegraded("detect decoder unavailable")
		return
	}
	source.AddConsumer(consumer)
	c.mu.Lock()
	c.detectConsumer = consumer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.detectConsumer = nil
		c.mu.Unlock()
	}()
	// Unregister from the source before releasing decoder resources so the
	// fan-out stops delivering to this consumer first. Close still fences any
	// in-flight OnVideoRTP via the consumer's decMu, but removing first narrows
	// the window. Deferred calls run LIFO, so Close is registered before
	// RemoveConsumer to make RemoveConsumer run first. Both read the variable
	// rather than the value bound when the defer ran, because the consumer is
	// replaced if the source ever detaches it.
	defer func() { consumer.Close() }()
	defer func() { source.RemoveConsumer(consumer) }()

	// Attach snapshot consumer to the main (high-res) stream for event snapshots
	c.startSnapshotConsumer(ctx)

	defer c.flushMotionBucket()

	reattach := time.NewTicker(c.reattachEvery())
	defer reattach.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-consumer.Frames():
			c.processFrame(frame)
			// processFrame copies what it keeps, so the pixels can carry the
			// next frame.
			consumer.Recycle(frame.Data)
		case <-reattach.C:
			next, replaced := rtsp.ReattachIfDetached(source, consumer, newConsumer)
			if !replaced {
				continue
			}
			slog.Warn("detect consumer was detached, rebuilt it",
				"camera", c.config.Name)
			old := consumer
			consumer = next
			c.mu.Lock()
			c.detectConsumer = next
			c.mu.Unlock()
			old.Close()
		}
	}
}

func (c *Camera) flushMotionBucket() {
	if c.motionActivity == nil || c.motionBucketTime.IsZero() || c.motionBucketMax <= 0 {
		return
	}
	select {
	case c.motionActivity <- MotionActivity{
		CameraName: c.config.Name,
		Bucket:     c.motionBucketTime,
		Score:      c.motionBucketMax,
	}:
	default:
	}
}

// startSnapshotConsumer attaches a decoder to the main stream that caches
// the latest full-resolution frame for use in event snapshots.
func (c *Camera) startSnapshotConsumer(ctx context.Context) {
	recordURL := c.RecordURL()
	if recordURL == c.config.URL {
		// Same stream for detect and record — no benefit from a separate consumer
		return
	}

	mainSource := c.hub.GetOrCreateWithTransport(recordURL, c.config.RTSPTransport)

	// Wait briefly for track info (main stream may already be connected for recording)
	var videoTrack *rtsp.TrackInfo
	for i := 0; i < 10; i++ {
		videoTrack = mainSource.VideoTrack()
		if videoTrack != nil {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
	if videoTrack == nil {
		slog.Warn("snapshot consumer: main stream not available", "camera", c.config.Name)
		return
	}

	sc := media.NewSnapshotConsumer(c.config.Name, videoTrack)
	if sc == nil {
		return
	}

	c.setSnapshotConsumer(sc)
	mainSource.AddConsumer(sc)

	go func() {
		reattach := time.NewTicker(c.reattachEvery())
		defer reattach.Stop()
		current := sc
		for {
			select {
			case <-ctx.Done():
				mainSource.RemoveConsumer(current)
				current.Close()
				return
			case <-reattach.C:
				next, replaced := rtsp.ReattachIfDetached(mainSource, current, func() (*media.SnapshotConsumer, bool) {
					track := mainSource.VideoTrack()
					if track == nil {
						return nil, false
					}
					rebuilt := media.NewSnapshotConsumer(c.config.Name, track)
					return rebuilt, rebuilt != nil
				})
				if !replaced {
					continue
				}
				slog.Warn("snapshot consumer was detached, rebuilt it",
					"camera", c.config.Name)
				old := current
				current = next
				c.setSnapshotConsumer(next)
				old.Close()
			}
		}
	}()
}

// snapshotConsumer returns the main-stream snapshot consumer, or nil when the
// camera has none. Accessed through the lock because the consumer is replaced
// when the RTSP source detaches it, which happens on the reattach goroutine
// while detection reads it.
func (c *Camera) snapshotConsumer() *media.SnapshotConsumer {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.snapConsumer
}

func (c *Camera) setSnapshotConsumer(sc *media.SnapshotConsumer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snapConsumer = sc
}

// newDetectFrame returns the detection goroutine's view of raw, the frame it
// has just stored for readers as number seq. Its RGB24 pixels are converted on
// first use into detectRGB and shared with readers, who are then spared a
// conversion of their own, unless a later frame has taken its place by then.
func (c *Camera) newDetectFrame(raw media.RawFrame, seq uint64) *detectFrame {
	frame := &detectFrame{w: raw.Width, h: raw.Height}
	frame.convert = func() []byte {
		c.detectRGB = raw.RGB24(c.detectRGB)
		c.mu.Lock()
		if c.rawStale && c.rawSeq == seq {
			if cap(c.rawFrame) < len(c.detectRGB) {
				c.rawFrame = make([]byte, len(c.detectRGB))
			}
			c.rawFrame = c.rawFrame[:len(c.detectRGB)]
			copy(c.rawFrame, c.detectRGB)
			c.rawStale = false
		}
		c.mu.Unlock()
		return c.detectRGB
	}
	return frame
}

// processFrame handles a decoded frame: motion detection on its grey levels,
// then object detection and tracking. It keeps no reference to the frame's
// pixels once it returns.
func (c *Camera) processFrame(raw media.RawFrame) {
	if !raw.Valid() {
		return
	}
	w, h := raw.Width, raw.Height
	frameAt := time.Now()

	// Keep the frame for readers, who convert it when they ask.
	c.mu.Lock()
	c.rawPlanes = raw.Clone(c.rawPlanes.Data)
	c.rawStale = true
	c.rawSeq++
	seq := c.rawSeq
	c.frameW = w
	c.frameH = h
	c.lastFrameTime = frameAt
	c.mu.Unlock()

	frame := c.newDetectFrame(raw, seq)

	// Periodically save snapshot to disk for offline display
	c.saveCachedSnapshot()

	if !c.detectEnabled {
		c.offerDoorbellFrame(frame, frameAt, nil, true)
		return
	}
	metrics.FramesProcessed.Inc(c.config.Name)

	// Contour-based motion detection
	motionStart := time.Now()
	motionRegions := c.motionDetector.Detect(raw.Luma(), w, h)
	metrics.MotionDetectDuration.Observe(c.config.Name, time.Since(motionStart))

	if c.motionActivity != nil {
		coverage := c.motionDetector.FrameCoverage()
		now := time.Now().Truncate(time.Minute)
		if !c.motionBucketTime.IsZero() && now != c.motionBucketTime {
			select {
			case c.motionActivity <- MotionActivity{
				CameraName: c.config.Name,
				Bucket:     c.motionBucketTime,
				Score:      c.motionBucketMax,
			}:
			default:
			}
			c.motionBucketMax = 0
		}
		c.motionBucketTime = now
		if coverage > c.motionBucketMax {
			c.motionBucketMax = coverage
		}
	}

	qualifiedMotion := false
	for _, region := range motionRegions {
		if region.Score >= c.motionMinRegionScore {
			qualifiedMotion = true
			break
		}
	}
	// Run YOLO on qualifying motion, or periodically re-confirm a parked object
	// even without motion. A purely motion-gated detector never re-detects a
	// parked car during a long quiet window, so its track ages out and
	// re-detects as a NEW track, firing a duplicate event; re-confirmation keeps
	// it a single tracked object for its whole dwell (cf. Frigate's stationary
	// interval). The cheap interval check short-circuits before the track scan.
	now := time.Now()
	runDetection := qualifiedMotion
	if !runDetection && now.Sub(c.lastDetectAt) >= stationaryReconfirmInterval && c.tracker.HasStationaryConfirmed() {
		runDetection = true
	}

	var detections []detect.Detection
	if runDetection {
		if qualifiedMotion {
			c.mu.Lock()
			c.lastMotion = now
			c.mu.Unlock()
		}
		c.lastDetectAt = now
		yoloStart := time.Now()
		detections = c.detector.DetectRGB24(frame.RGB24(), w, h)
		metrics.YOLOInferenceDuration.Observe(c.config.Name, time.Since(yoloStart))
	}

	c.offerDoorbellFrame(frame, frameAt, detections, c.doorbellSceneActive(now))

	// Run the tracking pipeline every frame (with detections=nil during quiet
	// periods) so unmatched tracks keep aging and eventually decay. Otherwise
	// stale tracks linger indefinitely; IoU matching reassigns their TrackIDs
	// to fresh detections, the c.confirmedTracks lookup hits the prior
	// eventID, and event emission is silently suppressed.
	c.runTrackingPipeline(detections, frame)
}

// runTrackingPipeline drives per-frame tracking work: tracker update, detection
// broadcast, snapshot capture for new tracks, zone/presence updates, event
// start/end emission, and face recognition. Must be called every frame (with
// detections=nil during quiet periods) so tracks decay correctly.
func (c *Camera) runTrackingPipeline(detections []detect.Detection, frame *detectFrame) {
	w, h := frame.w, frame.h
	tracked := c.tracker.Update(detections)

	c.broadcastDetections(tracked, w, h)

	// Snapshots for new events are captured lazily, at most once per frame, and
	// only when a track actually qualifies for an event (see the event-emit loop
	// below). Capturing eagerly for any unconfirmed track would copy the
	// full-resolution frame on every frame for a track that never emits an event
	// - an object outside every zone, or one whose event is repeatedly dropped -
	// ramping the heap until the memory guard restarts the process.
	var cleanFrame *image.RGBA     // clean snapshot for disk (embeddings, crops)
	var annotatedFrame *image.RGBA // annotated snapshot for display (MQTT)

	// Zone matching: tag each tracked object with matching zones and update presence
	c.mu.RLock()
	zones := c.zones
	c.mu.RUnlock()

	var trackZones map[int][]Zone // trackID → matched zones
	if len(zones) > 0 {
		var inZone map[PresenceKey]map[int]bool
		var detectedTracks map[int]bool
		inZone, detectedTracks, trackZones = matchZones(zones, tracked, w, h)

		// Update presence state machine
		zoneNameMap := make(map[int]string, len(zones))
		for _, z := range zones {
			zoneNameMap[z.ID] = z.Name
		}
		presenceEvts := c.presenceTracker.UpdateObserved(inZone, detectedTracks, zoneNameMap)
		for _, pe := range presenceEvts {
			select {
			case c.presenceEvents <- pe:
			default:
				slog.Warn("presence event channel full, dropping", "zone", pe.ZoneName, "label", pe.Label, "type", pe.Type)
			}
		}
	}

	// A confirmed vehicle can cross the movement threshold several frames
	// after its start. Movement requires a fresh match and respects zones.
	for _, obj := range tracked {
		if len(zones) > 0 && len(trackZones[obj.TrackID]) == 0 {
			continue
		}
		track, active := c.confirmedTracks[obj.TrackID]
		if active {
			if track.motion == nil || !obj.Detected || !obj.Moved || !stationaryTierLabels[obj.Label] {
				continue
			}
			if track.motion.MarkMoved() {
				continue
			}
		}

		// This track qualifies for an event: capture the shared full-resolution
		// snapshot once, reused by every new event in this frame.
		if c.eventSnapDir != "" && cleanFrame == nil {
			cleanFrame, annotatedFrame = c.captureEventSnapshot(tracked, frame)
		}

		eventID := fmt.Sprintf("%s-t%d-%d", c.config.Name, obj.TrackID, time.Now().UnixMilli())

		// Pick the first matched zone name for the event
		var zoneName string
		if matched := trackZones[obj.TrackID]; len(matched) > 0 {
			zoneName = matched[0].Name
		}

		box := obj.Box
		ev := Event{
			ID:                eventID,
			CameraName:        c.config.Name,
			Label:             obj.Label,
			Score:             obj.Score,
			TrackID:           obj.TrackID,
			Box:               box,
			Timestamp:         time.Now(),
			ZoneName:          zoneName,
			Category:          eventCategory(obj.Label, obj.Moved),
			SnapshotAvailable: false,
			ClipAvailable:     false,
		}

		if active {
			// A departure after the recording limit needs fresh evidence.
			ev.PreviousDetectionID = track.eventID
			if ev.ID == track.eventID {
				ev.ID += "-movement"
			}
		}

		if cleanFrame != nil {
			snapFile, err := safepath.Join(c.eventSnapDir, c.config.Name, safepath.FileComponent(ev.ID)+".jpg")
			if err != nil {
				slog.Error("invalid event snapshot path", "camera", c.config.Name, "event", eventID, "error", err)
			} else {
				ev.SnapshotPath = snapFile
				ev.SnapshotImage = cleanFrame      // clean frame for disk (embeddings, crops)
				ev.AnnotatedImage = annotatedFrame // annotated for MQTT display
				// Scale box to snapshot resolution if different from detect resolution
				snapW := cleanFrame.Bounds().Dx()
				snapH := cleanFrame.Bounds().Dy()
				if snapW != w || snapH != h {
					ev.Box = [4]int{
						box[0] * snapW / w,
						box[1] * snapH / h,
						box[2] * snapW / w,
						box[3] * snapH / h,
					}
				}
			}
		}

		c.confirmTrack(obj.TrackID, ev)
	}

	// Face recognition for person detections in face_recognition zones.
	// Runs after event IDs are assigned so every saved face can point at a real event row.
	if c.faceRecognizer != nil {
		now := time.Now()
		var rgbaFrame *image.RGBA
		for _, obj := range tracked {
			if obj.Label != "person" {
				continue
			}
			if lastRun, ok := c.faceProcessed[obj.TrackID]; ok && now.Sub(lastRun) < 5*time.Second {
				continue
			}
			inFaceZone := false
			if matched := trackZones[obj.TrackID]; len(matched) > 0 {
				for _, z := range matched {
					if z.FaceRecognition {
						inFaceZone = true
						break
					}
				}
			}
			if !inFaceZone {
				continue
			}
			track, ok := c.confirmedTracks[obj.TrackID]
			if !ok {
				continue
			}
			if rgbaFrame == nil {
				rgbaFrame = rawToRGBA(frame.RGB24(), w, h)
			}
			results := c.faceRecognizer.DetectAndEmbed(rgbaFrame, obj.Box)
			c.faceProcessed[obj.TrackID] = now
			if len(results) > 0 {
				select {
				case c.faceEvents <- FaceEvent{
					Camera:  c.config.Name,
					EventID: track.eventID,
					Results: results,
				}:
				default:
					slog.Warn("face event channel full, dropping", "camera", c.config.Name)
				}
			}
		}
		for id, t := range c.faceProcessed {
			if now.Sub(t) > 2*time.Minute {
				delete(c.faceProcessed, id)
			}
		}
	}

	// Notify when tracked objects leave the frame
	for _, obj := range c.tracker.DeletedTracks() {
		if track, ok := c.confirmedTracks[obj.TrackID]; ok {
			c.emitEventEnd(EventEnd{
				EventID:    track.eventID,
				CameraName: c.config.Name,
				EndTime:    time.Now(),
			})
			delete(c.confirmedTracks, obj.TrackID)
		}
		c.mu.Lock()
		delete(c.trackNames, obj.TrackID)
		c.mu.Unlock()
	}
}

// captureEventSnapshot builds the clean and annotated full-resolution snapshots
// shared by every new event in a frame. It prefers the full-resolution main-stream
// frame and falls back to the detection frame when none is available; the
// annotated copy is drawn with every current detection scaled to the snapshot
// resolution. Callers invoke it lazily - only once a track actually qualifies for
// an event - so a track that never emits one (outside every zone, or its event
// repeatedly dropped) never triggers a full-resolution copy.
func (c *Camera) captureEventSnapshot(tracked []detect.TrackedObject, frame *detectFrame) (clean, annotated *image.RGBA) {
	w, h := frame.w, frame.h
	allDetections := make([]detect.Detection, len(tracked))
	for i, obj := range tracked {
		allDetections[i] = detect.Detection{
			Label: obj.Label,
			Score: obj.Score,
			Box:   obj.Box,
		}
	}

	var fullRes *image.RGBA
	if sc := c.snapshotConsumer(); sc != nil {
		fullRes = sc.LastFrame()
	}
	if fullRes != nil {
		// Clean copy for disk storage (no annotations)
		clean = image.NewRGBA(fullRes.Bounds())
		copy(clean.Pix, fullRes.Pix)
		// Annotated copy for display
		annotated = image.NewRGBA(fullRes.Bounds())
		copy(annotated.Pix, fullRes.Pix)
		// Scale detection boxes from detect resolution to full resolution
		frameW := annotated.Bounds().Dx()
		frameH := annotated.Bounds().Dy()
		scaled := make([]detect.Detection, len(allDetections))
		for i, d := range allDetections {
			scaled[i] = detect.Detection{
				Label: d.Label,
				Score: d.Score,
				Box: [4]int{
					d.Box[0] * frameW / w,
					d.Box[1] * frameH / h,
					d.Box[2] * frameW / w,
					d.Box[3] * frameH / h,
				},
			}
		}
		snapshot.DrawDetectionsInPlace(annotated, scaled)
		return clean, annotated
	}

	// No full-res frame available, use the detection frame.
	clean = rawToRGBA(frame.RGB24(), w, h)
	annotated = image.NewRGBA(clean.Bounds())
	copy(annotated.Pix, clean.Pix)
	snapshot.DrawDetectionsInPlace(annotated, allDetections)
	return clean, annotated
}

// confirmTrack records a newly confirmed track and emits its start event. The
// track is only marked confirmed when the event is actually enqueued: if the
// events channel is full and the event is dropped, the track stays unconfirmed
// so the next frame retries. Marking it confirmed on a dropped event would
// orphan the track - the manager never saves the event, yet later event-end and
// face messages would reference an event ID that never existed.
func (c *Camera) confirmTrack(trackID int, ev Event) {
	if ev.Category == CategoryDetection {
		ev.VehicleMotion = NewVehicleMotion(ev.Timestamp.Add(c.maxEventDuration))
	}
	if c.emitEvent(ev) {
		// Keep the old track until enqueue succeeds so a full channel can
		// retry on the next matched frame with the same predecessor.
		if ev.PreviousDetectionID != "" {
			c.emitEventEnd(EventEnd{EventID: ev.PreviousDetectionID, CameraName: c.config.Name, EndTime: ev.Timestamp})
		}
		c.confirmedTracks[trackID] = confirmedTrack{eventID: ev.ID, motion: ev.VehicleMotion}
	}
}

// emitEvent forwards a new event to the manager without ever blocking the
// detector goroutine. It reports whether the event was enqueued. If the events
// channel is full the event is dropped and a warning is logged, matching the
// presence/face/detection channels: a slow downstream consumer must never stall
// the decode/detect pipeline.
func (c *Camera) emitEvent(ev Event) bool {
	select {
	case c.events <- ev:
		return true
	default:
		slog.Warn("event channel full, dropping", "camera", c.config.Name, "label", ev.Label)
		return false
	}
}

// emitEventEnd forwards an event-end to the manager without blocking the
// detector goroutine. A dropped end is recoverable: the event-loop's
// max-duration timer finalizes the event if no end arrives.
func (c *Camera) emitEventEnd(ee EventEnd) {
	select {
	case c.eventEnds <- ee:
	default:
		slog.Warn("event-end channel full, dropping", "camera", c.config.Name, "event", ee.EventID)
	}
}

// onlineFreshness is the maximum age of the most recent frame for a camera to
// be considered online. Picked to span ~50+ frame intervals at our slowest
// detect FPS, so brief RTSP reconnects don't flap the online flag, while a
// camera that has truly stopped delivering frames flips within a few seconds.
// stationaryReconfirmInterval is how often the motion-gated detect loop re-runs
// detection on a camera that has a confirmed stationary object, even without
// qualifying motion. This keeps a parked object's track alive (one event for
// its whole dwell) the way Frigate's stationary interval does, instead of
// letting it age out during a quiet window and re-fire as a new event. It is
// well under the stationary disappearance budget, so the track never expires.
const stationaryReconfirmInterval = 30 * time.Second

const onlineFreshness = 15 * time.Second

// cachedSnapshotLoadTimeout bounds the cached-snapshot read so a stalled
// recordings volume degrades to "no cached image" instead of leaking a
// goroutine blocked forever in the open/decode syscall.
const cachedSnapshotLoadTimeout = 5 * time.Second

// IsOnline returns true when the camera has decoded a frame within the
// freshness window. This reflects the user-visible "can I see this camera
// right now?" semantics — the raw RTSP source's Connected() flag can lag
// real frame flow after reconnects and is unreliable as a health signal.
func (c *Camera) IsOnline() bool {
	c.mu.RLock()
	override := c.testOnlineOverride
	last := c.lastFrameTime
	c.mu.RUnlock()
	if override != nil {
		return *override
	}
	return !last.IsZero() && time.Since(last) < onlineFreshness
}

// HasMotion returns true if motion was detected within the last 5 seconds.
func (c *Camera) HasMotion() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return !c.lastMotion.IsZero() && time.Since(c.lastMotion) < 5*time.Second
}

// Status returns the current status of the camera. Online is derived from
// frame freshness — see IsOnline.
func (c *Camera) Status() CameraStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	online := !c.lastFrameTime.IsZero() && time.Since(c.lastFrameTime) < onlineFreshness
	if c.testOnlineOverride != nil {
		online = *c.testOnlineOverride
	}
	var fps float64
	if c.detectConsumer != nil {
		fps = c.detectConsumer.SourceFPS()
	}
	lastSeen := c.lastFrameTime
	if lastSeen.IsZero() {
		lastSeen = c.cachedSnapshotTime
	}

	// An on-demand camera delivering no frames is assumed asleep, but that
	// assumption is only sound while the failures are the stream not being
	// published. One that is refusing the connection or rejecting credentials
	// delivers no frames either, and reporting it as a nap hides the fault
	// behind a badge that says everything is fine.
	sleeping := c.config.OnDemand && !online
	var lastConnected time.Time
	var streamErr string
	if c.hub != nil {
		if h, ok := c.hub.Health(c.config.URL); ok {
			lastConnected = h.LastConnected
			if h.Faulted() {
				streamErr = h.LastError
				sleeping = false
			}
		}
	}

	var cryStatus *cry.Status
	if c.cry != nil {
		st := c.cry.Status()
		cryStatus = &st
	}
	return CameraStatus{
		Cry:            cryStatus,
		Name:           c.config.Name,
		Online:         online,
		HasMotion:      !c.lastMotion.IsZero() && time.Since(c.lastMotion) < 5*time.Second,
		LastFrame:      c.lastFrameTime,
		LastSeen:       lastSeen,
		Degraded:       c.degradedReason != "",
		DegradedReason: c.degradedReason,
		SourceFPS:      fps,
		Sleeping:       sleeping,
		LastConnected:  lastConnected,
		StreamError:    streamErr,
	}
}

// SnapshotRGB24 copies the latest frame into dst as RGB24 and returns its
// dimensions.
func (c *Camera) SnapshotRGB24(dst []byte) (w, h int, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rgb := c.rgbFrameLocked()
	if rgb == nil || len(dst) < len(rgb) {
		return 0, 0, false
	}
	copy(dst, rgb)
	return c.frameW, c.frameH, true
}

// FrameSize returns the expected RGB24 frame size based on detect config.
func (c *Camera) FrameSize() int {
	return c.config.Detect.Width * c.config.Detect.Height * 3
}

func rawToRGBA(data []byte, w, h int) *image.RGBA {
	n := w * h
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	pix := img.Pix
	for i := range n {
		si := i * 3
		di := i * 4
		pix[di+0] = data[si+0]
		pix[di+1] = data[si+1]
		pix[di+2] = data[si+2]
		pix[di+3] = 255
	}
	return img
}

func (c *Camera) setDegraded(reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.degradedReason = reason
}
