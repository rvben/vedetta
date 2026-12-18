package camera

import "testing"

func BenchmarkRawToRGBA(b *testing.B) {
	const w, h = 640, 360
	src := make([]byte, w*h*3)
	state := uint32(1)
	for i := range src {
		state = state*1664525 + 1013904223
		src[i] = uint8(state >> 24)
	}
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		_ = rawToRGBA(src, w, h)
	}
}
