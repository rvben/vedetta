//go:build !darwin

package onnxruntime

import "github.com/rvben/vedetta/internal/detect/onnxruntime/gemm"

// sgemm returns A × B, where A is (m×k), B is (k×n) and the result is (m×n).
func sgemm(a []float32, b []float32, m, n, k int) []float32 {
	c := getGemmBuffer(m * n)
	gemm.Mul(c, a, b, m, n, k)
	return c
}

// sgemmInto writes the result directly into the provided output buffer.
func sgemmInto(a []float32, b []float32, c []float32, m, n, k int) {
	gemm.Mul(c, a, b, m, n, k)
}
