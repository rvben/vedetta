package onnxruntime

import "testing"

func BenchmarkTranspose4D_NCHWtoNHWC(b *testing.B) {
	x := NewTensor([]int64{1, 256, 40, 40}, patternData(256*40*40, 7))
	attrs := NewAttributes()
	attrs.IntLists["perm"] = []int64{0, 2, 3, 1}
	inputs := []*Tensor{x}
	b.ReportAllocs()
	for b.Loop() {
		_, _ = Execute("Transpose", inputs, attrs)
	}
}

func BenchmarkTranspose3D(b *testing.B) {
	x := NewTensor([]int64{1, 8400, 84}, patternData(8400*84, 8))
	attrs := NewAttributes()
	attrs.IntLists["perm"] = []int64{0, 2, 1}
	inputs := []*Tensor{x}
	b.ReportAllocs()
	for b.Loop() {
		_, _ = Execute("Transpose", inputs, attrs)
	}
}

func BenchmarkResizeNearest_64ch_20to40(b *testing.B) {
	x := NewTensor([]int64{1, 64, 20, 20}, patternData(64*20*20, 9))
	out := newTensorUninit([]int64{1, 64, 40, 40})
	srcY := make([]int64, 40)
	srcX := make([]int64, 40)
	for i := range 40 {
		srcY[i] = int64(i * 20 / 40)
		srcX[i] = int64(i * 20 / 40)
	}
	b.ReportAllocs()
	for b.Loop() {
		resizeNearest(x, out, 1, 64, 20, 20, 40, 40, srcY, srcX)
	}
}
