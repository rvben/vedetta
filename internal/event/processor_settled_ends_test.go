package event

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"go.opentelemetry.io/otel"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/storage"
)

// newLoopProcessor builds a processor whose handlers the test calls directly,
// in the order the Run loop would, so the loop's own state can be read.
func newLoopProcessor(t *testing.T, cfg *config.Config) *Processor {
	t.Helper()
	db, err := storage.New(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}
	p, err := NewProcessor(Options{
		Config: cfg,
		DB:     db,
		Inputs: Inputs{
			Events:         make(chan camera.Event),
			EventEnds:      make(chan camera.EventEnd, 1),
			PresenceEvents: make(chan camera.PresenceEvent),
			FaceEvents:     make(chan camera.FaceEvent),
			MotionActivity: make(chan camera.MotionActivity),
			Detections:     make(chan camera.DetectionFrame),
		},
		Tracer: otel.Tracer("test"),
	})
	if err != nil {
		t.Fatalf("NewProcessor: %v", err)
	}
	t.Cleanup(func() {
		p.stopActiveTimers()
		p.background.Wait()
		_ = db.Close()
	})
	return p
}

func assertNothingWaits(t *testing.T, p *Processor) {
	t.Helper()
	if len(p.pendingEnds) != 0 {
		t.Errorf("an end is parked for an event that is never coming: %v", p.pendingEnds)
	}
	if len(p.settled) != 0 {
		t.Errorf("a settled event is still remembered after its end: %v", p.settled)
	}
}

func TestVehicleMovementWithoutOpenEvent(t *testing.T) {
	for _, mode := range []string{"declined", "late timeout", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			cfg := config.Defaults()
			p := newLoopProcessor(t, cfg)
			start := time.Now().Add(-cfg.Recording.MaxEventDuration - time.Second)
			if mode == "declined" {
				start = time.Now()
			}
			e := camera.Event{ID: "parked", CameraName: "front", Label: "car", TrackID: 7, Timestamp: start,
				Category: camera.CategoryDetection, VehicleMotion: camera.NewVehicleMotion(start.Add(cfg.Recording.MaxEventDuration))}
			if mode == "declined" {
				p.cooldowns[cooldownKey(e)] = cooldown{eventID: "other", end: time.Now()}
			}
			p.acceptEvent(t.Context(), e)
			if mode == "late timeout" && e.VehicleMotion.MarkMoved() {
				t.Fatal("departure lost while the timeout was waiting")
			}
			if mode != "late timeout" {
				p.handleTimeout(t.Context(), e.ID)
			}
			p.handleEnd(t.Context(), camera.EventEnd{EventID: e.ID, EndTime: time.Now()})
			if e.VehicleMotion.MarkMoved() {
				t.Error("new movement attached to a closed or declined event")
			}
			stored, err := p.options.DB.GetEventByID(e.ID)
			wantSaved := mode != "declined"
			if err != nil || (stored != nil) != wantSaved {
				t.Fatalf("parked event saved=%v, want %v, error=%v", stored != nil, wantSaved, err)
			}
			if stored != nil && (stored.Category != camera.CategoryDetection || !stored.EndTime.Equal(e.Timestamp.Add(cfg.Recording.MaxEventDuration))) {
				t.Fatalf("parked event category=%q end=%v", stored.Category, stored.EndTime)
			}
			// A departure can bypass only the cooldown left by its own
			// parked event. A different vehicle's cooldown still applies.
			departure := camera.Event{ID: "departure", CameraName: "front", Label: "car", TrackID: 7,
				PreviousDetectionID: e.ID, Timestamp: time.Now(), Category: camera.CategoryAlert}
			p.acceptEvent(t.Context(), departure)
			moved, err := p.options.DB.GetEventByID(departure.ID)
			if err != nil || (moved != nil) != wantSaved {
				t.Fatalf("departure after %s: saved=%v, error=%v", mode, moved != nil, err)
			}
		})
	}
}

type vehicleNotifications struct {
	events     []camera.Event
	activities []storage.Activity
}

