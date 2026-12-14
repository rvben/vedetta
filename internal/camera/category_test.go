package camera

import (
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/detect"
)

func TestVehicleMovementAfterConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		travel int
		zone   bool
		moved  bool
	}{
		{"parked", 0, false, false},
		{"threshold", 30, false, false},
		{"slow departure", 45, false, true},
		{"outside zone", 45, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := make(chan Event, 1)
			ends := make(chan EventEnd, 1)
			c := NewCamera(config.CameraConfig{Name: "front"}, nil, config.MotionConfig{}, events, ends, nil,
				nil, "", 85, config.RecordingConfig{Path: t.TempDir(), MaxEventDuration: time.Minute}, nil, nil, nil, nil)
			if tc.zone {
				// The bottom center leaves the zone at x=192, before movement qualifies.
				c.SetZones([]Zone{{Name: "drive", Enabled: true, Points: [][]float64{{0, 0}, {.3, 0}, {.3, 1}, {0, 1}}}})
			}
			for i := range 10 {
				x := 60 + min(i*5, tc.travel)
				c.runTrackingPipeline([]detect.Detection{{Label: "car", Score: .9, Box: [4]int{x, 50, x + 200, 150}}}, rgbFrame(nil, 640, 480))
			}
			if len(events) != 1 {
				t.Fatalf("got %d starts, want one", len(events))
			}
			event := <-events
			if event.Category != CategoryDetection || event.VehicleMotion == nil {
				t.Fatal("expected an initially stationary car")
			}
			// A parked track has the extended disappearance budget.
			for range 1501 {
				c.runTrackingPipeline(nil, rgbFrame(nil, 640, 480))
			}
			if len(ends) != 1 || (<-ends).EventID != event.ID || len(events) != 0 {
				t.Fatal("expected one matching end and no second start")
			}
			if got := event.VehicleMotion.Finish(); got != tc.moved {
				t.Errorf("moved = %t, want %t", got, tc.moved)
			}
		})
	}
}

func TestVehicleDepartureRetriesAfterRecordingLimit(t *testing.T) {
	events := make(chan Event, 1)
	ends := make(chan EventEnd, 2)
	c := NewCamera(config.CameraConfig{Name: "front"}, nil, config.MotionConfig{}, events, ends, nil,
		nil, "", 85, config.RecordingConfig{Path: t.TempDir(), MaxEventDuration: time.Nanosecond}, nil, nil, nil, nil)
	detectCar := func(x int) {
		c.runTrackingPipeline([]detect.Detection{{Label: "car", Score: .9, Box: [4]int{x, 50, x + 200, 150}}}, rgbFrame(nil, 640, 480))
	}
	for range 3 {
		detectCar(60)
	}
	if len(events) != 1 {
		t.Fatal("missing parked event")
	}
	first := <-events
	// No consumer has serviced the start or the recording deadline yet.
	events <- Event{ID: "busy"}
	detectCar(100)
	if (<-events).ID != "busy" || len(ends) != 0 {
		t.Fatal("retired the track before its new event could be queued")
	}
	c.runTrackingPipeline(nil, rgbFrame(nil, 640, 480))
	if len(events) != 0 {
		t.Fatal("created a departure on a frame without a match")
	}
	detectCar(105)
	detectCar(110)
	if len(events) != 1 || len(ends) != 1 || (<-ends).EventID != first.ID {
		t.Fatal("expected one replacement and one end for the parked event")
	}
	next := <-events
	if next.PreviousDetectionID != first.ID || next.ID == first.ID || next.TrackID != first.TrackID || next.Category != CategoryAlert {
		t.Fatalf("unexpected departure: %+v", next)
	}
}

