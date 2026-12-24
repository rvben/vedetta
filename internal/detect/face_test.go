package detect

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func TestL2Normalize(t *testing.T) {
	v := []float32{3, 4}
	l2Normalize(v)

	// Expected: [0.6, 0.8]
	if math.Abs(float64(v[0])-0.6) > 1e-5 || math.Abs(float64(v[1])-0.8) > 1e-5 {
		t.Errorf("l2Normalize([3,4]) = %v, want [0.6, 0.8]", v)
	}

	// Verify unit norm
	var norm float64
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	if math.Abs(norm-1.0) > 1e-5 {
		t.Errorf("normalized vector norm = %f, want 1.0", norm)
	}
}

// A vector without a direction cannot be compared with another one, so it must
// not pass as an embedding.
func TestL2Normalize_NoDirection(t *testing.T) {
	nan, inf := float32(math.NaN()), float32(math.Inf(1))
	for _, v := range [][]float32{{0, 0, 0}, {1, nan, 0}, {1, inf, 0}, {}} {
		if l2Normalize(v) {
			t.Errorf("l2Normalize accepted a vector without a direction, now %v", v)
		}
	}
	if !l2Normalize([]float32{0, -2}) {
		t.Error("l2Normalize rejected a usable vector")
	}
}

func TestL2Normalize_HighDim(t *testing.T) {
	// Simulate a 512-dim embedding
	v := make([]float32, 512)
	for i := range v {
		v[i] = float32(i) * 0.01
	}
	l2Normalize(v)

	var norm float64
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	if math.Abs(norm-1.0) > 1e-4 {
		t.Errorf("512-dim normalized vector norm = %f, want 1.0", norm)
	}
}

func TestCosineSimilarity(t *testing.T) {
	// Identical vectors should have similarity 1.0
	a := []float32{0.6, 0.8}
	sim := CosineSimilarity(a, a)
	if math.Abs(sim-1.0) > 1e-5 {
		t.Errorf("cosine(a, a) = %f, want 1.0", sim)
	}

	// Orthogonal vectors should have similarity 0.0
	b := []float32{-0.8, 0.6}
	sim = CosineSimilarity(a, b)
	if math.Abs(sim) > 1e-5 {
		t.Errorf("cosine(orthogonal) = %f, want 0.0", sim)
	}

	// Opposite vectors should have similarity -1.0
	c := []float32{-0.6, -0.8}
	sim = CosineSimilarity(a, c)
	if math.Abs(sim+1.0) > 1e-5 {
		t.Errorf("cosine(opposite) = %f, want -1.0", sim)
	}
}

func TestCosineSimilarity_DifferentLengths(t *testing.T) {
	a := []float32{1, 0}
	b := []float32{1, 0, 0}
	sim := CosineSimilarity(a, b)
	if sim != 0 {
		t.Errorf("cosine(different lengths) = %f, want 0", sim)
	}
}

func TestCropRegion(t *testing.T) {
	frame := image.NewRGBA(image.Rect(0, 0, 100, 100))
	for y := range 100 {
		for x := range 100 {
			frame.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 0, A: 255})
		}
	}

	// Normal crop within bounds
	crop := cropRegion(frame, [4]int{10, 20, 50, 60})
	bounds := crop.Bounds()
	if bounds.Dx() != 40 || bounds.Dy() != 40 {
		t.Errorf("crop size = %dx%d, want 40x40", bounds.Dx(), bounds.Dy())
	}

	// Verify pixel values are from the correct region
	r, g, _, _ := crop.At(10, 20).RGBA()
	if r>>8 != 10 || g>>8 != 20 {
		t.Errorf("crop pixel (10,20) = (%d, %d), want (10, 20)", r>>8, g>>8)
	}
}

func TestCropRegion_ClampedToBounds(t *testing.T) {
	frame := image.NewRGBA(image.Rect(0, 0, 100, 100))

	// Box extends beyond frame
	crop := cropRegion(frame, [4]int{-10, -10, 110, 110})
	bounds := crop.Bounds()
	if bounds.Dx() != 100 || bounds.Dy() != 100 {
		t.Errorf("clamped crop size = %dx%d, want 100x100", bounds.Dx(), bounds.Dy())
	}
}

func TestCropRegion_EmptyBox(t *testing.T) {
	frame := image.NewRGBA(image.Rect(0, 0, 100, 100))

	// Inverted box
	crop := cropRegion(frame, [4]int{50, 50, 10, 10})
	bounds := crop.Bounds()
	if bounds.Dx() != 0 || bounds.Dy() != 0 {
		t.Errorf("inverted box crop size = %dx%d, want 0x0", bounds.Dx(), bounds.Dy())
	}
}

func TestNmsFaces(t *testing.T) {
	faces := []faceDetection{
		{box: [4]int{0, 0, 100, 100}, score: 0.9},
		{box: [4]int{5, 5, 105, 105}, score: 0.8},     // high overlap with first
		{box: [4]int{200, 200, 300, 300}, score: 0.7}, // no overlap
	}

	result := nmsFaces(faces, 0.4)
	if len(result) != 2 {
		t.Fatalf("nmsFaces returned %d faces, want 2", len(result))
	}

	// Should keep highest score and non-overlapping
	if result[0].score != 0.9 {
		t.Errorf("first face score = %f, want 0.9", result[0].score)
	}
	if result[1].score != 0.7 {
		t.Errorf("second face score = %f, want 0.7", result[1].score)
	}
}

func TestNmsFaces_Empty(t *testing.T) {
	result := nmsFaces(nil, 0.4)
	if result != nil {
		t.Errorf("nmsFaces(nil) = %v, want nil", result)
	}
}

func TestNmsFaces_Single(t *testing.T) {
	faces := []faceDetection{
		{box: [4]int{0, 0, 100, 100}, score: 0.9},
	}
	result := nmsFaces(faces, 0.4)
	if len(result) != 1 {
		t.Fatalf("nmsFaces(single) returned %d, want 1", len(result))
	}
}
