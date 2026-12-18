//go:build !darwin

package onnxruntime

// applySigmoid writes sigmoid(src[i]) into dst[i] using the scalar lookup-table
// implementation.
func applySigmoid(dst, src []float32) {
	for i, v := range src {
		dst[i] = fastSigmoid(v)
	}
}