func TestEventCategory(t *testing.T) {
	cases := []struct {
		label string
		moved bool
		want  string
	}{
		{"car", false, CategoryDetection},        // parked car -> low priority
		{"car", true, CategoryAlert},             // car traveling -> alert
		{"truck", false, CategoryDetection},      // parked truck -> low priority
		{"motorcycle", false, CategoryDetection}, // parked motorcycle -> low priority
		{"bus", true, CategoryAlert},             // moving bus -> alert
		{"person", false, CategoryAlert},         // stationary person is still an alert
		{"person", true, CategoryAlert},
		{"dog", false, CategoryAlert}, // animals are always alerts
		{"bicycle", false, CategoryDetection},
		{"bicycle", true, CategoryAlert},
	}
	for _, c := range cases {
		if got := eventCategory(c.label, c.moved); got != c.want {
			t.Errorf("eventCategory(%q, moved=%v) = %q, want %q", c.label, c.moved, got, c.want)
		}
	}
}

// Short bursts of detections separated by quiet frames at 5 fps. The boxes
// differ by a few pixels even though the same bicycle stays on the wall.
func TestParkedVehicleAcrossSparseSightings(t *testing.T) {
	for _, label := range []string{"bicycle", "car"} {
		t.Run(label, func(t *testing.T) {
			starts := make(chan Event, 8)
			ends := make(chan EventEnd, 8)
			c := NewCamera(config.CameraConfig{Name: "garage"}, nil, config.MotionConfig{}, starts, ends, nil,
				nil, "", 85, config.RecordingConfig{Path: t.TempDir(), MaxEventDuration: 2 * time.Minute}, nil, nil, nil, nil)
			frame := rgbFrame(nil, 640, 360)
			observe := func(box [4]int) {
				for range 3 {
					c.runTrackingPipeline([]detect.Detection{{Label: label, Score: .54, Box: box}}, frame)
				}
			}
			observe([4]int{86, 225, 220, 358})
			for range 61*5 - 3 {
				c.runTrackingPipeline(nil, frame)
			}
			observe([4]int{82, 226, 217, 358})
			for range 40*5 - 3 {
				c.runTrackingPipeline(nil, frame)
			}
			observe([4]int{82, 226, 219, 358})
			if len(starts) != 1 || len(ends) != 0 || !c.tracker.HasStationaryConfirmed() {
				t.Fatalf("stationary vehicle: %d starts, %d ends, want one track eligible for reconfirmation", len(starts), len(ends))
			}
			first := <-starts
			if first.Category != CategoryDetection || first.VehicleMotion == nil || first.VehicleMotion.state.Load() != vehicleParked {
				t.Fatal("stationary vehicle should stay a low-priority detection")
			}
			// A well-established track must also end promptly on departure.
			for range 3 {
				observe([4]int{82, 226, 219, 358})
			}
			observe([4]int{115, 226, 252, 358})
			for range 32 {
				c.runTrackingPipeline(nil, frame)
			}
			if len(starts) != 0 || len(ends) != 1 || (<-ends).EventID != first.ID || !first.VehicleMotion.Finish() {
				t.Fatal("departure must promote the original detection once and end at the ordinary timeout")
			}
		})
	}
}

func TestPersonPassingParkedBicycleGetsOwnAlert(t *testing.T) {
	starts := make(chan Event, 4)
	c := NewCamera(config.CameraConfig{Name: "garage"}, nil, config.MotionConfig{}, starts, nil, nil,
		nil, "", 85, config.RecordingConfig{Path: t.TempDir(), MaxEventDuration: time.Minute}, nil, nil, nil, nil)
	frame := rgbFrame(nil, 640, 360)
	for _, label := range []string{"bicycle", "person", "bicycle"} {
		for range 3 {
			c.runTrackingPipeline([]detect.Detection{{Label: label, Score: .8, Box: [4]int{82, 226, 219, 358}}}, frame)
		}
	}
	if len(starts) != 2 {
		t.Fatalf("got %d starts, want one bicycle and one person", len(starts))
	}
	bike, person := <-starts, <-starts
	if bike.Category != CategoryDetection || person.Label != "person" || person.Category != CategoryAlert || person.TrackID == bike.TrackID {
		t.Fatal("a person crossing a parked bicycle needs an independent alert")
	}
}
