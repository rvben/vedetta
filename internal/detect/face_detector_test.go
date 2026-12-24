package detect

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"testing"

	"github.com/rvben/vedetta/internal/detect/onnxruntime"
)

func fillRect(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

func TestFaceDetectorInputSize(t *testing.T) {
	d := &faceDetector{}
	for _, tc := range []struct {
		w, h         int
		wantW, wantH int64
		wantScale    float64
	}{
		{320, 240, 320, 256, 1}, // kept, with the sides rounded up
		{64, 32, 64, 32, 1},
		{1, 1, 32, 32, 1},
		{640, 640, 640, 640, 1},
		{1280, 720, 640, 384, 0.5}, // scaled to 640x360
		{500, 2000, 160, 640, 0.32},
		{5000, 1, 640, 32, 0.128}, // a side never rounds to nothing
	} {
		input, scale := d.prepareInput(image.NewRGBA(image.Rect(0, 0, tc.w, tc.h)))
		want := []int64{1, 3, tc.wantH, tc.wantW}
		if fmt.Sprint(input.Shape) != fmt.Sprint(want) || math.Abs(scale-tc.wantScale) > 1e-9 {
			t.Errorf("%dx%d: shape %v scale %v, want %v and %v", tc.w, tc.h, input.Shape, scale, want, tc.wantScale)
		}
		if len(input.Data) != int(3*tc.wantH*tc.wantW) {
			t.Errorf("%dx%d: %d values for shape %v", tc.w, tc.h, len(input.Data), input.Shape)
		}
	}
}

// cropRegion returns a SubImage: its Pix starts at the crop and its bounds do
// not start at zero. Adding the origin to the index again reads the wrong
// pixels or past the end, for every person who does not stand in the top left.
func TestFaceDetectorInputReadsTheCrop(t *testing.T) {
	for _, tc := range []struct {
		name  string
		frame image.Rectangle
		crop  image.Rectangle
	}{
		{"kept size", image.Rect(0, 0, 640, 640), image.Rect(600, 610, 640, 640)},
		{"scaled down", image.Rect(0, 0, 1600, 1600), image.Rect(320, 320, 1600, 1600)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := image.NewRGBA(tc.frame)
			fillRect(frame, frame.Rect, color.RGBA{R: 1, G: 2, B: 3, A: 255})
			fillRect(frame, tc.crop, color.RGBA{R: 200, G: 100, B: 50, A: 255})
			crop := cropRegion(frame, [4]int{tc.crop.Min.X, tc.crop.Min.Y, tc.crop.Max.X, tc.crop.Max.Y})

			// The buffer is reused, so what an earlier picture left in it
			// must not show up in the padding.
			d := &faceDetector{}
			dirty := image.NewRGBA(image.Rect(0, 0, 640, 640))
			fillRect(dirty, dirty.Rect, color.RGBA{R: 255, G: 255, B: 255, A: 255})
			d.prepareInput(dirty)

			input, scale := d.prepareInput(crop)
			w, h := int(input.Shape[3]), int(input.Shape[2])
			coveredW, coveredH := int(float64(tc.crop.Dx())*scale), int(float64(tc.crop.Dy())*scale)
			for y := range h {
				for x := range w {
					want := [3]float32{50, 100, 200} // blue, green, red
					if x >= coveredW || y >= coveredH {
						want = [3]float32{}
					}
					i := y*w + x
					got := [3]float32{input.Data[i], input.Data[w*h+i], input.Data[2*w*h+i]}
					if got != want {
						t.Fatalf("pixel (%d,%d) = %v, want %v", x, y, got, want)
					}
				}
			}
		})
	}
}

func emptyFaceOutputs(inputW, inputH int) map[string]*onnxruntime.Tensor {
	outputs := map[string]*onnxruntime.Tensor{}
	for _, stride := range []int{8, 16, 32} {
		cells := (inputW / stride) * (inputH / stride)
		for kind, width := range map[string]int{"cls": 1, "obj": 1, "bbox": 4, "kps": 10} {
			outputs[fmt.Sprintf("%s_%d", kind, stride)] = onnxruntime.NewTensor(
				[]int64{1, int64(cells), int64(width)}, make([]float32, cells*width))
		}
	}
	return outputs
}

func TestDecodeFaces(t *testing.T) {
	const w, h = 96, 64
	outputs := emptyFaceOutputs(w, h)
	// Stride 16 has 6 columns: cell 15 is column 3 in row 2.
	outputs["cls_16"].Data[15] = 0.81
	outputs["obj_16"].Data[15] = 1
	copy(outputs["bbox_16"].Data[60:], []float32{0.5, -0.25, float32(math.Log(2)), float32(math.Log(3))})
	copy(outputs["kps_16"].Data[150:], []float32{0, 0, 1, 0, 0.5, 0.5, 0, 1, 1, 1})
	// A likely object that is not a face, and the other way round.
	outputs["obj_8"].Data[0] = 1
	outputs["cls_8"].Data[1] = 1
	// Values that are not numbers are not a face either.
	outputs["cls_32"].Data[0] = float32(math.NaN())
	outputs["obj_32"].Data[0] = 1

	faces, err := decodeFaces(outputs, w, h, 0.5)
	if err != nil {
		t.Fatal(err)
	}
	if len(faces) != 1 {
		t.Fatalf("found %d faces, want 1: %+v", len(faces), faces)
	}
	got := faces[0]
	if math.Abs(float64(got.score)-0.9) > 1e-6 {
		t.Errorf("score = %v, want the root of 0.81", got.score)
	}
	// Centre (3.5, 1.75) and size (2, 3) in cells of 16 pixels at half scale.
	if want := [4]int{80, 8, 144, 104}; got.box != want {
		t.Errorf("box = %v, want %v", got.box, want)
	}
	if want := [5][2]float32{{96, 64}, {128, 64}, {112, 80}, {96, 96}, {128, 96}}; got.landmarks != want {
		t.Errorf("landmarks = %v, want %v", got.landmarks, want)
	}
}

// A model with other outputs must be an error, not a picture without faces.
func TestDecodeFacesRejectsOtherOutputs(t *testing.T) {
	outputs := emptyFaceOutputs(64, 64)
	delete(outputs, "kps_32")
	if _, err := decodeFaces(outputs, 64, 64, 1); err == nil || !strings.Contains(err.Error(), "kps_32") {
		t.Errorf("missing output: error = %v", err)
	}
	outputs = emptyFaceOutputs(64, 64)
	outputs["bbox_16"].Data = outputs["bbox_16"].Data[:60]
	if _, err := decodeFaces(outputs, 64, 64, 1); err == nil || !strings.Contains(err.Error(), "bbox_16") {
		t.Errorf("short output: error = %v", err)
	}
}
