package detect

import (
	"image"
	"testing"
)

func BenchmarkAlignFace(b *testing.B) {
	src := image.NewRGBA(image.Rect(0, 0, 640, 360))
	for i := range src.Pix {
		src.Pix[i] = byte(i * 13)
	}
	landmarks := [5][2]float32{
		{200, 120}, {260, 122}, {230, 160}, {205, 200}, {255, 202},
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = alignFace(src, landmarks)
	}
}
