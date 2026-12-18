//go:build !darwin

package onnxruntime

// applySoftmaxVector is unavailable on non-Darwin platforms; opSoftmax uses
// the portable Go implementation.
func applySoftmaxVector(dst, src []float32, outer, axisSize, innerSize int) bool {
	return false
}
