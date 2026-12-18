package media

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
)

// scaleYCbCr must keep picking exactly the nearest source sample for every
// output pixel, including wider source strides and non-integer ratios.
func TestScaleYCbCrMatchesNearestReference(t *testing.T) {
	for i, c := range []struct {
		srcW, srcH, outW, outH int
	}{
		{2688, 1520, 1272, 720},
		{3840, 2160, 1920, 1080},
		{64, 48, 20, 14},
		{20, 14, 64, 48},
		{33, 17, 9, 7},
		{1280, 720, 1280, 720},
	} {
		src := noiseYCbCr(c.srcW, c.srcH, uint64(200+i))
		got := scaleYCbCr(src, c.outW, c.outH)
		wantW, wantH := c.outW&^1, c.outH&^1
		if wantW <= 0 {
			wantW = 2
		}
		if wantH <= 0 {
			wantH = 2
		}
		if got.Rect.Dx() != wantW || got.Rect.Dy() != wantH {
			t.Fatalf("case %d: got %dx%d, want %dx%d", i, got.Rect.Dx(), got.Rect.Dy(), wantW, wantH)
		}
		for dy := range wantH {
			sy := dy * c.srcH / wantH
			for dx := range wantW {
				sx := dx * c.srcW / wantW
				if g, w := got.Y[dy*got.YStride+dx], src.Y[sy*src.YStride+sx]; g != w {
					t.Fatalf("case %d: Y(%d,%d) = %d, want %d", i, dx, dy, g, w)
				}
			}
		}
		for dy := range wantH / 2 {
			sy := dy * (c.srcH / 2) / (wantH / 2)
			for dx := range wantW / 2 {
				sx := dx * (c.srcW / 2) / (wantW / 2)
				if g, w := got.Cb[dy*got.CStride+dx], src.Cb[sy*src.CStride+sx]; g != w {
					t.Fatalf("case %d: Cb(%d,%d) = %d, want %d", i, dx, dy, g, w)
				}
				if g, w := got.Cr[dy*got.CStride+dx], src.Cr[sy*src.CStride+sx]; g != w {
					t.Fatalf("case %d: Cr(%d,%d) = %d, want %d", i, dx, dy, g, w)
				}
			}
		}
	}
}

// Reusing a destination must overwrite every sample and match a fresh scale.
func TestScaleYCbCrIntoOverwritesReusedDestination(t *testing.T) {
	src := noiseYCbCr(1920, 1080, 1)
	fresh := scaleYCbCr(src, 640, 360)
	dst := image.NewYCbCr(image.Rect(0, 0, 640, 360), image.YCbCrSubsampleRatio420)
	for i := range dst.Y {
		dst.Y[i] = 0xAA
	}
	for i := range dst.Cb {
		dst.Cb[i] = 0xAA
		dst.Cr[i] = 0xAA
	}
	got := scaleYCbCrInto(src, 640, 360, dst)
	if !bytes.Equal(got.Y, fresh.Y) || !bytes.Equal(got.Cb, fresh.Cb) || !bytes.Equal(got.Cr, fresh.Cr) {
		t.Fatal("reused destination differs from a fresh scale")
	}
}

func TestEncodeJPEGThumbnailProducesValidJPEG(t *testing.T) {
	img := noiseYCbCr(1920, 1080, 3)
	data, err := encodeJPEGThumbnail(img, 320, 60)
	if err != nil {
		t.Fatalf("encodeJPEGThumbnail: %v", err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if cfg.Width != 320 || cfg.Height != 180 {
		t.Fatalf("thumbnail is %dx%d, want 320x180", cfg.Width, cfg.Height)
	}
}
