package camera

import (
	"image"
	"runtime"
	"testing"

	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/media"
)

// A track outside every zone can linger indefinitely. Eagerly copying pixels
// for it on every frame puts sustained pressure on the heap.
func TestRunTrackingPipeline_OutOfZoneTrackDoesNotCopyFrameEveryFrame(t *testing.T) {
	const (
		detW       = 640 // detection-stream resolution
		detH       = 480
		fullW      = 1920 // full-resolution snapshot (main stream)
		fullH      = 1080
		iterations = 200
	)

	cam := NewTestCamera("zonecam")
	cam.tracker = detect.NewTracker(30, 3)
	cam.eventSnapDir = t.TempDir()
	// A zone in the bottom-right corner. The detection below sits in the
	// top-left, so it matches no zone and can never be confirmed into an event.
	cam.zones = []Zone{makeTestZone("corner", 0.6, 0.6, 0.95, 0.95, nil)}
	// Exercise a dual-stream camera with a main-stream image available.
	cam.snapConsumer = media.NewTestSnapshotConsumer(image.NewRGBA(image.Rect(0, 0, fullW, fullH)))

	buf := make([]byte, detW*detH*3)
	dets := []detect.Detection{{
		Label: "person",
		Score: 0.9,
		Box:   [4]int{20, 20, 120, 120}, // bottom-center anchor ~ (0.11, 0.25)
	}}

	// Sanity: the detection really is outside every configured zone.
	if matched := MatchZones(cam.zones, dets[0].Box, dets[0].Label, detW, detH); len(matched) != 0 {
		t.Fatalf("test setup wrong: detection should match no zone, matched %d", len(matched))
	}

	// Warm the tracker past minHits so the out-of-zone object is a confirmed,
	// returned track for the whole measurement window.
	for range 5 {
		cam.runTrackingPipeline(dets, rgbFrame(buf, detW, detH))
	}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range iterations {
		cam.runTrackingPipeline(dets, rgbFrame(buf, detW, detH))
	}
	runtime.ReadMemStats(&after)

	allocated := after.TotalAlloc - before.TotalAlloc

	// One main-stream image leaves room for bookkeeping but is far less
	// than a detection-frame copy on each of the 200 iterations.
	frameBytes := uint64(fullW * fullH * 4)
	if allocated >= frameBytes {
		t.Fatalf("out-of-zone track allocated %d bytes over %d frames (%.1f KB/frame); "+
			"expected < one full-res frame (%d bytes). Full-resolution snapshot copies are "+
			"not deferred for tracks that never emit an event.",
			allocated, iterations, float64(allocated)/float64(iterations)/1024, frameBytes)
	}
}

// Even a just-arrived main-stream keyframe can show a different moment.
// The saved pixels and the MQTT overlay must both match the confirming frame.
func TestRunTrackingPipeline_SnapshotUsesConfirmingFrame(t *testing.T) {
	const w, h = 640, 360
	events := make(chan Event, 1)
	cam := NewTestCamera("snapcam")
	cam.tracker = detect.NewTracker(30, 3)
	cam.eventSnapDir = t.TempDir()
	cam.events = events
	cam.snapConsumer = media.NewTestSnapshotConsumer(image.NewRGBA(image.Rect(0, 0, 2560, 1440)))

	buf := make([]byte, w*h*3)
	det := detect.Detection{Label: "person", Score: .68, Box: [4]int{350, 258, 410, 359}}
	for range 2 {
		cam.runTrackingPipeline([]detect.Detection{det}, rgbFrame(buf, w, h))
	}
	det.Box = [4]int{354, 258, 413, 359}
	det.Score = .84
	buf[(300*w+380)*3+1] = 123
	cam.runTrackingPipeline([]detect.Detection{det}, rgbFrame(buf, w, h))
	clear(buf) // The decoder can reuse its buffer as soon as the call returns.

	if len(events) != 1 {
		t.Fatal("expected a start event on the confirming frame")
	}
	ev := <-events
	if ev.Box != det.Box || ev.Score != det.Score {
		t.Errorf("event box %v score %v, want %v score %v", ev.Box, ev.Score, det.Box, det.Score)
	}
	for name, img := range map[string]*image.RGBA{"stored": ev.SnapshotImage, "MQTT": ev.AnnotatedImage} {
		if img == nil || img.Bounds() != image.Rect(0, 0, w, h) || img.RGBAAt(380, 300).G != 123 {
			t.Fatalf("%s snapshot lost the subject from the confirming frame", name)
		}
	}
	if ev.SnapshotImage.RGBAAt(354, 300).R != 0 || ev.AnnotatedImage.RGBAAt(354, 300).R == 0 {
		t.Error("only the MQTT image should have a box at the detected position")
	}
}

func TestRunTrackingPipeline_SnapshotOmitsUnmatchedTracks(t *testing.T) {
	events := make(chan Event, 2)
	cam := NewTestCamera("snapcam")
	cam.tracker = detect.NewTracker(30, 3)
	cam.eventSnapDir = t.TempDir()
	cam.events = events
	frame := rgbFrame(make([]byte, 320*180*3), 320, 180)
	for _, x := range []int{20, 220} {
		det := detect.Detection{Label: "person", Score: .9, Box: [4]int{x, 40, x + 60, 160}}
		for range 3 {
			cam.runTrackingPipeline([]detect.Detection{det}, frame)
		}
	}
	if len(events) != 2 {
		t.Fatal("expected two distinct tracks")
	}
	<-events
	img := (<-events).AnnotatedImage
	if img == nil || img.RGBAAt(220, 100).R == 0 || img.RGBAAt(20, 100).R != 0 {
		t.Fatal("MQTT snapshot should mark only the person present in this frame")
	}
}

func TestRunTrackingPipeline_DroppedStartWaitsForFreshMatch(t *testing.T) {
	events := make(chan Event, 1)
	events <- Event{ID: "busy"}
	cam := NewTestCamera("snapcam")
	cam.tracker = detect.NewTracker(30, 3)
	cam.eventSnapDir = t.TempDir()
	cam.events = events
	frame := rgbFrame(make([]byte, 320*180*3), 320, 180)
	det := detect.Detection{Label: "person", Score: .85, Box: [4]int{20, 40, 80, 160}}
	for range 3 {
		cam.runTrackingPipeline([]detect.Detection{det}, frame)
	}
	<-events
	cam.runTrackingPipeline(nil, frame)
	if len(events) != 0 {
		t.Fatal("retried a dropped event using an empty frame")
	}
	det.Box[0] += 5
	cam.runTrackingPipeline([]detect.Detection{det}, frame)
	if len(events) != 1 || (<-events).Box != det.Box {
		t.Fatal("expected retry with the next matched box")
	}
}
