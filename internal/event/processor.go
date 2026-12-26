// Package event owns Vedetta's event lifecycle orchestration.
package event

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/recording"
	"github.com/rvben/vedetta/internal/storage"
)

const (
	emitWaitTimeout       = 5 * time.Second
	activitySweepInterval = 5 * time.Second

	// pendingEndTTL bounds how long an event end that arrived before its event
	// is held. Beyond this the begin is never coming and holding the end only
	// grows the map.
	pendingEndTTL = 2 * time.Minute

	// maxPendingEnds caps the parked-end map so a camera emitting ends for
	// events that never begin cannot grow it without limit.
	maxPendingEnds = 1024

	// maxSettledEvents caps the record of events whose end needs no action.
	// An entry leaves when its end arrives; the cap covers ends that never do
	// (a camera stopped with tracks still open).
	maxSettledEvents = 1024
)

// Inputs contains the event streams consumed by a Processor. Each camera
// queues an event before sending its face results. The processor is the
// only reader of Events. EventEnds is bidirectional because the processor
// also schedules synthetic ends for point-in-time doorbell events.
type Inputs struct {
	Events         <-chan camera.Event
	EventEnds      chan camera.EventEnd
	PresenceEvents <-chan camera.PresenceEvent
	FaceEvents     <-chan camera.FaceEvent
	MotionActivity <-chan camera.MotionActivity
	Detections     <-chan camera.DetectionFrame
}

// Options contains the required runtime state for an event Processor.
type Options struct {
	Config         *config.Config
	DB             *storage.DB
	Recorder       Recorder
	Publisher      func() Publisher
	Notifier       Enqueuer
	Server         RuntimeServer
	Cameras        CameraLookup
	ObjectEmbedder ObjectEmbedder
	FaceRecognizer FaceRecognizer
	Inputs         Inputs
	Tracer         trace.Tracer
}

// Processor coordinates event lifecycle state on one goroutine.
type Processor struct {
	options        Options
	active         map[string]*activeEvent
	timeout        chan string
	mqttDispatcher *mqttPublishDispatcher

	objectCounts map[string]map[string]int
	// objectCountGate orders the publishes of objectCounts. The tally itself is
	// always right; only the publishes can arrive out of order.
	objectCountGate *objectCountGate
	cooldowns       map[string]cooldown

	// pendingEnds holds ends whose event has not been accepted yet. Events and
	// ends arrive on separate channels with no ordering between them, so under
	// load the end can be serviced first.
	pendingEnds map[string]pendingEnd

	// A face batch can win the select before its parent event. Leave later
	// batches in the bounded input channel until this one is resolved.
	pendingFaces *pendingFaces

	// settled holds events the processor closed or declined itself: ended at
	// MaxEventDuration, suppressed by the cooldown, or not persisted. The
	// camera still reports the end of the track behind each one, possibly much
	// later, and that end belongs to no open event and to no event still on
	// its way.
	settled map[string]time.Time

	// background counts the goroutines the processor detaches. Those goroutines
	// use the recorder, the MQTT client, the object embedder and the hub, so
	// Run waits for them before returning and the caller closes those
	// subsystems only after Run has returned.
	background sync.WaitGroup
}

// pendingEnd is an event end parked until its event arrives.
type pendingEnd struct {
	endTime  time.Time
	parkedAt time.Time
}

type pendingFaces struct {
	batch     camera.FaceEvent
	remaining int
}

type cooldown struct {
	eventID string
	end     time.Time
}

type activeEvent struct {
	event       camera.Event
	timer       *time.Timer
	endTimer    *time.Timer
	tempCancel  context.CancelFunc
	rootSpanCtx trace.SpanContext
	emitDone    chan struct{}
}

