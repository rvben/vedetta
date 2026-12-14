package camera

import (
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/detect"
	"testing"
	"time"
)

type testSceneStore struct {
	values   map[string]string
	feedback []Reference
}

func (s *testSceneStore) GetKV(key string) (string, bool, error) {
	v, ok := s.values[key]
	return v, ok, nil
}
func (s *testSceneStore) SetKV(key, value string) error              { s.values[key] = value; return nil }
func (s *testSceneStore) FalsePositives(string) ([]Reference, error) { return s.feedback, nil }

func sceneCamera(t *testing.T, s *testSceneStore, name string) (*Camera, chan Event) {
	t.Helper()
	starts := make(chan Event, 8)
	c := NewCamera(config.CameraConfig{Name: name}, nil, config.MotionConfig{}, starts, make(chan EventEnd, 8), nil, nil, "", 85, config.RecordingConfig{Path: t.TempDir(), MaxEventDuration: 2 * time.Minute}, nil, nil, nil, nil)
	c.scene = newScene(name, s, nil)
	return c, starts
}
func sceneObserve(c *Camera, label string, x int, shade byte) {
	data := make([]byte, 160*120*3)
	for i := range data {
		data[i] = shade
	}
	f := rgbFrame(data, 160, 120)
	for range 3 {
		c.runTrackingPipeline([]detect.Detection{{Label: label, Score: .9, Box: [4]int{x, 20, x + 64, 90}}}, f)
	}
}

func TestParkedAcrossRestart(t *testing.T) {
	for _, label := range []string{"bicycle", "car"} {
		t.Run(label, func(t *testing.T) {
			s := &testSceneStore{values: map[string]string{}}
			c, events := sceneCamera(t, s, "garage")
			sceneObserve(c, label, 20, 90)
			if len(events) != 1 || (<-events).Category != CategoryDetection {
				t.Fatal("missing initial parked detection")
			}
			c.scene.close()
			for _, tc := range []struct {
				name, camera, label string
				x                   int
				shade               byte
			}{
				{"another camera", "porch", label, 20, 90}, {"other spot", "garage", label, 80, 90}, {"changed view", "garage", label, 20, 150}, {"person", "garage", "person", 20, 90},
			} {
				t.Run(tc.name, func(t *testing.T) {
					copyStore := &testSceneStore{values: map[string]string{}}
					for k, v := range s.values {
						copyStore.values[k] = v
					}
					next, ev := sceneCamera(t, copyStore, tc.camera)
					defer next.scene.close()
					sceneObserve(next, tc.label, tc.x, tc.shade)
					if len(ev) != 1 {
						t.Fatal("unrelated sighting was suppressed")
					}
				})
			}
			next, ev := sceneCamera(t, s, "garage")
			sceneObserve(next, label, 22, 93)
			if len(ev) != 0 {
				next.scene.close()
				t.Fatal("restart generated a duplicate parked event")
			}
			sceneObserve(next, label, 44, 93)
			next.scene.close()
			if len(ev) != 1 || (<-ev).Category != CategoryAlert {
				t.Fatal("restored vehicle departure must alert")
			}
			after, ev := sceneCamera(t, s, "garage")
			defer after.scene.close()
			sceneObserve(after, label, 20, 90)
			if len(ev) != 1 {
				t.Fatal("departure must clear durable memory")
			}
		})
	}
}

func TestFeedbackOnlyQuietsUnchangedStationaryImage(t *testing.T) {
	for _, tc := range []struct {
		name, label string
		x           int
		shade       byte
	}{
		{"changed pixels", "person", 20, 170}, {"motion", "person", 40, 90},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := Reference{Label: "person", Box: [4]int{20, 20, 84, 90}, Width: 160, Height: 120, Pixels: make([]byte, 8*8*3)}
			for i := range ref.Pixels {
				ref.Pixels[i] = 90
			}
			s := &testSceneStore{values: map[string]string{}, feedback: []Reference{ref}}
			c, events := sceneCamera(t, s, "garage")
			defer c.scene.close()
			sceneObserve(c, "person", 20, 91)
			if len(events) != 1 {
				t.Fatal("keep evidence for a repeat")
			}
			first := <-events
			if first.Category != CategoryDetection {
				t.Fatal("unchanged false positive alerted")
			}
			sceneObserve(c, tc.label, tc.x, tc.shade)
			if len(events) != 1 {
				t.Fatal("expected new alert")
			}
			if alert := <-events; alert.Category != CategoryAlert || alert.PreviousDetectionID != first.ID {
				t.Fatal("must alert with fresh evidence and bypass its own cooldown")
			}
		})
	}
}

