package event

import (
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/detect"
)

func TestFaceBatchSelectedBeforeItsQueuedEvent(t *testing.T) {
	cfg := config.Defaults()
	cfg.Recording.MaxEventDuration = time.Minute
	p := newLoopProcessor(t, cfg)
	events := make(chan camera.Event, 100)
	p.options.Inputs.Events = events
	now := time.Now()
	events <- camera.Event{ID: "other", CameraName: "side", Label: "person", Timestamp: now}
	events <- camera.Event{ID: "ring", CameraName: "front", Label: "doorbell", Kind: camera.EventKindDoorbell, Timestamp: now}

	// Both channels are ready. Service the face first, then an unrelated
	// camera and finally the ring with an end already waiting for it.
	p.handleFaces(camera.FaceEvent{
		EventID: "ring", Camera: "front", Kind: camera.EventKindDoorbell,
		Results: []detect.FaceResult{
			{Embedding: []float32{1, 0}, CropPath: "first.jpg", Confidence: 0.9},
			{Embedding: []float32{0, 1}, CropPath: "second.jpg", Confidence: 0.8},
		},
	})
	p.handleEnd(t.Context(), camera.EventEnd{EventID: "ring", CameraName: "front", EndTime: now.Add(time.Second)})
	p.acceptEvent(t.Context(), <-events)
	p.acceptEvent(t.Context(), <-events)

	faces, err := p.options.DB.ListUnmatchedFaces(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(faces) != 2 {
		t.Fatalf("stored %d faces, want both results linked to the ring", len(faces))
	}
	crops := map[string]bool{}
	for _, face := range faces {
		if face.EventID != "ring" || face.Camera != "front" {
			t.Errorf("face attached to %q on %q", face.EventID, face.Camera)
		}
		crops[face.CropPath] = true
	}
	if !crops["first.jpg"] || !crops["second.jpg"] {
		t.Fatalf("stored crops = %v", crops)
	}
}

func TestPendingFacesStopAtOriginalQueueBoundary(t *testing.T) {
	cfg := config.Defaults()
	cfg.Recording.MaxEventDuration = time.Minute
	cfg.Events.CooldownSeconds = 60
	p := newLoopProcessor(t, cfg)
	events := make(chan camera.Event, 100)
	p.options.Inputs.Events = events
	ctx := t.Context()
	now := time.Now()
	suppressed := camera.Event{ID: "suppressed", CameraName: "side", Label: "person", Timestamp: now}
	p.cooldowns[cooldownKey(suppressed)] = cooldown{end: now}
	events <- suppressed
	p.handleFaces(camera.FaceEvent{EventID: "missing", Camera: "front",
		Results: []detect.FaceResult{{Embedding: []float32{1, 0}}}})
	// A new arrival cannot extend the wait, even when the only queued
	// event is suppressed and never inserted.
	events <- camera.Event{ID: "new", CameraName: "front", Label: "person", Timestamp: now}
	p.acceptEvent(ctx, <-events)
	if p.pendingFaces != nil {
		t.Fatal("declined event did not count toward the original queue boundary")
	}
	p.acceptEvent(ctx, <-events)
	p.handleTimeout(ctx, "new")
	p.handleFaces(camera.FaceEvent{EventID: "new", Camera: "front",
		Results: []detect.FaceResult{{Embedding: []float32{0, 1}}}})
	rows, err := p.options.DB.ListUnmatchedFaces(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].EventID != "new" {
		t.Fatal("expected only the late match for the persisted, timed-out event")
	}
}

func TestQueuedFacesDiscardedWhenParentInsertFails(t *testing.T) {
	cfg := config.Defaults()
	cfg.Recording.MaxEventDuration = time.Minute
	p := newLoopProcessor(t, cfg)
	events := make(chan camera.Event, 100)
	p.options.Inputs.Events = events
	parent := camera.Event{ID: "duplicate", CameraName: "front", Label: "person", Timestamp: time.Now()}
	events <- parent
	p.handleFaces(camera.FaceEvent{EventID: parent.ID, Camera: parent.CameraName,
		Results: []detect.FaceResult{{Embedding: []float32{1, 0}}}})
	// Force the processor's insert to fail. The existing row would satisfy
	// the foreign key if the processor incorrectly continued with the faces.
	if err := p.options.DB.SaveEvent(parent); err != nil {
		t.Fatal(err)
	}
	p.acceptEvent(t.Context(), <-events)
	if p.pendingFaces != nil {
		t.Fatal("failed insert blocked later face batches")
	}
	ids, err := p.options.DB.FaceEventIDs()
	if err != nil || len(ids) != 0 {
		t.Fatalf("face links after failed insert = %v, error %v", ids, err)
	}
}
