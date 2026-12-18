package onnxruntime

import "testing"

func BenchmarkIm2ColStride2_64ch64x64(b *testing.B) {
	const n, c, h, w = 1, 64, 64, 64
	input := make([]float32, n*c*h*w)
	for i := range input {
		input[i] = float32(i % 101)
	}
	col := make([]float32, c*3*3*32*32)
	b.ReportAllocs()
	for b.Loop() {
		im2col(input, col, 0, 0, c, h, w, 3, 3, 2, 2, 1, 1, 1, 1, 32, 32, c)
	}
}

func BenchmarkIm2ColStride1Pad1_64ch64x64(b *testing.B) {
	const n, c, h, w = 1, 64, 64, 64
	input := make([]float32, n*c*h*w)
	for i := range input {
		input[i] = float32(i % 101)
	}
	col := make([]float32, c*3*3*64*64)
	b.ReportAllocs()
	for b.Loop() {
		im2col(input, col, 0, 0, c, h, w, 3, 3, 1, 1, 1, 1, 1, 1, 64, 64, c)
	}
}
