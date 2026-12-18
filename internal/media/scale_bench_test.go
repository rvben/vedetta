package media

import "testing"

func BenchmarkScaleYCbCrInto(b *testing.B) {
	for _, tc := range []struct {
		name                   string
		srcW, srcH, dstW, dstH int
	}{
		{"2688x1520_to_1272x720", 2688, 1520, 1272, 720},
		{"3840x2160_to_1920x1080", 3840, 2160, 1920, 1080},
	} {
		b.Run(tc.name, func(b *testing.B) {
			src := noiseYCbCr(tc.srcW, tc.srcH, 1)
			dst := scaleYCbCr(src, tc.dstW, tc.dstH)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				dst = scaleYCbCrInto(src, tc.dstW, tc.dstH, dst)
			}
			_ = dst
		})
	}
}

func BenchmarkScaleToRawFrameDownscale(b *testing.B) {
	for _, tc := range []struct {
		name             string
		srcW, srcH, w, h int
	}{
		{"2688x1520_to_640x360", 2688, 1520, 640, 360},
		{"3840x2160_to_640x360", 3840, 2160, 640, 360},
	} {
		b.Run(tc.name, func(b *testing.B) {
			img := noiseYCbCr(tc.srcW, tc.srcH, 1)
			buf := make([]byte, rawFrameSize(tc.w, tc.h))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				scaleToRawFrame(buf, img, tc.w, tc.h)
			}
		})
	}
}

func BenchmarkEncodeJPEGThumbnail(b *testing.B) {
	for _, tc := range []struct {
		name       string
		srcW, srcH int
	}{
		{"2688x1520", 2688, 1520},
		{"3840x2160", 3840, 2160},
	} {
		b.Run(tc.name, func(b *testing.B) {
			img := noiseYCbCr(tc.srcW, tc.srcH, 1)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if _, err := encodeJPEGThumbnail(img, 320, 60); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkYCBCRToRGBA(b *testing.B) {
	for _, tc := range []struct {
		name       string
		srcW, srcH int
	}{
		{"2688x1520", 2688, 1520},
		{"3840x2160", 3840, 2160},
	} {
		b.Run(tc.name, func(b *testing.B) {
			img := noiseYCbCr(tc.srcW, tc.srcH, 1)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				_ = ycbcrToRGBA(img)
			}
		})
	}
}
