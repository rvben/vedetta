package camera

import (
	"testing"
)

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

func TestRawToRGBAWordPath(t *testing.T) {
	for _, n := range []int{4, 5, 8, 9, 17} {
		src := make([]byte, n*3)
		for i := range src {
			src[i] = byte(i*31 + 5)
		}
		img := rawToRGBA(src, n, 1)
		for i := 0; i < n; i++ {
			o := i * 4
			if img.Pix[o] != src[i*3] || img.Pix[o+1] != src[i*3+1] || img.Pix[o+2] != src[i*3+2] || img.Pix[o+3] != 255 {
				t.Fatalf("n=%d pixel %d: got %v", n, i, img.Pix[o:o+4])
			}
		}
	}
}
