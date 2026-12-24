package detect

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/rvben/vedetta/internal/detect/onnxruntime"
)

// FaceModelTermsURL is where InsightFace states the terms of the face models.
const FaceModelTermsURL = "https://github.com/deepinsight/insightface#license"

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

// faceModels are the two sessions the pipeline runs.
type faceModels struct {
	detector *onnxruntime.Session
	embedder *onnxruntime.Session
}

func loadFaceModels(cfg FaceRecognizerConfig) (faceModels, error) {
	detData, err := loadFaceModel(cfg.SCRFDModelPath, scrfdFileName, downloadSCRFD)
	if err != nil {
		return faceModels{}, fmt.Errorf("load SCRFD model: %w", err)
	}
	embData, err := loadFaceModel(cfg.MobileFaceNetPath, mobileFaceNetFileName, downloadMobileFaceNet)
	if err != nil {
		return faceModels{}, fmt.Errorf("load MobileFaceNet model: %w", err)
	}
	detector, err := onnxruntime.NewSession(detData)
	if err != nil {
		return faceModels{}, fmt.Errorf("create SCRFD session: %w", err)
	}
	embedder, err := onnxruntime.NewSession(embData)
	if err != nil {
		return faceModels{}, fmt.Errorf("create MobileFaceNet session: %w", err)
	}
	return faceModels{detector: detector, embedder: embedder}, nil
}

// SetEnabled turns face recognition on or off. The models are licensed for
// non-commercial research only, so they are fetched only once someone asks for
// the feature. Turning it on loads them in the background and retries with
// growing pauses while that fails. Turning it off stops inference and keeps
// loaded models in memory.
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
	slog.Info("face recognition is on; its InsightFace models are for non-commercial research use only",
		"terms", FaceModelTermsURL)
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
	fr.detector, fr.embedder = models.detector, models.embedder
	if models.detector != nil {
		fr.detInputNames, fr.detOutputNames = models.detector.InputNames(), models.detector.OutputNames()
	}
	if models.embedder != nil {
		fr.embInputNames, fr.embOutputNames = models.embedder.InputNames(), models.embedder.OutputNames()
	}
	fr.mu.Unlock()

	fr.stateMu.Lock()
	fr.loaded, fr.loading, fr.loadFailed = true, false, false
	fr.stateMu.Unlock()
	slog.Info("face recognition ready",
		"min_face_size", fr.minFaceSize, "match_threshold", fr.matchThreshold)
}