// NewProcessor validates and constructs an event Processor.
func NewProcessor(options Options) (*Processor, error) {
	if options.Config == nil {
		return nil, fmt.Errorf("event processor: config is required")
	}
	if options.DB == nil {
		return nil, fmt.Errorf("event processor: database is required")
	}
	if options.Tracer == nil {
		return nil, fmt.Errorf("event processor: tracer is required")
	}
	if options.Inputs.Events == nil || options.Inputs.EventEnds == nil ||
		options.Inputs.PresenceEvents == nil || options.Inputs.FaceEvents == nil ||
		options.Inputs.MotionActivity == nil || options.Inputs.Detections == nil {
		return nil, fmt.Errorf("event processor: all input channels are required")
	}
	processor := &Processor{
		options:         options,
		active:          make(map[string]*activeEvent),
		timeout:         make(chan string, 100),
		objectCounts:    make(map[string]map[string]int),
		objectCountGate: newObjectCountGate(),
		cooldowns:       make(map[string]cooldown),
		pendingEnds:     make(map[string]pendingEnd),
		settled:         make(map[string]time.Time),
	}
	if options.Publisher != nil {
		processor.mqttDispatcher = newMQTTPublishDispatcher(options.Publisher, options.Tracer)
	}
	return processor, nil
}

// Run processes events until ctx is cancelled. It returns once the loop has
// stopped and every goroutine the processor detached has finished, so a caller
// can wait for it before closing the subsystems those goroutines use.
func (p *Processor) Run(ctx context.Context) {
	defer p.background.Wait()
	defer p.stopActiveTimers()
	defer func() { p.pendingFaces = nil }()
	if p.mqttDispatcher != nil {
		p.goBackground(func() { p.mqttDispatcher.run(ctx) })
	}
	activityTicker := time.NewTicker(activitySweepInterval)
	defer activityTicker.Stop()
	p.finalizeActivities(time.Now())
	for {
		faces := p.options.Inputs.FaceEvents
		if p.pendingFaces != nil {
			faces = nil
		}
		select {
		case <-ctx.Done():
			return
		case now := <-activityTicker.C:
			p.finalizeActivities(now)
			p.expirePendingEnds(now)
		case submitted, ok := <-p.options.Inputs.Events:
			if !ok {
				return
			}
			p.acceptEvent(ctx, submitted)
		case end, ok := <-p.options.Inputs.EventEnds:
			if !ok {
				return
			}
			p.handleEnd(ctx, end)
		case eventID := <-p.timeout:
			p.handleTimeout(ctx, eventID)
		case presence, ok := <-p.options.Inputs.PresenceEvents:
			if !ok {
				return
			}
			p.handlePresence(ctx, presence)
		case face, ok := <-faces:
			if !ok {
				return
			}
			p.handleFaces(face)
		case activity, ok := <-p.options.Inputs.MotionActivity:
			if !ok {
				return
			}
			if err := p.options.DB.SaveMotionActivity(activity.CameraName, activity.Bucket, activity.Score); err != nil {
				slog.Error("failed to save motion activity", "camera", activity.CameraName, "error", err)
			}
		case detection, ok := <-p.options.Inputs.Detections:
			if !ok {
				return
			}
			if p.options.Server != nil {
				p.options.Server.PublishDetection(detection)
			}
		}
	}
}

// handleEnd closes the open event an end belongs to. An end for an event the
// processor already settled is dropped; any other end is ahead of its event
// and is parked for acceptEvent to adopt.
func (p *Processor) handleEnd(ctx context.Context, end camera.EventEnd) {
	if active, exists := p.active[end.EventID]; exists {
		p.finalizeEvent(ctx, active, end.EndTime)
		delete(p.active, end.EventID)
		return
	}
	if _, done := p.settled[end.EventID]; done {
		delete(p.settled, end.EventID)
		slog.Debug("event end for an event that was already settled",
			"event", end.EventID, "camera", end.CameraName)
		return
	}
	p.parkEnd(end)
}