func TestParkedAfterArrivalAndLightChange(t *testing.T) {
	for _, arrives := range []bool{false, true} {
		s := &testSceneStore{values: map[string]string{}}
		c, _ := sceneCamera(t, s, "garage")
		if arrives {
			sceneObserve(c, "car", 55, 90)
		}
		for range 5 {
			sceneObserve(c, "car", 20, 90)
		}
		if len(c.scene.parked) != 1 || c.scene.parked[0].Box[0] != 20 {
			c.scene.close()
			t.Errorf("missing settled vehicle, arrives=%v", arrives)
			continue
		}
		for _, shade := range []byte{95, 100, 105} {
			c.scene.parked[0].Seen = time.Now().Add(-time.Minute)
			sceneObserve(c, "car", 20, shade)
		}
		c.scene.close()
		next, ev := sceneCamera(t, s, "garage")
		sceneObserve(next, "car", 20, 105)
		next.scene.close()
		if len(ev) != 0 {
			t.Errorf("forgot parked vehicle after gradual lighting change, arrives=%v", arrives)
		}
	}
}

func TestFeedbackBriefGlare(t *testing.T) {
	ref := Reference{Label: "person", Box: [4]int{20, 20, 84, 90}, Width: 160, Height: 120, Pixels: make([]byte, 8*8*3)}
	s := &testSceneStore{values: map[string]string{}, feedback: []Reference{ref}}
	c, ev := sceneCamera(t, s, "garage")
	defer c.scene.close()
	sceneObserve(c, "person", 20, 0)
	frame := rgbFrame(make([]byte, 160*120*3), 160, 120)
	for i := range frame.rgb {
		frame.rgb[i] = 190
	}
	c.runTrackingPipeline([]detect.Detection{{Label: "person", Score: .9, Box: ref.Box}}, frame)
	sceneObserve(c, "person", 20, 0)
	if len(ev) != 1 || (<-ev).Category != CategoryDetection {
		t.Fatal("one flash created an alert")
	}
}

func TestParkedNightMode(t *testing.T) {
	s := &testSceneStore{values: map[string]string{}}
	c, _ := sceneCamera(t, s, "garage")
	sceneObserve(c, "car", 20, 90)
	c.scene.parked[0].Seen = time.Now().Add(-6 * time.Minute)
	sceneObserve(c, "car", 20, 180)
	c.scene.close()
	next, ev := sceneCamera(t, s, "garage")
	defer next.scene.close()
	sceneObserve(next, "car", 20, 180)
	if len(ev) != 0 {
		t.Fatal("sustained night mode lost the stationary vehicle")
	}
	sceneObserve(next, "car", 44, 180)
	if len(ev) != 1 || (<-ev).Category != CategoryAlert {
		t.Fatal("departure lost after night mode")
	}
}

func TestFeedbackWhilePersonTrackIsActive(t *testing.T) {
	s := &testSceneStore{values: map[string]string{}}
	c, events := sceneCamera(t, s, "garage")
	defer c.scene.close()
	sceneObserve(c, "person", 20, 0)
	if len(events) != 1 {
		t.Fatal("missing initial alert")
	}
	first := <-events
	ref := Reference{EventID: first.ID, Label: "person", Box: first.Box, Width: 160, Height: 120, Pixels: make([]byte, 192)}
	c.scene.feedback.Store(&[]Reference{ref})
	sceneObserve(c, "person", 20, 0)
	if len(events) != 0 {
		t.Fatal("unchanged object triggered twice")
	}
	sceneObserve(c, "person", 44, 0)
	if len(events) != 1 || (<-events).Category != CategoryAlert {
		t.Fatal("movement after a live correction needs fresh evidence")
	}
}
