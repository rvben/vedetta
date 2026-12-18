package onnxruntime

import (
	"math"
	"testing"
)

func TestSigmoidVectorMatchesReference(t *testing.T) {
	for _, n := range []int{255, 256, 257, 1023, 1024, 1025, 5000} {
		in := make([]float32, n)
		for i := range in {
			in[i] = float32(i%2201)/10 - 110
		}
		out, err := Execute("Sigmoid", []*Tensor{NewTensor([]int64{int64(n)}, in)}, NewAttributes())
		if err != nil {
			t.Fatal(err)
		}
		for i, x := range in {
			want := float32(1 / (1 + math.Exp(-float64(x))))
			if got := out[0].Data[i]; math.Abs(float64(got-want)) > 1e-5*math.Max(1, math.Abs(float64(want))) {
				t.Fatalf("n=%d sigmoid(%g)=%g want %g", n, x, got, want)
			}
		}
	}
}

func TestSigmoidVectorPropagatesNaN(t *testing.T) {
	const n = 1000
	in := make([]float32, n)
	for i := range in {
		in[i] = -12
	}
	in[500] = float32(math.NaN())
	out, err := Execute("Sigmoid", []*Tensor{NewTensor([]int64{n}, in)}, NewAttributes())
	if err != nil {
		t.Fatal(err)
	}
	if !math.IsNaN(float64(out[0].Data[500])) {
		t.Fatalf("NaN input gave %g", out[0].Data[500])
	}
	if math.IsNaN(float64(out[0].Data[499])) || math.IsNaN(float64(out[0].Data[501])) {
		t.Fatal("NaN leaked into neighbours")
	}
}