// handleTimeout ends an event that reached MaxEventDuration. Its track can
// outlive it, so the end the camera sends for that track later is expected.
func (p *Processor) handleTimeout(ctx context.Context, eventID string) {
	active, exists := p.active[eventID]
	if !exists {
		return
	}
	endTime := active.event.Timestamp.Add(p.options.Config.Recording.MaxEventDuration)
	p.finalizeEvent(ctx, active, endTime)
	delete(p.active, eventID)
	p.settle(eventID)
}

// decline settles an event that was not accepted. Its end may already be
// parked, in which case that end is what gets dropped.
func (p *Processor) decline(submitted camera.Event) {
	if submitted.VehicleMotion != nil {
		submitted.VehicleMotion.Discard()
	}
	eventID := submitted.ID
	if _, parked := p.pendingEnds[eventID]; parked {
		delete(p.pendingEnds, eventID)
		return
	}
	p.settle(eventID)
}

// settle records that the end of eventID needs no action when it arrives.
func (p *Processor) settle(eventID string) {
	if len(p.settled) >= maxSettledEvents {
		var oldestID string
		var oldest time.Time
		for id, at := range p.settled {
			if oldestID == "" || at.Before(oldest) {
				oldestID, oldest = id, at
			}
		}
		delete(p.settled, oldestID)
	}
	p.settled[eventID] = time.Now()
}

