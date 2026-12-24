//go:build cgo_onnxruntime

package detect

import "testing"

func TestNewCAPIBackend_ChecksOutputLayout(t *testing.T) {
	checkOutputLayouts(t, func(data []byte) (Backend, error) { return NewCAPIBackend(data) })
}

func BenchmarkCAPIBackend_Run(b *testing.B) {
	benchmarkBackends(b, func(modelData []byte) (Backend, error) { return NewCAPIBackend(modelData) })
}
