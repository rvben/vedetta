package onnxruntime

import (
	"math"
	"testing"
)

func TestFastExpNegAccuracy(t *testing.T) {
	var maxAbs, maxRel float64
	for i := 0; i <= 160000; i++ {
		z := -float32(i) * 16 / 160000
		got := fastExpNeg(z)
		want := float32(math.Exp(float64(z)))
		if abs := math.Abs(float64(got - want)); abs > maxAbs {
			maxAbs = abs
		}
		if want > 1e-5 {
			if rel := math.Abs(float64(got-want) / float64(want)); rel > maxRel {
				maxRel = rel
			}
		}
	}
	t.Logf("max absolute error = %.3g, max relative error (values > 1e-5) = %.3g", maxAbs, maxRel)
	if maxAbs > 1e-6 || maxRel > 1e-6 {
		t.Fatalf("fastExpNeg error too large: abs=%g rel=%g", maxAbs, maxRel)
	}
}

func TestSoftmaxApproximationAccuracy(t *testing.T) {
	x := NewTensor([]int64{1, 16, 4, 50}, patternData(16*4*50, 9))
	for i := range x.Data {
		x.Data[i] = float32(i%37-18) + float32(i%13)/10
	}
	attrs := NewAttributes()
	attrs.Ints["axis"] = 1
	out, err := Execute("Softmax", []*Tensor{x}, attrs)
	if err != nil {
		t.Fatal(err)
	}
	got := out[0].Data
	const inner = 4 * 50
	var maxAbs float64
	for col := 0; col < inner; col++ {
		maxVal := -1e30
		for a := 0; a < 16; a++ {
			if v := float64(x.Data[a*inner+col]); v > maxVal {
				maxVal = v
			}
		}
		var sum float64
		for a := 0; a < 16; a++ {
			sum += math.Exp(float64(x.Data[a*inner+col]) - maxVal)
		}
		for a := 0; a < 16; a++ {
			want := math.Exp(float64(x.Data[a*inner+col])-maxVal) / sum
			if d := math.Abs(float64(got[a*inner+col]) - want); d > maxAbs {
				maxAbs = d
			}
		}
	}
	t.Logf("max absolute softmax error = %.3g", maxAbs)
	if maxAbs > 2e-6 {
		t.Fatalf("softmax error %g > 2e-6", maxAbs)
	}
}