func (p *Processor) acceptEvent(ctx context.Context, submitted camera.Event) {
	// Count every dequeued event, including suppressed and failed inserts.
	faces := p.takePendingFaces(submitted.ID)
	if submitted.Kind != camera.EventKindDoorbell && submitted.Kind != camera.EventKindCry {
		// A parked event that hit its duration limit must not suppress the
		// first movement of that same track. Other cooldowns still apply.
		if last, exists := p.cooldowns[cooldownKey(submitted)]; exists &&
			(submitted.PreviousDetectionID == "" || submitted.PreviousDetectionID != last.eventID) &&
			time.Since(last.end) < time.Duration(p.options.Config.Events.CooldownSeconds)*time.Second {
			slog.Info("event suppressed by cooldown", "camera", submitted.CameraName,
				"label", submitted.Label, "zone", submitted.ZoneName)
			p.decline(submitted)
			return
		}
	}
	slog.Info("event detected", "camera", submitted.CameraName, "label", submitted.Label,
		"score", fmt.Sprintf("%.2f", submitted.Score))

	eventCtx, rootSpan, saveErr := p.persistEvent(ctx, submitted)
	if saveErr != nil {
		// The event does not exist, so nothing downstream may act as if it
		// does: no object count, no recording, no timers, no clip. Doing that
		// work anyway writes files and starts recorders that nothing
		// references, which is exactly the wrong response to a database that
		// is already failing.
		rootSpan.End()
		slog.Error("event dropped, not persisted", "camera", submitted.CameraName,
			"label", submitted.Label, "event", submitted.ID, "error", saveErr)
		p.decline(submitted)
		return
	}
	p.publishActivityForEvent(submitted.ID, "activity_updated")
	if submitted.Kind == camera.EventKindDoorbell && p.options.Server != nil {
		p.options.Server.RecordDoorbellPress(submitted.CameraName)
		p.options.Server.BroadcastDoorbellSSE(submitted.CameraName, submitted.ID, submitted.SubLabel)
	}

	publisher := p.publisher(eventCtx)
	if publisher != nil && submitted.Kind != camera.EventKindDoorbell && submitted.Kind != camera.EventKindCry {
		if p.objectCounts[submitted.CameraName] == nil {
			p.objectCounts[submitted.CameraName] = make(map[string]int)
		}
		p.objectCounts[submitted.CameraName][submitted.Label]++
		count := p.objectCounts[submitted.CameraName][submitted.Label]
		seq := p.objectCountGate.reserve()
		p.objectCountGate.publish(submitted.CameraName, submitted.Label, seq, func() {
			SpanPublish(eventCtx, p.options.Tracer, "mqtt.publish_object_count", func() error {
				return publisher.PublishObjectCount(submitted.CameraName, submitted.Label, count)
			})
		})
	}

	emitDone := make(chan struct{})
	p.goBackground(func() {
		defer close(emitDone)
		EmitEventArtifacts(eventCtx, p.options.Tracer, p.options.Recorder, publisher,
			p.options.Notifier, p.options.Config.Events.SnapshotQuality, submitted)
	})

	// Only the artifact worker needs all images. Recognition can outlast it,
	// and event finalization and clip retries need only metadata.
	metadata := submitted.WithoutImages()
	if p.options.ObjectEmbedder != nil && submitted.SnapshotImage != nil {
		recognition := metadata
		recognition.SnapshotImage = submitted.SnapshotImage
		p.goBackground(func() { p.recognizeObject(eventCtx, recognition) })
	}

	rootSpanCtx := rootSpan.SpanContext()
	rootSpan.End()

	var tempCancel context.CancelFunc
	if !p.options.Config.Recording.Continuous && p.options.Recorder != nil {
		if url := p.options.Recorder.CameraURL(submitted.CameraName); url != "" {
			tempCtx, cancel := context.WithCancel(ctx)
			tempCancel = cancel
			p.options.Recorder.StartTemporaryRecording(tempCtx, submitted.CameraName, url)
		}
	}

	eventID := submitted.ID
	timer := time.AfterFunc(p.options.Config.Recording.MaxEventDuration, func() {
		select {
		case p.timeout <- eventID:
		default:
		}
	})
	active := &activeEvent{
		event: metadata, timer: timer, tempCancel: tempCancel,
		rootSpanCtx: rootSpanCtx, emitDone: emitDone,
	}
	p.active[eventID] = active
	if faces != nil {
		p.saveFaces(*faces)
	}

	// The end may already have been serviced ahead of this begin. Adopting it
	// here is what keeps the stored end time, the MQTT end publish and the clip
	// window truthful instead of waiting out MaxEventDuration.
	if parked, waiting := p.pendingEnds[eventID]; waiting {
		delete(p.pendingEnds, eventID)
		slog.Info("event end arrived before its event, finalizing now",
			"event", eventID, "camera", submitted.CameraName,
			"waited", time.Since(parked.parkedAt).Round(time.Millisecond))
		p.finalizeEvent(ctx, active, parked.endTime)
		delete(p.active, eventID)
		return
	}

	if submitted.Kind == camera.EventKindDoorbell {
		endTime := submitted.Timestamp.Add(DoorbellClipWindow(p.options.Config, submitted.CameraName))
		// Capture only the end message so the timer cannot retain the ring images.
		end := camera.EventEnd{EventID: eventID, CameraName: submitted.CameraName, EndTime: endTime}
		delay := time.Until(endTime)
		if delay < 0 {
			delay = 0
		}
		active.endTimer = time.AfterFunc(delay, func() {
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
			case p.options.Inputs.EventEnds <- end:
			default:
			}
		})
	}
}

func (p *Processor) persistEvent(ctx context.Context, submitted camera.Event) (context.Context, trace.Span, error) {
	eventCtx, eventSpan := p.options.Tracer.Start(ctx, "event", trace.WithAttributes(
		attribute.String("vedetta.camera", submitted.CameraName),
		attribute.String("vedetta.label", submitted.Label),
		attribute.Int("vedetta.track_id", submitted.TrackID),
		attribute.String("vedetta.event_id", submitted.ID),
		attribute.Float64("vedetta.score", float64(submitted.Score)),
	))
	if submitted.ZoneName != "" {
		eventSpan.SetAttributes(attribute.String("vedetta.zone", submitted.ZoneName))
	}

	_, dbSpan := p.options.Tracer.Start(eventCtx, "db.save_event")
	saveErr := p.options.DB.SaveEvent(submitted)
	if saveErr != nil {
		dbSpan.RecordError(saveErr)
		dbSpan.SetStatus(codes.Error, "save event")
		slog.Error("failed to save event", "error", saveErr)
	}
	dbSpan.End()
	return eventCtx, eventSpan, saveErr
}

