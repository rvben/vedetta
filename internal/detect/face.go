package detect

import (
	"image"
	"log/slog"
	"sync"
	"time"
)

const (
	defaultMinFaceSize = 60
	// defaultMatchThresh is set so that strangers do not match. Between
	// pictures of different people in Labeled Faces in the Wild the highest
	// similarity is 0.59 in 1.25 million pairs.
	defaultMatchThresh = 0.62
)

// FaceResult holds a single detected and embedded face.
type FaceResult struct {
	Box        [4]int        // face bounding box in original frame coords [x1,y1,x2,y2]
	Landmarks  [5][2]float32 // 5 facial keypoints in original frame coords
	Confidence float32       // face detection confidence
	Embedding  []float32     // L2-normalized embedding of FaceEmbeddingDim values
	CropPath   string        // path to saved 112x112 aligned JPEG
}

// FaceRecognizer detects faces and computes embeddings. Safe for concurrent
// use: it serializes access via mutex.
type FaceRecognizer struct {
	mu             sync.Mutex
	saveCrop       func(*image.RGBA) string
	models         faceModels
	minFaceSize    int
	matchThreshold float64

	load     func() (faceModels, error)
	retryMin time.Duration
	wake     chan struct{} // makes a waiting loader try again now
	done     chan struct{} // closed by Close

	// stateMu guards the fields below. It is separate from mu, which is held
	// for the length of an inference.
	stateMu    sync.Mutex
	enabled    bool
	loading    bool
	loaded     bool
	loadFailed bool
	closed     bool
}

// FaceRecognizerConfig holds configuration for the face recognition pipeline.
type FaceRecognizerConfig struct {
	DetectorModelPath string                   // path to the YuNet ONNX model (optional, downloaded when enabled)
	EmbedderModelPath string                   // path to the face-reidentification-retail-0095 ONNX model (optional, downloaded when enabled)
	MinFaceSize       int                      // minimum face height in pixels (default 60)
	MatchThreshold    float64                  // cosine similarity threshold (default 0.62)
	SaveCrop          func(*image.RGBA) string // Optional writer for aligned face images.

	// Prepare runs when the models are loaded, before the first face is
	// recognized. It gets the function that embeds the saved image of a face,
	// so that stored embeddings can be brought in line with the models. An
	// error counts as a failure to load, which is tried again later.
	Prepare func(embed func(saved *image.RGBA) ([]float32, error)) error
}

// NewFaceRecognizer creates a face recognition pipeline. It starts switched off
// and loads nothing until SetEnabled(true).
func NewFaceRecognizer(cfg FaceRecognizerConfig) *FaceRecognizer {
	minFace := cfg.MinFaceSize
	if minFace <= 0 {
		minFace = defaultMinFaceSize
	}

	matchThresh := cfg.MatchThreshold
	if matchThresh <= 0 {
		matchThresh = defaultMatchThresh
	}

	return &FaceRecognizer{
		load:           func() (faceModels, error) { return loadFaceModels(cfg) },
		retryMin:       faceLoadRetryMin,
		wake:           make(chan struct{}, 1),
		done:           make(chan struct{}),
		minFaceSize:    minFace,
		matchThreshold: matchThresh,
		saveCrop:       cfg.SaveCrop,
	}
}

// Close switches face recognition off for good and ends a waiting loader.
func (fr *FaceRecognizer) Close() {
	fr.stateMu.Lock()
	defer fr.stateMu.Unlock()
	if fr.closed {
		return
	}
	fr.enabled, fr.closed = false, true
	if fr.done != nil {
		close(fr.done)
	}
}

// MatchThreshold returns the cosine similarity threshold for face matching.
func (fr *FaceRecognizer) MatchThreshold() float64 {
	return fr.matchThreshold
}

