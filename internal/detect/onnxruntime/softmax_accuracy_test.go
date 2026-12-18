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