// goBackground runs fn on its own goroutine and counts it, so Run can wait for
// it during shutdown.
func (p *Processor) goBackground(fn func()) {
	p.background.Add(1)
	go func() {
		defer p.background.Done()
		fn()
	}()
}

// parkEnd holds an end whose event has not been accepted yet, so that
// acceptEvent can adopt it. Without this the end is discarded and the event
// stays open until MaxEventDuration, with a wrong stored end time, a wrong
// clip window and no log line to say so.
func (p *Processor) parkEnd(end camera.EventEnd) {
	if len(p.pendingEnds) >= maxPendingEnds {
		var oldestID string
		var oldest time.Time
		for id, parked := range p.pendingEnds {
			if oldestID == "" || parked.parkedAt.Before(oldest) {
				oldestID, oldest = id, parked.parkedAt
			}
		}
		delete(p.pendingEnds, oldestID)
		slog.Warn("pending event ends at capacity, dropping oldest",
			"dropped_event", oldestID, "capacity", maxPendingEnds)
	}
	p.pendingEnds[end.EventID] = pendingEnd{endTime: end.EndTime, parkedAt: time.Now()}
	slog.Debug("event end arrived before its event, parking it",
		"event", end.EventID, "camera", end.CameraName)
}

// expirePendingEnds drops parked ends whose event never arrived. Each one is a
// genuinely lost end, so it is logged rather than discarded quietly.
func (p *Processor) expirePendingEnds(now time.Time) {
	for eventID, parked := range p.pendingEnds {
		if now.Sub(parked.parkedAt) < pendingEndTTL {
			continue
		}
		delete(p.pendingEnds, eventID)
		slog.Warn("event end discarded, its event never arrived",
			"event", eventID, "parked_for", now.Sub(parked.parkedAt).Round(time.Second))
	}
}

func (p *Processor) finalizeEvent(ctx context.Context, active *activeEvent, endTime time.Time) {
	active.timer.Stop()
	if active.endTimer != nil {
		active.endTimer.Stop()
	}
	event := active.event
	if event.VehicleMotion != nil {
		// A departure can close a capped track before its timer is serviced.
		if limit := event.Timestamp.Add(p.options.Config.Recording.MaxEventDuration); endTime.After(limit) {
			endTime = limit
		}
	}
	event.EndTime = endTime
	promoted := event.VehicleMotion != nil && event.VehicleMotion.Finish()

	endCtx := trace.ContextWithSpanContext(ctx, active.rootSpanCtx)
	_, endSpan := p.options.Tracer.Start(endCtx, "event.end")
	if err := p.options.DB.FinishEvent(event.ID, endTime, promoted); err != nil {
		endSpan.RecordError(err)
		endSpan.SetStatus(codes.Error, "update end time")
		slog.Error("failed to finish event", "event", event.ID, "error", err)
	} else {
		if promoted {
			event.Category = camera.CategoryAlert
			// Activity dispatchers wait for finalization. A direct notifier
			// skipped this event while it was a stationary detection.
			p.goBackground(func() { enqueueArtifactNotification(p.options.Notifier, event) })
		}
		p.publishActivityForEvent(event.ID, "activity_updated")
	}

	// objectCounts belongs to the Run loop, so the decrement happens here and
	// only the resulting value crosses to the publishing goroutine.
	objectCount := -1
	var objectCountSeq uint64
	if event.Kind != camera.EventKindDoorbell && event.Kind != camera.EventKindCry {
		if counts, exists := p.objectCounts[event.CameraName]; exists {
			counts[event.Label]--
			if counts[event.Label] < 0 {
				counts[event.Label] = 0
			}
			objectCount = counts[event.Label]
			// Reserved here rather than at the publish: this is where the count
			// changes, and the sequence has to record that order, not the order
			// the background goroutines happen to finish waiting in.
			objectCountSeq = p.objectCountGate.reserve()
		}
	}

	// Waiting for the snapshot and notification goroutine used to happen on the
	// Run loop, where a slow push endpoint stalled every other camera's begins
	// and ends for up to emitWaitTimeout. The loop now does bookkeeping only.
	publisher := p.publisher(endCtx)
	emitDone := active.emitDone
	p.goBackground(func() {
		p.publishEventEnd(ctx, endCtx, endSpan, event, emitDone, publisher, objectCount, objectCountSeq)
	})

	slog.Info("event ended", "event", event.ID, "camera", event.CameraName,
		"label", event.Label, "duration", endTime.Sub(event.Timestamp).Round(time.Second))
	// A quiet visual match must not silence another subject in this zone.
	if !event.FeedbackMatch {
		p.cooldowns[cooldownKey(event)] = cooldown{eventID: event.ID, end: endTime}
	}

	if active.tempCancel != nil {
		temporaryCancel := active.tempCancel
		p.goBackground(func() {
			timer := time.NewTimer(p.options.Config.Recording.PostCapture + 5*time.Second)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
			}
			temporaryCancel()
		})
	}

	if p.options.Recorder != nil {
		clipCtx := trace.ContextWithSpanContext(ctx, active.rootSpanCtx)
		p.goBackground(func() { p.extractClip(clipCtx, event) })
	}
}

