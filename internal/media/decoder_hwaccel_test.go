//go:build linux && cgo && hwaccel

package media

import (
	"image"
	"testing"
)

// Runs on a host with a GPU and skips elsewhere. It decodes a whole stream,
// so the pictures between the keyframes count too.
func TestHardwareDecodersDecodeH264(t *testing.T) {
	type decoder interface {
		Decode([]byte) *image.YCbCr
		Flush() *image.YCbCr
		Close()
	}
	for _, tc := range []struct {
		name  string
		probe func() bool
		open  func() (decoder, error)
	}{
		{"vaapi", probeVAAPI, func() (decoder, error) { return newVAAPIDecoder() }},
		{"nvdec", probeNVDEC, func() (decoder, error) { return newNVDECDecoder() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.probe() {
				t.Skip("no usable device")
			}
			dec, err := tc.open()
			if err != nil {
				t.Fatal(err)
			}
			defer dec.Close()

			units := openGOPAccessUnits(t, "open_gop.h264")
			frames := 0
			for _, unit := range units {
				var annexB []byte
				for _, nalu := range unit {
					annexB = append(append(annexB, 0, 0, 0, 1), nalu...)
				}
				if img := dec.Decode(annexB); img != nil {
					frames++
					checkPicture(t, img)
				}
			}
			for img := dec.Flush(); img != nil; img = dec.Flush() {
				frames++
				checkPicture(t, img)
			}
			if frames < len(units)/2 {
				t.Fatalf("decoded %d pictures from %d access units", frames, len(units))
			}
			t.Logf("decoded %d pictures from %d access units", frames, len(units))
		})
	}
}

func checkPicture(t *testing.T, img *image.YCbCr) {
	t.Helper()
	if img.Rect.Empty() {
		t.Fatal("empty picture")
	}
	low, high := uint8(255), uint8(0)
	for y := range img.Rect.Dy() {
		for _, v := range img.Y[y*img.YStride:][:img.Rect.Dx()] {
			low, high = min(low, v), max(high, v)
		}
	}
	if low == high {
		t.Fatalf("picture of one brightness, %d", low)
	}
}
