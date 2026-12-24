package detect

import (
	"errors"
	"image"
	"sync/atomic"
	"testing"
	"time"
)

func newLoadTestRecognizer(t *testing.T, load func() (faceModels, error)) *FaceRecognizer {
	t.Helper()
	fr := NewFaceRecognizer(FaceRecognizerConfig{})
	fr.load = load
	fr.retryMin = time.Millisecond
	t.Cleanup(fr.Close)
	return fr
}

func waitAvailability(t *testing.T, fr *FaceRecognizer, want error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if errors.Is(fr.Availability(), want) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("availability = %v, want %v", fr.Availability(), want)
}

// The models may only be used for non-commercial research, so an installation
// that never asks for face recognition must never fetch them.
func TestFaceModelsAreNotLoadedUntilEnabled(t *testing.T) {
	var loads atomic.Int32
	fr := newLoadTestRecognizer(t, func() (faceModels, error) {
		loads.Add(1)
		return faceModels{}, nil
	})
	frame := image.NewRGBA(image.Rect(0, 0, 200, 200))
	box := [4]int{0, 0, 200, 200}

	if got := fr.DetectAndEmbed(frame, box); got != nil {
		t.Fatalf("switched off, DetectAndEmbed returned %v", got)
	}
	if got := fr.TryDetectFaces(frame, box); got != nil {
		t.Fatalf("switched off, TryDetectFaces returned %v", got)
	}
	fr.SetEnabled(false)
	if err := fr.Availability(); !errors.Is(err, ErrFaceRecognitionOff) {
		t.Fatalf("availability = %v, want off", err)
	}
	time.Sleep(20 * time.Millisecond)
	if n := loads.Load(); n != 0 {
		t.Fatalf("models loaded %d times while switched off", n)
	}

	fr.SetEnabled(true)
	waitAvailability(t, fr, nil)
	fr.SetEnabled(false)
	if err := fr.Availability(); !errors.Is(err, ErrFaceRecognitionOff) {
		t.Fatalf("availability after switching off = %v, want off", err)
	}
	fr.SetEnabled(true)
	if err := fr.Availability(); err != nil {
		t.Fatalf("availability after switching back on = %v", err)
	}
	if n := loads.Load(); n != 1 {
		t.Fatalf("models loaded %d times, want once", n)
	}
}

func TestFaceModelLoadRetriesAfterFailure(t *testing.T) {
	var loads atomic.Int32
	fr := newLoadTestRecognizer(t, func() (faceModels, error) {
		if loads.Add(1) < 3 {
			return faceModels{}, errors.New("no network")
		}
		return faceModels{}, nil
	})
	fr.SetEnabled(true)
	waitAvailability(t, fr, nil)
	if n := loads.Load(); n != 3 {
		t.Fatalf("models loaded after %d attempts, want 3", n)
	}
}

// Switching off and on again is what someone does after fixing the network, so
// it must not leave them waiting for the rest of a long pause.
func TestFaceModelLoadRetriesAtOnceWhenSwitchedOnAgain(t *testing.T) {
	var loads atomic.Int32
	fr := newLoadTestRecognizer(t, func() (faceModels, error) {
		if loads.Add(1) == 1 {
			return faceModels{}, errors.New("no network")
		}
		return faceModels{}, nil
	})
	fr.retryMin = time.Hour
	fr.SetEnabled(true)
	waitAvailability(t, fr, ErrFaceModelsFailed)
	fr.SetEnabled(false)
	fr.SetEnabled(true)
	waitAvailability(t, fr, nil)
}

func TestClosingEndsAWaitingFaceModelLoader(t *testing.T) {
	fr := newLoadTestRecognizer(t, func() (faceModels, error) {
		return faceModels{}, errors.New("no network")
	})
	fr.retryMin = time.Hour
	fr.SetEnabled(true)
	waitAvailability(t, fr, ErrFaceModelsFailed)
	fr.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		fr.stateMu.Lock()
		loading := fr.loading
		fr.stateMu.Unlock()
		if !loading {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("loader still waiting after Close")
		}
		time.Sleep(time.Millisecond)
	}
	fr.SetEnabled(true)
	if err := fr.Availability(); !errors.Is(err, ErrFaceRecognitionOff) {
		t.Fatalf("closed recognizer switched on: %v", err)
	}
}