// publishEventEnd waits for the event's artifacts and then publishes the end,
// off the Run loop. The snapshot must be out before the end publish so a
// subscriber that reacts to the end can already fetch it, which is why the wait
// stayed in front of the publish rather than being dropped.
func (p *Processor) publishEventEnd(ctx, endCtx context.Context, endSpan trace.Span,
	event camera.Event, emitDone <-chan struct{}, publisher Publisher, objectCount int, objectCountSeq uint64) {
	defer endSpan.End()

	WaitForEmit(ctx, emitDone, emitWaitTimeout)
	if publisher == nil {
		return
	}
	SpanPublish(endCtx, p.options.Tracer, "mqtt.publish_event_end", func() error {
		if err := publisher.PublishEvent(event, nil); err != nil {
			slog.Error("failed to publish event end", "event", event.ID, "error", err)
			return err
		}
		return nil
	})
	// The wait above is why this needs the gate: it can outlast the next change
	// to the same count, and the sensor is retained, so publishing a value the
	// Run loop has already moved past leaves it wrong until the next event.
	if objectCount >= 0 {
		p.objectCountGate.publish(event.CameraName, event.Label, objectCountSeq, func() {
			SpanPublish(endCtx, p.options.Tracer, "mqtt.publish_object_count", func() error {
				return publisher.PublishObjectCount(event.CameraName, event.Label, objectCount)
			})
		})
	}
}

func (p *Processor) publishActivityForEvent(eventID, eventType string) {
	if p.options.Server == nil {
		return
	}
	activity, err := p.options.DB.GetActivityByEventID(eventID)
	if err != nil {
		slog.Error("failed to load activity for live update", "event", eventID, "error", err)
		return
	}
	if activity != nil {
		p.options.Server.BroadcastActivitySSE(eventType, *activity)
	}
}

func (p *Processor) finalizeActivities(now time.Time) {
	activities, err := p.options.DB.FinalizeDueActivities(now, 100)
	if err != nil {
		slog.Error("failed to finalize activities", "error", err)
		return
	}
	if p.options.Server != nil {
		for _, activity := range activities {
			p.options.Server.BroadcastActivitySSE("activity_finalized", activity)
		}
	}
	p.enqueuePendingActivityNotifications(now)
}

