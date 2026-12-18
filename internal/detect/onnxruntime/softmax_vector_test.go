package onnxruntime

import (
	"math"
	"testing"
)

func TestSoftmaxVectorMatchesReference(t *testing.T) {
	for _, tc := range []struct {
		name       string
		shape      []int64
		axis       int
		rows, cols int
	}{
		{"block_boundary_1023", []int64{1, 16, 1, 1023}, 1, 16, 1023},
		{"block_boundary_1024", []int64{1, 16, 1, 1024}, 1, 16, 1024},
		{"block_boundary_1025", []int64{1, 16, 1, 1025}, 1, 16, 1025},
		{"model_inner_33600", []int64{1, 16, 4, 8400}, 1, 16, 33600},
		{"outer2", []int64{2, 8, 3, 500}, 1, 8, 1500},
		{"axis0", []int64{8, 2, 600}, 0, 8, 1200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var total int
			for _, d := range tc.shape {
				total *= int(d)
				if total == 0 {
					total = int(d)
				}
			}
			in := make([]float32, total)
			state := uint32(3)
			for i := range in {
				state = state*1664525 + 1013904223
				in[i] = float32(int(state>>24)-128) / 10
			}
			attrs := NewAttributes()
			attrs.Ints["axis"] = int64(tc.axis)
			out, err := Execute("Softmax", []*Tensor{NewTensor(tc.shape, in)}, attrs)
			if err != nil {
				t.Fatal(err)
			}
			got := out[0].Data
			inner := tc.cols
			outer := total / (tc.rows * inner)
			for o := 0; o < outer; o++ {
				base := o * tc.rows * inner
				for i := 0; i < inner; i++ {
					maxVal := -1e30
					for a := 0; a < tc.rows; a++ {
						if v := float64(in[base+a*inner+i]); v > maxVal {
							maxVal = v
						}
					}
					var sum float64
					for a := 0; a < tc.rows; a++ {
						sum += math.Exp(float64(in[base+a*inner+i]) - maxVal)
					}
					var rowSum float64
					for a := 0; a < tc.rows; a++ {
						want := math.Exp(float64(in[base+a*inner+i])-maxVal) / sum
						g := float64(got[base+a*inner+i])
						if math.Abs(g-want) > 2e-6 {
							t.Fatalf("element (%d,%d): got %g want %g", a, i, g, want)
						}
						rowSum += g
					}
					if math.Abs(rowSum-1) > 2e-6 {
						t.Fatalf("column %d sum = %g", i, rowSum)
					}
				}
			}
		})
	}
}
