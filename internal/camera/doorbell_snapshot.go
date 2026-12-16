package camera

import (
	"context"
	"image"
	"log/slog"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/snapshot"
)

const doorbellSampleInterval = 500 * time.Millisecond

// doorbellMotionHold is how long after qualifying motion a doorbell camera
// keeps analysing frames for a visitor. Object detection only runs on motion, so
// a visitor who stands still is invisible to it: the hold has to outlast the
// wait between walking up and pressing, and the press itself is motion that
// renews it.
const doorbellMotionHold = 30 * time.Second

type doorbellFrameJob struct {
	// frame is the detection-stream frame, copied when it shows a person or
	// when the worker can look for one in it.
	frame *image.RGBA
	at    time.Time
	// detections are the detection loop's results for frame, nil when the loop
	// ran no detection on it or saw no person.
	detections []detect.Detection
	// mainSource supplies the main-stream frame when the job is analysed:
	// asking for it can decode a full-resolution keyframe, which must not hold
	// up the detection loop that queues the job. Nil without a main stream.
	mainSource *media.SnapshotConsumer
}

// doorbellDetector is the object detection the doorbell worker uses;
// *detect.Detector implements it.
type doorbellDetector interface {
	Available() bool
	Allows(label string) bool
	TryDetect(img *image.RGBA) ([]detect.Detection, bool)
}

type doorbellSnapshots struct {
	buffer    snapshot.DoorbellBuffer
	pending   chan doorbellFrameJob
	active    atomic.Bool
	mu        sync.Mutex
	lastOffer time.Time
	// detector is nil when the camera has no object detector.
	detector doorbellDetector
	faces    *detect.FaceRecognizer
}

func newDoorbellSnapshots(detector *detect.Detector, faces *detect.FaceRecognizer) *doorbellSnapshots {
	d := &doorbellSnapshots{pending: make(chan doorbellFrameJob, 1), faces: faces}
	// A nil *Detector stays a nil interface, so "no detector" is one check.
	if detector != nil {
		d.detector = detector
	}
	return d
}

// detects reports whether the worker can run object detection at all.
func (d *doorbellSnapshots) detects() bool {
	return d.detector != nil && d.detector.Available()
}

func (d *doorbellSnapshots) run(ctx context.Context) {
	d.active.Store(true)
	expiry := time.NewTicker(doorbellSampleInterval)
	defer expiry.Stop()
	defer func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.active.Store(false)
		d.buffer.Clear()
		for {
			select {
			case <-d.pending:
			default:
				return
			}
		}
	}()
	var lastMain time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-expiry.C:
			d.buffer.Expire(now)
		case job := <-d.pending:
			if ctx.Err() != nil {
				return
			}
			d.analyse(ctx, job, &lastMain)
		}
	}
}

// analyse adds the visitor candidates of one job to the buffer. lastMain is
// the arrival time of the newest main-stream frame already analysed.
func (d *doorbellSnapshots) analyse(ctx context.Context, job doorbellFrameJob, lastMain *time.Time) {
	detections := job.detections
	// Decoding, detecting and face scanning a main-stream keyframe costs about
	// ten times a detection on the detection-stream frame, and an active scene
	// mostly shows passers-by too far away to be detected at either resolution.
	// So a frame the detection loop did not find a person in is checked here
	// first, and the main stream is analysed only when someone is in view.
	// The check is skipped, and the main stream analysed as before, when its
	// answer would not mean "nobody there": no detector, a filter that drops
	// people, or a busy or failed inference.
	if !hasPerson(detections) && job.frame != nil && d.detects() && d.detector.Allows("person") {
		found, ran := d.detector.TryDetect(job.frame)
		if ran && !hasPerson(found) {
			return
		}
		if ran {
			detections = found
		}
	}
	if ctx.Err() != nil {
		return
	}

	var main *image.RGBA
	var mainAt time.Time
	if job.mainSource != nil {
		main, mainAt = job.mainSource.LastFrameAt()
	}
	// Analyse a main-stream image only once, using detections from that image
	// itself. Detection-stream boxes must never be applied to an older frame.
	if main != nil && mainAt.After(*lastMain) && job.at.Sub(mainAt) <= snapshot.DoorbellWindow {
		*lastMain = mainAt
		var mainDetections []detect.Detection
		if d.detects() {
			mainDetections, _ = d.detector.TryDetect(main)
		}
		d.buffer.Add(main, mainAt, d.subjects(main, mainDetections))
	}
	if ctx.Err() != nil {
		return
	}
	// Detection-stream candidates reuse the detections already computed for
	// these exact pixels, adding half-second choices between main-stream
	// keyframes.
	if job.frame != nil && hasPerson(detections) {
		d.buffer.Add(job.frame, job.at, d.subjects(job.frame, detections))
	}
}

// hasPerson reports whether detections include a person the doorbell counts.
func hasPerson(detections []detect.Detection) bool {
	for _, detection := range detections {
		if detection.Label == "person" && detection.Score >= 0.5 && boxArea(detection.Box) > 0 {
			return true
		}
	}
	return false
}