func (n *vehicleNotifications) Enqueue(e camera.Event) {
	n.events = append(n.events, e)
}

func (n *vehicleNotifications) EnqueueActivity(a storage.Activity) bool {
	n.activities = append(n.activities, a)
	return true
}

func TestVehicleActivityPriorityAtEnd(t *testing.T) {
	for _, mode := range []string{"normal", "early end", "timeout", "parked"} {
		t.Run(mode, func(t *testing.T) {
			cfg := config.Defaults()
			p := newLoopProcessor(t, cfg)
			n := &vehicleNotifications{}
			p.options.Notifier = n
			start := time.Now().UTC().Truncate(time.Millisecond)
			e := camera.Event{ID: "vehicle", CameraName: "front", Label: "car", Timestamp: start,
				Category: camera.CategoryDetection, VehicleMotion: camera.NewVehicleMotion(start.Add(cfg.Recording.MaxEventDuration))}
			end := camera.EventEnd{EventID: e.ID, CameraName: e.CameraName, EndTime: start.Add(8 * time.Second)}
			if mode == "early end" {
				e.VehicleMotion.MarkMoved()
				p.handleEnd(t.Context(), end)
			}
			p.acceptEvent(t.Context(), e)
			switch mode {
			case "normal":
				e.VehicleMotion.MarkMoved()
				p.handleEnd(t.Context(), end)
			case "parked":
				p.handleEnd(t.Context(), end)
			case "timeout":
				// A parked activity can finalize before its track times out.
				p.finalizeActivities(start.Add(95 * time.Second))
				e.VehicleMotion.MarkMoved()
				p.handleTimeout(t.Context(), e.ID)
				end.EndTime = start.Add(cfg.Recording.MaxEventDuration)
				p.handleEnd(t.Context(), end)
			}
			p.background.Wait()
			assertNothingWaits(t, p)
			p.finalizeActivities(end.EndTime.Add(time.Minute))
			if len(n.activities) != 0 || len(n.events) != 0 {
				t.Fatal("notification before quiet period ended")
			}
			p.finalizeActivities(end.EndTime.Add(2 * time.Minute))
			p.finalizeActivities(end.EndTime.Add(3 * time.Minute))
			want, count := camera.CategoryAlert, 1
			if mode == "parked" {
				want, count = camera.CategoryDetection, 0
			}
			got, err := p.options.DB.GetActivityByEventID(e.ID)
			if err != nil || got == nil {
				t.Fatalf("missing vehicle activity: %v", err)
			}
			if got.EventCount != 1 || got.PrimaryEvent.ID != e.ID || got.PrimaryEvent.Category != want ||
				got.Category != want || !got.EndTime.Equal(end.EndTime) || len(n.activities) != count {
				t.Fatalf("events=%d event=%s activity=%s end=%v notifications=%d, want one %s ending %v and %d notifications",
					got.EventCount, got.PrimaryEvent.Category, got.Category, got.EndTime, len(n.activities), want, end.EndTime, count)
			}
		})
	}
}

// A track can outlive the event that MaxEventDuration ended. Its end arrives
// later and belongs to an event that is already closed, not to a lost one.
func TestEndAfterMaximumDurationIsNotParked(t *testing.T) {
	cfg := &config.Config{}
	cfg.Recording.MaxEventDuration = time.Hour
	p := newLoopProcessor(t, cfg)
	ctx := context.Background()

	p.acceptEvent(ctx, camera.Event{ID: "long", CameraName: "garage", Label: "bicycle", Timestamp: time.Now()})
	p.handleTimeout(ctx, "long")
	if _, open := p.active["long"]; open {
		t.Fatal("the event is still open after its timeout")
	}
	p.handleEnd(ctx, camera.EventEnd{EventID: "long", CameraName: "garage", EndTime: time.Now()})

	assertNothingWaits(t, p)
}

