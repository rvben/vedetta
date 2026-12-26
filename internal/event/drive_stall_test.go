package event

import (
	"context"
	"errors"
	"image"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.opentelemetry.io/otel/trace/noop"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/recording"
)

type slowSnapshotSaver struct {
	delay time.Duration
	saved bool
}

func (s *slowSnapshotSaver) SaveEventSnapshot(camera.Event, *image.RGBA, string) (string, error) {
	time.Sleep(s.delay)
	s.saved = true
	return "/resolved/event.jpg", nil
}

type timedPublisher struct {
	recordingPublisher
	events []camera.Event
	at     time.Time
}

func (p *timedPublisher) PublishEvent(ev camera.Event, _ []string) error {
	p.events = append(p.events, ev)
	p.at = time.Now()
	return nil
}

func ringWithPicture() camera.Event {
	return camera.Event{
		ID: "event", CameraName: "front", Label: "doorbell",
		Kind: camera.EventKindDoorbell, Category: camera.CategoryAlert,
		Timestamp: time.Now(), SnapshotImage: image.NewRGBA(image.Rect(0, 0, 2, 2)),
		SnapshotPath: "/pending/event.jpg",
	}
}

func TestSlowPictureDoesNotHoldUpTheAnnouncements(t *testing.T) {
	for _, tc := range []struct {
		name         string
		delay, after time.Duration
		withPicture  bool
	}{
		{name: "in time", delay: time.Second, after: time.Second, withPicture: true},
		{name: "too late", delay: time.Hour, after: snapshotWait},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				saver := &slowSnapshotSaver{delay: tc.delay}
				publisher := &timedPublisher{}
				notifier := &artifactNotifier{}
				started := time.Now()

				EmitEventArtifacts(t.Context(), noop.NewTracerProvider().Tracer("test"), saver, publisher, notifier, 80, ringWithPicture())

				if len(publisher.events) != 1 || len(notifier.immediate) != 1 || len(publisher.snapshots) != 1 {
					t.Fatalf("%d events, %d notifications and %d pictures sent, want one each",
						len(publisher.events), len(notifier.immediate), len(publisher.snapshots))
				}
				if after := publisher.at.Sub(started); after != tc.after {
					t.Errorf("announced after %v, want %v", after, tc.after)
				}
				for what, ev := range map[string]camera.Event{"MQTT": publisher.events[0], "notification": notifier.immediate[0]} {
					if ev.SnapshotAvailable != tc.withPicture || (ev.SnapshotPath == "/resolved/event.jpg") != tc.withPicture {
						t.Errorf("%s: picture %q, available %v, want available %v", what, ev.SnapshotPath, ev.SnapshotAvailable, tc.withPicture)
					}
				}
				// The processor closes the database after its running emits returned.
				if !saver.saved || time.Since(started) != tc.delay {
					t.Errorf("returned after %v with the picture saved: %v", time.Since(started), saver.saved)
				}
			})
		})
	}
}

// stalledRecorder has a drive that answers after a while, and then fails a
// number of clips for another reason.
type stalledRecorder struct {
	answered chan struct{}
	notReady int

	mu       sync.Mutex
	stalls   int
	attempts int
	saved    bool
}

func (r *stalledRecorder) save(failures int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.answered:
	default:
		// Every stall ends at a retry of the drive, and the drive still hangs.
		r.stalls++
		answered := r.answered
		if r.stalls < 20 {
			answered = make(chan struct{})
			close(answered)
		}
		return recording.StalledDriveErrorForTest(answered)
	}
	r.attempts++
	if r.attempts <= failures {
		return errors.New("clip not ready")
	}
	r.saved = true
	return nil
}

func (r *stalledRecorder) SaveEventSnapshot(camera.Event, *image.RGBA, string) (string, error) {
	return "/resolved/event.jpg", r.save(0)
}

func (r *stalledRecorder) SaveClip(context.Context, camera.Event) (recording.ClipStats, error) {
	return recording.ClipStats{}, r.save(r.notReady)
}

func (*stalledRecorder) CameraURL(string) string { return "" }

func (*stalledRecorder) StartTemporaryRecording(context.Context, string, string) {}

func TestPictureIsSavedOnceTheDriveAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		saver := &stalledRecorder{answered: make(chan struct{})}
		time.AfterFunc(time.Hour, func() { close(saver.answered) })
		EmitEventArtifacts(t.Context(), noop.NewTracerProvider().Tracer("test"), saver, nil, nil, 80, ringWithPicture())
		if !saver.saved {
			t.Errorf("the picture is lost after %d stalls", saver.stalls)
		}
	})
}

// The drive costs a clip none of its attempts: it still gets all five.
func TestClipIsSavedOnceTheDriveAnswers(t *testing.T) {
	for _, tc := range []struct {
		name     string
		notReady int
		saved    bool
	}{
		{"ready at the last attempt", 4, true},
		{"never ready", 5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rec := &stalledRecorder{answered: make(chan struct{}), notReady: tc.notReady}
				time.AfterFunc(time.Hour, func() { close(rec.answered) })
				p := &Processor{options: Options{
					Config: &config.Config{}, Tracer: noop.NewTracerProvider().Tracer("test"), Recorder: rec,
				}}
				p.extractClip(t.Context(), ringWithPicture())
				if rec.saved != tc.saved || rec.attempts != 5 || rec.stalls != 20 {
					t.Errorf("saved %v after %d attempts and %d stalls, want %v after 5 and 20", rec.saved, rec.attempts, rec.stalls, tc.saved)
				}
			})
		})
	}
}

func TestWaitingForTheDriveEndsAtShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &stalledRecorder{answered: make(chan struct{}), stalls: 20}
		p := &Processor{options: Options{
			Config: &config.Config{}, Tracer: noop.NewTracerProvider().Tracer("test"), Recorder: rec,
		}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		started := time.Now()
		p.extractClip(ctx, ringWithPicture())
		EmitEventArtifacts(ctx, noop.NewTracerProvider().Tracer("test"), rec, nil, nil, 80, ringWithPicture())
		if rec.saved || time.Since(started) > time.Minute+snapshotWait {
			t.Errorf("saved %v, returned %v after the shutdown", rec.saved, time.Since(started)-time.Minute)
		}
	})
}
