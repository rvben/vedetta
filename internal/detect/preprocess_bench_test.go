package detect

import (
	"image"
	"testing"
)

func benchRGB24(w, h int) []byte {
	data := make([]byte, w*h*3)
	state := uint32(1)
	for i := range data {
		state = state*1664525 + 1013904223
		data[i] = uint8(state >> 24)
	}
	return data
}

func benchRGBA(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	data := benchRGB24(w, h)
	for i := range w * h {
		img.Pix[i*4+0] = data[i*3+0]
		img.Pix[i*4+1] = data[i*3+1]
		img.Pix[i*4+2] = data[i*3+2]
		img.Pix[i*4+3] = 255
	}
	return img
}

func BenchmarkPrepareInputFromRGB24Into(b *testing.B) {
	for _, tc := range []struct {
		name string
		w, h int
	}{
		{"640x360", 640, 360},
		{"1920x1080", 1920, 1080},
	} {
		b.Run(tc.name, func(b *testing.B) {
			data := benchRGB24(tc.w, tc.h)
			buf := make([]float32, 3*modelInputSize*modelInputSize)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				prepareInputFromRGB24Into(buf, data, tc.w, tc.h)
			}
		})
	}
}

func BenchmarkPrepareInputIntoRGBA(b *testing.B) {
	img := benchRGBA(640, 360)
	buf := make([]float32, 3*modelInputSize*modelInputSize)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		prepareInputInto(buf, img)
	}
}

func BenchmarkPrepareSCRFDInput(b *testing.B) {
	fr := &FaceRecognizer{}
	img := benchRGBA(640, 360)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		fr.prepareSCRFDInput(img)
	}
}

func BenchmarkObjectEmbedderPrepareInput(b *testing.B) {
	oe := &ObjectEmbedder{}
	img := benchRGBA(320, 160)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		oe.prepareInput(img)
	}
}

func benchYOLOOutput() []float32 {
	out := make([]float32, yoloOutputSize)
	state := uint32(7)
	for i := range out {
		state = state*1664525 + 1013904223
		out[i] = float32(state>>24) / 255.0 * 0.1
	}
	for _, idx := range []int{120, 2400, 6100} {
		out[idx] = 320
		out[1*numDetections+idx] = 180
		out[2*numDetections+idx] = 80
		out[3*numDetections+idx] = 60
		out[(4+2)*numDetections+idx] = 0.85
	}
	return out
}

func BenchmarkProcessOutput(b *testing.B) {
	out := benchYOLOOutput()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = processOutput(out, 0.25, 1, 0, 0, 640, 360)
	}
}