// A track whose event the cooldown suppressed still ends.
func TestEndOfACooldownSuppressedEventIsNotParked(t *testing.T) {
	cfg := &config.Config{}
	cfg.Recording.MaxEventDuration = time.Hour
	cfg.Events.CooldownSeconds = 60
	p := newLoopProcessor(t, cfg)
	ctx := context.Background()

	p.acceptEvent(ctx, camera.Event{ID: "first", CameraName: "front", Label: "person", Timestamp: time.Now()})
	p.handleEnd(ctx, camera.EventEnd{EventID: "first", CameraName: "front", EndTime: time.Now()})
	p.acceptEvent(ctx, camera.Event{ID: "suppressed", CameraName: "front", Label: "person", Timestamp: time.Now()})
	if _, open := p.active["suppressed"]; open {
		t.Fatal("the cooldown did not suppress the second event")
	}
	p.handleEnd(ctx, camera.EventEnd{EventID: "suppressed", CameraName: "front", EndTime: time.Now()})

	assertNothingWaits(t, p)
}

// The end can be serviced before the event it belongs to, also when that
// event is then suppressed.
func TestEndParkedBeforeASuppressedEventIsDropped(t *testing.T) {
	cfg := &config.Config{}
	cfg.Recording.MaxEventDuration = time.Hour
	cfg.Events.CooldownSeconds = 60
	p := newLoopProcessor(t, cfg)
	ctx := context.Background()

	p.acceptEvent(ctx, camera.Event{ID: "first", CameraName: "front", Label: "person", Timestamp: time.Now()})
	p.handleEnd(ctx, camera.EventEnd{EventID: "first", CameraName: "front", EndTime: time.Now()})
	p.handleEnd(ctx, camera.EventEnd{EventID: "suppressed", CameraName: "front", EndTime: time.Now()})
	p.acceptEvent(ctx, camera.Event{ID: "suppressed", CameraName: "front", Label: "person", Timestamp: time.Now()})

	assertNothingWaits(t, p)
}

// An end nothing accounts for is still parked, so that its event can adopt it
// and a lost one is reported.
func TestEndOfAnUnknownEventIsStillParked(t *testing.T) {
	cfg := &config.Config{}
	cfg.Recording.MaxEventDuration = time.Hour
	p := newLoopProcessor(t, cfg)

	p.handleEnd(context.Background(), camera.EventEnd{EventID: "early", CameraName: "front", EndTime: time.Now()})

	if _, parked := p.pendingEnds["early"]; !parked {
		t.Error("an end ahead of its event was not parked")
	}
}

func TestSettledEventsAreCapped(t *testing.T) {
	p := &Processor{settled: make(map[string]time.Time)}
	p.settled["oldest"] = time.Now().Add(-time.Hour)
	for i := range maxSettledEvents + 10 {
		p.settle("event-" + strconv.Itoa(i))
	}
	if got := len(p.settled); got > maxSettledEvents {
		t.Fatalf("remembered %d settled events, want at most %d", got, maxSettledEvents)
	}
	if _, kept := p.settled["oldest"]; kept {
		t.Error("the oldest settled event survived eviction")
	}
}

func TestFeedbackDoesNotSilenceNextPerson(t *testing.T) {
	cfg := config.Defaults()
	cfg.Events.CooldownSeconds = 60
	p := newLoopProcessor(t, cfg)
	first := camera.Event{ID: "repeat", CameraName: "front", Label: "person", Category: camera.CategoryDetection, Timestamp: time.Now(), FeedbackMatch: true}
	p.acceptEvent(t.Context(), first)
	p.handleEnd(t.Context(), camera.EventEnd{EventID: first.ID, CameraName: first.CameraName, EndTime: time.Now()})
	next := camera.Event{ID: "visitor", CameraName: "front", Label: "person", Category: camera.CategoryAlert, Timestamp: time.Now()}
	p.acceptEvent(t.Context(), next)
	if got, err := p.options.DB.GetEventByID(next.ID); err != nil || got == nil {
		t.Fatalf("quiet repeat hid a different person: %v", err)
	}
}