// DetectAndEmbed detects faces within a person bounding box and computes embeddings.
// frame is the full-resolution RGBA frame, personBox is [x1,y1,x2,y2] of the person.
// It finds nothing while face recognition is off or its models are not loaded;
// Availability tells that apart from a frame without faces.
func (fr *FaceRecognizer) DetectAndEmbed(frame *image.RGBA, personBox [4]int) (results []FaceResult) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("face recognition panic recovered", "error", r)
			results = nil
		}
	}()

	if fr.Availability() != nil {
		return nil
	}
	fr.mu.Lock()
	defer fr.mu.Unlock()

	for _, face := range fr.findFaces(frame, personBox) {
		aligned := alignFace(frame, face.Landmarks)
		embedding, err := fr.models.embedder.embed(aligned)
		if err != nil {
			slog.Error("face embedding failed", "error", err)
			continue
		}
		face.Embedding = embedding
		if fr.saveCrop != nil {
			face.CropPath = fr.saveCrop(aligned)
		}
		results = append(results, face)
	}
	return results
}

// TryDetectFaces finds visible faces for background snapshot selection without
// computing identity embeddings or writing crops. Busy recognition takes
// precedence: this optional quality signal is skipped instead of queued.
func (fr *FaceRecognizer) TryDetectFaces(frame *image.RGBA, personBox [4]int) (results []FaceResult) {
	if frame == nil || fr.Availability() != nil || !fr.mu.TryLock() {
		return nil
	}
	defer fr.mu.Unlock()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("snapshot face detection panic recovered", "error", r)
			results = nil
		}
	}()
	return fr.findFaces(frame, personBox)
}

// findFaces returns the faces of at least the minimum size inside personBox, in
// frame coordinates and without embeddings. The caller holds mu.
func (fr *FaceRecognizer) findFaces(frame *image.RGBA, personBox [4]int) []FaceResult {
	crop := cropRegion(frame, personBox)
	if crop.Bounds().Dx() < fr.minFaceSize || crop.Bounds().Dy() < fr.minFaceSize {
		return nil
	}
	faces, err := fr.models.detector.detect(crop)
	if err != nil {
		slog.Error("face detection failed", "error", err)
		return nil
	}
	var results []FaceResult
	for _, face := range faces {
		if face.box[3]-face.box[1] < fr.minFaceSize {
			continue
		}
		box, landmarks, ok := faceInFrame(face, crop, frame.Bounds())
		if ok {
			results = append(results, FaceResult{Box: box, Landmarks: landmarks, Confidence: face.score})
		}
	}
	return results
}

// faceInFrame maps a face detected inside a person crop back to frame
// coordinates and clamps the box to the frame. It reports false when the box
// covers no pixel of the frame, which leaves nothing to align, embed or draw.
//
// The offset is the crop's own origin. The detector reads the crop as an image
// starting at (0,0), and cropRegion clamps the requested person box to the
// frame, so a person box reaching outside the frame yields a crop that starts
// somewhere other than where the box asked.
func faceInFrame(face faceDetection, crop *image.RGBA, frame image.Rectangle) ([4]int, [5][2]float32, bool) {
	origin := crop.Bounds().Min

	var landmarks [5][2]float32
	for i := range face.landmarks {
		landmarks[i][0] = face.landmarks[i][0] + float32(origin.X)
		landmarks[i][1] = face.landmarks[i][1] + float32(origin.Y)
	}

	box, ok := clampBoxToRect([4]int{
		face.box[0] + origin.X,
		face.box[1] + origin.Y,
		face.box[2] + origin.X,
		face.box[3] + origin.Y,
	}, frame)

	return box, landmarks, ok
}

// CosineSimilarity computes the cosine similarity between two L2-normalized vectors.
func CosineSimilarity(a, b []float32) float64 {
	if len(a) != len(b) {
		return 0
	}
	var dot float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
	}
	return dot
}

// cropRegion extracts a sub-image from frame defined by box [x1,y1,x2,y2].
// The result shares pixels with the original where possible.
func cropRegion(frame *image.RGBA, box [4]int) *image.RGBA {
	bounds := frame.Bounds()

	// Clamp box to frame bounds
	x1 := max(box[0], bounds.Min.X)
	y1 := max(box[1], bounds.Min.Y)
	x2 := min(box[2], bounds.Max.X)
	y2 := min(box[3], bounds.Max.Y)

	if x2 <= x1 || y2 <= y1 {
		return image.NewRGBA(image.Rect(0, 0, 0, 0))
	}

	return frame.SubImage(image.Rect(x1, y1, x2, y2)).(*image.RGBA)
}
