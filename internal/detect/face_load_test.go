package detect

import (
	"errors"
	"image"
	"path/filepath"
	"strings"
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

// The models are fetched for people who ask for face recognition. An
// installation that never does must not download them.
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

// Stored faces are embedded again before the first new face is matched, so the
// feature is not ready until that is done, and a failure is tried again.
func TestFaceModelsWaitForPrepare(t *testing.T) {
	dir := t.TempDir()
	model := string(constantModel([]int64{1, 3, faceEmbedderInputSize, faceEmbedderInputSize}, []int64{1, FaceEmbeddingDim}))
	detectorPath, embedderPath := filepath.Join(dir, "detector.onnx"), filepath.Join(dir, "embedder.onnx")
	writeTestFile(t, detectorPath, model)
	writeTestFile(t, embedderPath, model)

	var fr *FaceRecognizer
	var calls atomic.Int32
	prepared := make(chan error, 1)
	fr = NewFaceRecognizer(FaceRecognizerConfig{
		DetectorModelPath: detectorPath,
		EmbedderModelPath: embedderPath,
		Prepare: func(embed func(*image.RGBA) ([]float32, error)) error {
			if calls.Add(1) == 1 {
				return errors.New("database is locked")
			}
			// The detector here has no outputs for a face, which is an error.
			// It shows that the loaded detector looks at the saved image.
			_, err := embed(image.NewRGBA(image.Rect(0, 0, AlignedFaceSize, AlignedFaceSize)))
			prepared <- errors.Join(fr.Availability(), err)
			return nil
		},
	})
	fr.retryMin = time.Millisecond
	t.Cleanup(fr.Close)

	fr.SetEnabled(true)
	waitAvailability(t, fr, nil)
	if n := calls.Load(); n != 2 {
		t.Fatalf("prepared %d times, want 2", n)
	}
	during := <-prepared
	if !errors.Is(during, ErrFaceModelsFailed) {
		t.Errorf("availability while preparing = %v, want not ready", during)
	}
	if !strings.Contains(during.Error(), "face detector has no output") {
		t.Errorf("embedding while preparing gave %v, want the answer of the loaded detector", during)
	}
}
