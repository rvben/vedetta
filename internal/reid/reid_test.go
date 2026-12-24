package reid

import (
	"math"
	"testing"
)

func l2Norm(v []float32) float64 {
	var s float64
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	return math.Sqrt(s)
}

func TestBestMatch_ReturnsMostSimilarAboveThreshold(t *testing.T) {
	embedding := []float32{1, 0, 0}
	candidates := []Candidate{
		{ID: 10, Centroid: []float32{0, 1, 0}}, // orthogonal, sim 0
		{ID: 20, Centroid: []float32{1, 0, 0}}, // identical, sim 1
	}
	id, sim := BestMatch(embedding, candidates, 0.5)
	if id != 20 {
		t.Errorf("id = %d, want 20", id)
	}
	if sim < 0.99 {
		t.Errorf("sim = %v, want ~1.0", sim)
	}
}

func TestBestMatch_BelowThresholdReturnsZero(t *testing.T) {
	embedding := []float32{1, 0, 0}
	candidates := []Candidate{
		{ID: 10, Centroid: []float32{0, 1, 0}}, // sim 0
	}
	id, sim := BestMatch(embedding, candidates, 0.5)
	if id != 0 || sim != 0 {
		t.Errorf("got (%d, %v), want (0, 0) when best is below threshold", id, sim)
	}
}

func TestBestMatch_SkipsIgnoredCandidate(t *testing.T) {
	embedding := []float32{1, 0, 0}
	candidates := []Candidate{
		{ID: 10, Centroid: []float32{1, 0, 0}, Ignore: true}, // perfect but ignored
		{ID: 20, Centroid: []float32{0, 1, 0}},               // sim 0
	}
	id, sim := BestMatch(embedding, candidates, 0.5)
	if id != 0 || sim != 0 {
		t.Errorf("got (%d, %v), want (0, 0): ignored candidate must not match", id, sim)
	}
}

func TestBestMatch_SkipsEmptyCentroid(t *testing.T) {
	embedding := []float32{1, 0, 0}
	candidates := []Candidate{
		{ID: 10, Centroid: nil},
		{ID: 20, Centroid: []float32{1, 0, 0}},
	}
	id, _ := BestMatch(embedding, candidates, 0.5)
	if id != 20 {
		t.Errorf("id = %d, want 20 (empty-centroid candidate skipped)", id)
	}
}

func TestBestMatch_NoCandidates(t *testing.T) {
	id, sim := BestMatch([]float32{1, 0}, nil, 0.5)
	if id != 0 || sim != 0 {
		t.Errorf("got (%d, %v), want (0, 0) for no candidates", id, sim)
	}
}

func TestBestMatch_PerCandidateThresholdPicksBestThatClearsOwnThreshold(t *testing.T) {
	embedding := []float32{1, 0, 0}
	candidates := []Candidate{
		// Higher similarity (0.8) but its own stricter threshold rejects it.
		{ID: 10, Centroid: []float32{0.8, 0.6, 0}, Threshold: 0.95},
		// Lower similarity (0.6) but clears its own lenient threshold.
		{ID: 20, Centroid: []float32{0.6, 0.8, 0}, Threshold: 0.5},
	}
	id, sim := BestMatch(embedding, candidates, 0.99)
	if id != 20 {
		t.Errorf("id = %d, want 20 (best among candidates clearing their own threshold)", id)
	}
	if sim < 0.59 || sim > 0.61 {
		t.Errorf("sim = %v, want ~0.6", sim)
	}
}

func TestBestMatch_ZeroCandidateThresholdUsesDefault(t *testing.T) {
	embedding := []float32{1, 0, 0}
	candidates := []Candidate{
		{ID: 10, Centroid: []float32{0.8, 0.6, 0}}, // Threshold 0 -> use default; sim 0.8
	}
	if id, _ := BestMatch(embedding, candidates, 0.9); id != 0 {
		t.Errorf("id = %d, want 0 (sim 0.8 below default 0.9)", id)
	}
	if id, _ := BestMatch(embedding, candidates, 0.7); id != 10 {
		t.Errorf("id = %d, want 10 (sim 0.8 clears default 0.7)", id)
	}
}

func TestBlendCentroid_EmptyOldReturnsNewUnchanged(t *testing.T) {
	newEmb := []float32{0.5, 0.5}
	got := BlendCentroid(nil, newEmb, 0.3)
	if len(got) != 2 || got[0] != 0.5 || got[1] != 0.5 {
		t.Errorf("got %v, want the new embedding unchanged", got)
	}
}

func TestBlendCentroid_LengthMismatchReturnsNew(t *testing.T) {
	old := []float32{1, 0, 0}
	newEmb := []float32{0, 1}
	got := BlendCentroid(old, newEmb, 0.3)
	if len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Errorf("got %v, want new embedding on length mismatch", got)
	}
}

func TestBlendCentroid_WeightsAndNormalizes(t *testing.T) {
	old := []float32{1, 0, 0, 0}
	newEmb := []float32{0, 1, 0, 0}
	got := BlendCentroid(old, newEmb, 0.3)
	// merged = [0.7, 0.3, 0, 0]; old component must dominate after weighting.
	if got[0] <= got[1] {
		t.Errorf("got %v, want first component (alpha=0.3 favors old) larger", got)
	}
	if n := l2Norm(got); math.Abs(n-1.0) > 1e-4 {
		t.Errorf("result L2 norm = %v, want 1.0", n)
	}
}

func TestAverageNormalized_MidpointIsUnitLength(t *testing.T) {
	got := AverageNormalized([]float32{1, 0}, []float32{0, 1})
	if math.Abs(float64(got[0])-float64(got[1])) > 1e-5 {
		t.Errorf("got %v, want symmetric components", got)
	}
	if n := l2Norm(got); math.Abs(n-1.0) > 1e-4 {
		t.Errorf("result L2 norm = %v, want 1.0", n)
	}
}

func TestAverageNormalized_LengthMismatchReturnsA(t *testing.T) {
	a := []float32{1, 2, 3}
	got := AverageNormalized(a, []float32{1, 2})
	if len(got) != 3 || got[0] != 1 {
		t.Errorf("got %v, want a unchanged on length mismatch", got)
	}
}

func TestMeanNormalized(t *testing.T) {
	got := MeanNormalized([][]float32{{1, 2, 3}, {3, 0}, {0, 0.3}, nil, {0, 0.1}}, 2)
	want := []float32{0.991227, 0.132164}
	if len(got) != 2 || math.Abs(float64(got[0]-want[0])) > 1e-5 || math.Abs(float64(got[1]-want[1])) > 1e-5 {
		t.Errorf("mean = %v, want %v", got, want)
	}
	if got := MeanNormalized([][]float32{{1, 2, 3}, nil}, 2); got != nil {
		t.Errorf("mean without a vector of the right length = %v, want nil", got)
	}
}