func (d *doorbellSnapshots) subjects(img *image.RGBA, detections []detect.Detection) []snapshot.Subject {
	people := make([]detect.Detection, 0, len(detections))
	for _, detection := range detections {
		if detection.Label == "person" && detection.Score >= 0.5 && boxArea(detection.Box) > 0 {
			people = append(people, detection)
		}
	}
	// Bound face analysis in a crowded scene; the largest nearby visitors are
	// the useful subjects for a doorbell photo.
	sort.SliceStable(people, func(i, j int) bool { return boxArea(people[i].Box) > boxArea(people[j].Box) })
	if len(people) > 3 {
		people = people[:3]
	}
	subjects := make([]snapshot.Subject, 0, len(people)*2)
	for _, person := range people {
		box := image.Rect(person.Box[0], person.Box[1], person.Box[2], person.Box[3])
		subjects = append(subjects, snapshot.Subject{Box: box, Confidence: float64(person.Score)})
		subjects = append(subjects, d.faceSubjects(img, person.Box)...)
	}
	if len(people) == 0 {
		b := img.Bounds()
		subjects = append(subjects, d.faceSubjects(img, [4]int{b.Min.X, b.Min.Y, b.Max.X, b.Max.Y})...)
	}
	return subjects
}

func (d *doorbellSnapshots) faceSubjects(img *image.RGBA, box [4]int) []snapshot.Subject {
	if d.faces == nil {
		return nil
	}
	faces := d.faces.TryDetectFaces(img, box)
	subjects := make([]snapshot.Subject, 0, len(faces))
	for _, face := range faces {
		subjects = append(subjects, snapshot.Subject{
			Box:        image.Rect(face.Box[0], face.Box[1], face.Box[2], face.Box[3]),
			Confidence: float64(face.Confidence), Face: true, Frontalness: faceFrontalness(face.Landmarks),
		})
	}
	return subjects
}

// A centred nose between separated eyes is a lightweight preference for a
// frontal view, not an identity match or a guarantee that a face is unobscured.
func faceFrontalness(points [5][2]float32) float64 {
	left, right, nose := points[0], points[1], points[2]
	eyeSpan := math.Hypot(float64(right[0]-left[0]), float64(right[1]-left[1]))
	if eyeSpan < 1 {
		return 0
	}
	midX, midY := float64(left[0]+right[0])/2, float64(left[1]+right[1])/2
	// Project the nose offset along the eye line; this also handles a tilted head.
	offset := math.Abs((float64(nose[0])-midX)*float64(right[0]-left[0])+(float64(nose[1])-midY)*float64(right[1]-left[1])) / (eyeSpan * eyeSpan)
	return max(0, 1-2*offset)
}

func boxArea(b [4]int) int { return max(0, b[2]-b[0]) * max(0, b[3]-b[1]) }

// doorbellSceneActive reports whether a visitor could be arriving: the camera
// saw qualifying motion within doorbellMotionHold. A camera without detection
// has no motion signal, so its scene always counts as active.
func (c *Camera) doorbellSceneActive(now time.Time) bool {
	if !c.detectEnabled {
		return true
	}
	c.mu.RLock()
	last := c.lastMotion
	c.mu.RUnlock()
	return !last.IsZero() && now.Sub(last) < doorbellMotionHold
}

// offerDoorbellFrame queues a frame for visitor analysis. A frame of a scene
// that is not active and shows no person is skipped: analysing it costs an
// object detection and a whole-image face scan of the main stream, and a press
// on a still scene is served by the live frame.
func (c *Camera) offerDoorbellFrame(frame *detectFrame, at time.Time, detections []detect.Detection, sceneActive bool) {
	d := c.doorbellSnapshots
	if d == nil || !d.active.Load() {
		return
	}
	person := hasPerson(detections)
	if !sceneActive && !person {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.active.Load() || at.Sub(d.lastOffer) < doorbellSampleInterval || len(d.pending) > 0 {
		return
	}
	d.lastOffer = at
	job := doorbellFrameJob{at: at, mainSource: c.snapshotConsumer()}
	// The worker looks for a person in a frame without one before it decodes
	// the main stream, so it needs the frame whenever it can detect.
	if person || d.detects() {
		// Raw detection buffers are reused by the decoder: own the copied pixels.
		job.frame = rawToRGBA(frame.RGB24(), frame.w, frame.h)
	}
	if person {
		job.detections = append([]detect.Detection(nil), detections...)
	}
	select {
	case d.pending <- job:
	default:
	}
}

func (c *Camera) doorbellFrame(at time.Time) (*image.RGBA, []byte) {
	if d := c.doorbellSnapshots; d != nil {
		if img, preview, frameAt, kind := d.buffer.BestWithPreview(at); img != nil {
			slog.Info("doorbell snapshot selected", "camera", c.config.Name, "selection", kind, "age_ms", at.Sub(frameAt).Milliseconds())
			return img, preview
		}
	}
	return c.LiveFrame(), nil
}