func (p *Processor) enqueuePendingActivityNotifications(now time.Time) {
	enqueuer, ok := p.options.Notifier.(ActivityEnqueuer)
	if !ok {
		return
	}
	pending, err := p.options.DB.PendingActivityNotifications(100)
	if err != nil {
		slog.Error("failed to load pending activity notifications", "error", err)
		return
	}
	for _, activity := range pending {
		// The immediate ring push already opened the answer surface. Once a
		// household member acknowledges every ring in this Activity, a delayed
		// finalized notification would only re-alert them after the fact.
		if activity.HasDoorbell && !activity.MissedDoorbell {
			if _, err := p.options.DB.MarkActivityNotificationQueued(activity.ID, now); err != nil {
				slog.Error("failed to suppress answered doorbell notification", "activity", activity.ID, "error", err)
				return
			}
			continue
		}
		if !enqueuer.EnqueueActivity(activity) {
			return
		}
		if _, err := p.options.DB.MarkActivityNotificationQueued(activity.ID, now); err != nil {
			slog.Error("failed to mark activity notification queued", "activity", activity.ID, "error", err)
			return
		}
	}
}

func (p *Processor) stopActiveTimers() {
	for eventID, active := range p.active {
		active.timer.Stop()
		if active.endTimer != nil {
			active.endTimer.Stop()
		}
		if active.tempCancel != nil {
			active.tempCancel()
		}
		delete(p.active, eventID)
	}
}

func (p *Processor) publisher(ctx context.Context) Publisher {
	if p.mqttDispatcher == nil || p.options.Publisher() == nil {
		return nil
	}
	return &queuedPublisher{ctx: ctx, dispatcher: p.mqttDispatcher}
}

func (p *Processor) recognizeObject(ctx context.Context, submitted camera.Event) {
	_, span := p.options.Tracer.Start(ctx, "object.reid")
	defer span.End()
	matched := matchEventToKnownObjects(p.options.DB, p.options.ObjectEmbedder, submitted,
		p.options.Config.Detect.ObjectMatchThreshold)
	if len(matched) > 0 && p.options.Cameras != nil {
		if liveCamera := p.options.Cameras.GetCamera(submitted.CameraName); liveCamera != nil {
			liveCamera.SetTrackName(submitted.TrackID, matched[0])
		}
	}
	if publisher := p.publisher(ctx); publisher != nil {
		for _, name := range matched {
			publisher.PublishObjectSighting(name, submitted)
		}
	}
}

func (p *Processor) extractClip(ctx context.Context, submitted camera.Event) {
	timer := time.NewTimer(p.options.Config.Recording.PostCapture + 15*time.Second)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return
	}
	for attempt := 0; ; attempt++ {
		err := ExtractClipSpan(ctx, p.options.Tracer, p.options.Recorder, submitted, attempt+1)
		// A drive that does not answer says nothing about the clip, so it does
		// not use up an attempt.
		for recording.WaitForDrive(ctx, err) {
			err = ExtractClipSpan(ctx, p.options.Tracer, p.options.Recorder, submitted, attempt+1)
		}
		if err == nil {
			return
		}
		if attempt == 4 {
			slog.Error("failed to save clip after retries", "event", submitted.ID, "error", err)
			return
		}
		slog.Debug("clip not ready, retrying", "event", submitted.ID, "attempt", attempt+1)
		retryTimer := time.NewTimer(time.Duration(attempt+1) * 30 * time.Second)
		select {
		case <-retryTimer.C:
		case <-ctx.Done():
			retryTimer.Stop()
			return
		}
	}
}

func (p *Processor) handlePresence(ctx context.Context, presence camera.PresenceEvent) {
	if err := p.options.DB.UpdateZonePresence(presence.ZoneID, presence.Label, presence.Type == "zone_enter"); err != nil {
		slog.Error("failed to persist presence event", "zone", presence.ZoneName,
			"label", presence.Label, "error", err)
	}
	if publisher := p.publisher(ctx); publisher != nil {
		var objectName string
		if presence.Type == "zone_enter" {
			var err error
			objectName, err = p.options.DB.LatestObjectNameForZone(presence.ZoneName, presence.Label)
			if err != nil {
				slog.Error("failed to look up latest object name for zone", "zone", presence.ZoneName,
					"label", presence.Label, "error", err)
			}
		}
		SpanPublish(ctx, p.options.Tracer, "mqtt.publish_presence", func() error {
			return publisher.PublishPresence(presence, objectName)
		})
	}
}

