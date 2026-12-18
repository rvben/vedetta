package onnxruntime

import "testing"

func BenchmarkSigmoidLargeTails(b *testing.B) {
	const n = 84 * 8400
	x := NewTensor([]int64{1, 84, 8400}, make([]float32, n))
	for i := range x.Data {
		x.Data[i] = -8 - float32(i%901)/100
	}
	inputs := []*Tensor{x}
	b.ReportAllocs()
	for b.Loop() {
		_, _ = Execute("Sigmoid", inputs, NewAttributes())
	}
}
