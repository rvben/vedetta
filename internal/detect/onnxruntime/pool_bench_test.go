package onnxruntime

import "testing"

func BenchmarkMaxPool5x5Pad2_256ch_20x20(b *testing.B) {
	x := NewTensor([]int64{1, 256, 20, 20}, patternData(256*20*20, 6))
	attrs := NewAttributes()
	attrs.IntLists["kernel_shape"] = []int64{5, 5}
	attrs.IntLists["strides"] = []int64{1, 1}
	attrs.IntLists["pads"] = []int64{2, 2, 2, 2}
	inputs := []*Tensor{x}
	b.ReportAllocs()
	for b.Loop() {
		_, _ = Execute("MaxPool", inputs, attrs)
	}
}
