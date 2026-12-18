package onnxruntime

import "testing"

func BenchmarkSoftmaxLarge(b *testing.B) {
	x := NewTensor([]int64{1, 84, 8400}, patternData(84*8400, 4))
	attrs := NewAttributes()
	attrs.Ints["axis"] = 1
	inputs := []*Tensor{x}
	b.ReportAllocs()
	for b.Loop() {
		_, _ = Execute("Softmax", inputs, attrs)
	}
}

func BenchmarkSoftmaxModelShape(b *testing.B) {
	x := NewTensor([]int64{1, 16, 4, 8400}, patternData(16*4*8400, 5))
	attrs := NewAttributes()
	attrs.Ints["axis"] = 1
	inputs := []*Tensor{x}
	b.ReportAllocs()
	for b.Loop() {
		_, _ = Execute("Softmax", inputs, attrs)
	}
}
