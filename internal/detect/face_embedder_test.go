package detect

import (
	"image"
	"image/color"
	"math"
	"testing"
)

// The embedder was trained on faces whose landmarks sit at these fractions of
// its input, as its documentation lists them. A face aligned to
// canonicalLandmarks must end up there after the crop to faceEmbedderRegion.
func TestFaceEmbedderRegionMatchesTheTrainingLayout(t *testing.T) {
	want := [5][2]float64{
		{0.31556875000000000, 0.4615741071428571},
		{0.68262291666666670, 0.4615741071428571},
		{0.50026249999999990, 0.6405053571428571},
		{0.34947187500000004, 0.8246919642857142},
		{0.65343645833333330, 0.8246919642857142},
	}
	for i, p := range canonicalLandmarks {
		x := (float64(p[0]) - float64(faceEmbedderRegion.Min.X)) / float64(faceEmbedderRegion.Dx())
		y := (float64(p[1]) - float64(faceEmbedderRegion.Min.Y)) / float64(faceEmbedderRegion.Dy())
		if math.Abs(x-want[i][0]) > 0.002 || math.Abs(y-want[i][1]) > 0.002 {
			t.Errorf("landmark %d lands on (%.4f, %.4f), want (%.4f, %.4f)", i, x, y, want[i][0], want[i][1])
		}
	}
}

func TestFaceEmbedderInput(t *testing.T) {
	aligned := image.NewRGBA(image.Rect(0, 0, 112, 112))
	fillRect(aligned, aligned.Rect, color.RGBA{R: 9, G: 9, B: 9, A: 255})
	fillRect(aligned, image.Rect(8, 0, 56, 112), color.RGBA{R: 200, G: 100, B: 50, A: 255})
	fillRect(aligned, image.Rect(56, 0, 104, 112), color.RGBA{R: 20, G: 40, B: 60, A: 255})

	e := &faceEmbedder{}
	buf := e.prepareInput(aligned)
	const size, plane = 128, 128 * 128
	if len(buf) != 3*plane {
		t.Fatalf("input has %d values, want %d", len(buf), 3*plane)
	}
	for y := range size {
		for x := range size {
			if x >= 62 && x <= 65 {
				continue // the seam is blended
			}
			want := [3]float32{50, 100, 200} // blue, green, red
			if x > 65 {
				want = [3]float32{60, 40, 20}
			}
			i := y*size + x
			if got := [3]float32{buf[i], buf[plane+i], buf[2*plane+i]}; got != want {
				t.Fatalf("pixel (%d,%d) = %v, want %v", x, y, got, want)
			}
		}
	}
}
