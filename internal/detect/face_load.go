package detect

import (
	"errors"
	"fmt"
	"image"
	"log/slog"
	"time"

	"github.com/rvben/vedetta/internal/detect/onnxruntime"
)

const (
	faceLoadRetryMin = time.Minute
	faceLoadRetryMax = time.Hour
)

var (
	// ErrFaceRecognitionOff means no enabled zone asks for face recognition.
	ErrFaceRecognitionOff = errors.New("face recognition is off: turn it on for a zone first")
	// ErrFaceModelsLoading means the models are being downloaded or loaded.
	ErrFaceModelsLoading = errors.New("face models are still loading: try again in a few minutes")
	// ErrFaceModelsFailed means the last attempt to load the models failed.
	ErrFaceModelsFailed = errors.New("face models could not be loaded: see the Vedetta log")
)

// faceModels are the two models the pipeline runs.
type faceModels struct {
	detector *faceDetector
	embedder *faceEmbedder
}

// embedSaved returns the vector of a saved aligned face, so that it can be
// compared with the faces these models find.
func (m faceModels) embedSaved(saved *image.RGBA) ([]float32, error) {
	return embedRealigned(saved, m.detector.detect, m.embedder.embed)
}

func loadFaceModels(cfg FaceRecognizerConfig) (faceModels, error) {
	detector, err := loadFaceSession(cfg.DetectorModelPath, yunetFileName)
	if err != nil {
		return faceModels{}, fmt.Errorf("face detection model: %w", err)
	}
	embedder, err := loadFaceSession(cfg.EmbedderModelPath, faceEmbedderFileName)
	if err != nil {
		return faceModels{}, fmt.Errorf("face embedding model: %w", err)
	}
	models := faceModels{detector: &faceDetector{session: detector}, embedder: &faceEmbedder{session: embedder}}
	if cfg.Prepare != nil {
		if err := cfg.Prepare(models.embedSaved); err != nil {
			return faceModels{}, fmt.Errorf("prepare stored faces: %w", err)
		}
	}
	return models, nil
}

func loadFaceSession(configPath, fileName string) (*onnxruntime.Session, error) {
	data, _, err := loadPinnedModel(configPath, fileName)
	if err != nil {
		return nil, err
	}
	return onnxruntime.NewSession(data)
}

// SetEnabled turns face recognition on or off. The models are fetched only once
// someone asks for the feature. Turning it on loads them in the background and
// retries with growing pauses while that fails. Turning it off stops inference
// and keeps loaded models in memory.
func (fr *FaceRecognizer) SetEnabled(on bool) {
	fr.stateMu.Lock()
	defer fr.stateMu.Unlock()
	if fr.enabled == on || fr.closed {
		return
	}
	fr.enabled = on
	if !on {
		slog.Info("face recognition is off")
		return
	}
	slog.Info("face recognition is on")
	if fr.loaded {
		return
	}
	if fr.loading {
		// A waiting loader tries again now instead of finishing its pause.
		select {
		case fr.wake <- struct{}{}:
		default:
		}
		return
	}
	fr.loading = true
	go fr.loadUntilReady()
}

// Availability returns nil when faces can be detected, and otherwise the
// reason they cannot.
func (fr *FaceRecognizer) Availability() error {
	fr.stateMu.Lock()
	defer fr.stateMu.Unlock()
	switch {
	case !fr.enabled:
		return ErrFaceRecognitionOff
	case fr.loaded:
		return nil
	case fr.loadFailed:
		return ErrFaceModelsFailed
	default:
		return ErrFaceModelsLoading
	}
}

// loadUntilReady ends when the models are loaded, or when face recognition is
// off or closed at the end of an attempt or a pause.
func (fr *FaceRecognizer) loadUntilReady() {
	pause := fr.retryMin
	for {
		models, err := fr.load()
		if err == nil {
			fr.install(models)
			return
		}
		if !fr.keepLoading(true) {
			return
		}
		slog.Warn("face recognition unavailable", "error", err, "retry_in", pause)

		timer := time.NewTimer(pause)
		select {
		case <-timer.C:
		case <-fr.wake:
		case <-fr.done:
		}
		timer.Stop()
		if !fr.keepLoading(false) {
			return
		}
		pause = min(pause*2, faceLoadRetryMax)
	}
}

// keepLoading reports whether the loader should go on. When it should not, it
// marks the loader as finished in the same step, so that SetEnabled either sees
// a loader that continues or starts a new one.
func (fr *FaceRecognizer) keepLoading(failed bool) bool {
	fr.stateMu.Lock()
	defer fr.stateMu.Unlock()
	fr.loadFailed = failed || fr.loadFailed
	if fr.enabled && !fr.closed {
		return true
	}
	fr.loading, fr.loadFailed = false, false
	return false
}

func (fr *FaceRecognizer) install(models faceModels) {
	fr.mu.Lock()
	fr.models = models
	fr.mu.Unlock()

	fr.stateMu.Lock()
	fr.loaded, fr.loading, fr.loadFailed = true, false, false
	fr.stateMu.Unlock()
	slog.Info("face recognition ready",
		"min_face_size", fr.minFaceSize, "match_threshold", fr.matchThreshold)
}