func (p *Processor) handleFaces(faceEvent camera.FaceEvent) {
	if faceEvent.EventID != "" && p.active[faceEvent.EventID] == nil {
		// Recognition can finish after the event has closed. A stored parent
		// is enough even when it no longer has a live timer.
		parent, err := p.options.DB.GetEventByID(faceEvent.EventID)
		if err != nil {
			slog.Error("failed to look up event for faces", "event", faceEvent.EventID, "error", err)
			return
		}
		if parent == nil {
			// The camera has already sent the parent. Since Run is the only
			// reader, it must be in this queue prefix or was declined. New
			// arrivals cannot extend the wait.
			if n := len(p.options.Inputs.Events); n > 0 {
				p.pendingFaces = &pendingFaces{batch: faceEvent, remaining: n}
			}
			return
		}
	}
	p.saveFaces(faceEvent)
}

func (p *Processor) takePendingFaces(eventID string) *camera.FaceEvent {
	pending := p.pendingFaces
	if pending == nil {
		return nil
	}
	if pending.batch.EventID == eventID {
		p.pendingFaces = nil
		return &pending.batch
	}
	pending.remaining--
	if pending.remaining == 0 {
		p.pendingFaces = nil
	}
	return nil
}

func (p *Processor) saveFaces(faceEvent camera.FaceEvent) {
	for _, result := range faceEvent.Results {
		personID, similarity := matchFaceToPerson(p.options.DB, result.Embedding, p.options.FaceRecognizer)
		face := storage.Face{
			EventID: faceEvent.EventID, Camera: faceEvent.Camera,
			Embedding: detect.Float32ToBytes(result.Embedding), CropPath: result.CropPath,
			Confidence: float64(result.Confidence), Timestamp: time.Now(),
		}
		if personID > 0 {
			face.PersonID = &personID
			face.Similarity = &similarity
		}
		faceID, err := p.options.DB.SaveFace(face)
		if err != nil {
			slog.Error("failed to save face", "error", err)
			continue
		}
		if personID == 0 {
			clusterUnmatchedFace(p.options.DB, faceID, result.Embedding, faceEvent.Camera)
			continue
		}

		updatePersonCentroid(p.options.DB, personID, result.Embedding)
		if person, err := p.options.DB.GetPerson(personID); err == nil && person != nil && person.Name != "" {
			_ = p.options.DB.UpdateEventSubLabel(faceEvent.EventID, person.Name)
			if p.options.Server != nil && faceEvent.Kind == camera.EventKindDoorbell {
				p.options.Server.BroadcastDoorbellPersonSSE(faceEvent.Camera, faceEvent.EventID, person.Name)
			}
		}
		slog.Info("face matched to person", "person_id", personID,
			"similarity", fmt.Sprintf("%.3f", similarity), "camera", faceEvent.Camera)
	}
}

func cooldownKey(submitted camera.Event) string {
	return submitted.CameraName + "|" + submitted.Label + "|" + submitted.ZoneName
}

// DoorbellClipWindow returns the effective post-press event window.
func DoorbellClipWindow(cfg *config.Config, cameraName string) time.Duration {
	seconds := cfg.Doorbell.ClipSeconds
	for i := range cfg.Cameras {
		if cfg.Cameras[i].Name == cameraName {
			seconds = cfg.Cameras[i].EffectiveDoorbellClipSeconds(cfg.Doorbell.ClipSeconds)
			break
		}
	}
	if seconds <= 0 {
		seconds = 15
	}
	return time.Duration(seconds) * time.Second
}
