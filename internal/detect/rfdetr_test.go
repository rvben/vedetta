package detect

import (
	"image"
	"math"
	"slices"
	"testing"
)

// rfdetrPattern draws an image whose channels vary at different rates, so that
// a skipped sample or a swapped channel or axis changes the result.
func rfdetrPattern(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			at := img.PixOffset(x, y)
			img.Pix[at] = byte(x*7 + y*3)
			img.Pix[at+1] = byte(x * y)
			img.Pix[at+2] = byte(x/9*40 + y/5*30)
			img.Pix[at+3] = 255
		}
	}
	return img
}

// The expected values are Pillow's bilinear resize of the same pattern in
// floating point, normalized with the ImageNet statistics.
func TestRFDETRInputMatchesPillow(t *testing.T) {
	type sample struct {
		c, y, x int
		want    float64
	}
	for _, tc := range []struct {
		w, h    int
		samples []sample
	}{
		{640, 360, []sample{ // narrower and taller
			{0, 0, 0, -2.066530}, {0, 100, 200, -1.134836}, {1, 0, 383, -2.035714}, {1, 191, 192, 0.393519},
			{2, 383, 0, -0.375250}, {2, 383, 383, -0.255736}, {2, 57, 301, 1.611678},
		}},
		{200, 500, []sample{ // wider and shorter
			{0, 0, 0, -2.103392}, {0, 100, 200, -0.495734}, {1, 0, 383, -1.051627}, {1, 191, 192, 0.040558},
			{2, 383, 0, 0.879652}, {2, 383, 383, -1.630152}, {2, 57, 301, -0.260829},
		}},
	} {
		img := rfdetrPattern(tc.w, tc.h)
		input, scale, padX, padY := prepareRFDETRInput(make([]float32, rfdetrFormat.inputLen()), img)
		if scale != 1 || padX != 0 || padY != 0 {
			t.Errorf("%dx%d: placement = %v %v %v, want 1 0 0", tc.w, tc.h, scale, padX, padY)
		}
		for _, s := range tc.samples {
			got := float64(input[(s.c*rfdetrInputSize+s.y)*rfdetrInputSize+s.x])
			if math.Abs(got-s.want) > 1e-4 {
				t.Errorf("%dx%d channel %d row %d column %d = %f, want %f", tc.w, tc.h, s.c, s.y, s.x, got, s.want)
			}
		}
	}
}

// Both frame layouts give the same input, also from a sub-image and into a
// buffer that still holds the previous frame.
func TestRFDETRInputIsTheSameForEveryLayout(t *testing.T) {
	const w, h = 321, 201
	full := rfdetrPattern(w+20, h+10)
	sub := full.SubImage(image.Rect(12, 7, 12+w, 7+h)).(*image.RGBA)
	packed := make([]byte, 0, w*h*3)
	for y := 7; y < 7+h; y++ {
		for x := 12; x < 12+w; x++ {
			at := full.PixOffset(x, y)
			packed = append(packed, full.Pix[at:at+3]...)
		}
	}

	fromRGBA, _, _, _ := prepareRFDETRInput(make([]float32, rfdetrFormat.inputLen()), sub)
	dirty := slices.Repeat([]float32{9}, rfdetrFormat.inputLen())
	fromRGB24, _, _, _ := prepareRFDETRInputFromRGB24(dirty, packed, w, h)
	if !slices.Equal(fromRGBA, fromRGB24) {
		t.Fatal("the RGBA and RGB24 inputs differ")
	}
}

// rfdetrRow is one query's box and its logit for one class column.
type rfdetrRow struct {
	column       int
	logit        float32
	cx, cy, w, h float32
}

func rfdetrOutput(rows ...rfdetrRow) []float32 {
	out := make([]float32, rfdetrQueries*rfdetrStride)
	for q := range rfdetrQueries {
		for c := range rfdetrClasses {
			out[q*rfdetrStride+4+c] = -10
		}
	}
	for q, r := range rows {
		row := out[q*rfdetrStride:]
		row[0], row[1], row[2], row[3] = r.cx, r.cy, r.w, r.h
		row[4+r.column] = r.logit
	}
	return out
}

func TestDecodeRFDETR(t *testing.T) {
	out := rfdetrOutput(
		rfdetrRow{column: 3, logit: 0, cx: 0.5, cy: 0.5, w: 0.5, h: 0.25},
		rfdetrRow{column: 1, logit: 2, cx: 0.125, cy: 0.5, w: 0.5, h: 0.5}, // reaches past the left edge
		rfdetrRow{column: 18, logit: -1, cx: 0.5, cy: 0.5, w: 0.1, h: 0.1}, // below the threshold
		rfdetrRow{column: 90, logit: 1, cx: 2, cy: 2, w: 0.1, h: 0.1},      // outside the frame
	)
	got := decodeRFDETR(out, 0.5, 1, 0, 0, 640, 480)
	want := []Detection{
		{Label: "person", Score: 0.880797, Box: [4]int{0, 120, 240, 360}},
		{Label: "car", Score: 0.5, Box: [4]int{160, 180, 480, 300}},
	}
	if len(got) != len(want) {
		t.Fatalf("detections = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Label != want[i].Label || got[i].Box != want[i].Box || math.Abs(float64(got[i].Score-want[i].Score)) > 1e-6 {
			t.Errorf("detection %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// Columns that stand for no class hold untrained values, which must neither be
// reported nor hide the class below them.
func TestDecodeRFDETRIgnoresUnusedColumns(t *testing.T) {
	for _, unused := range []int{0, 12, 83} {
		out := rfdetrOutput(rfdetrRow{column: 17, logit: 1, cx: 0.5, cy: 0.5, w: 0.5, h: 0.5})
		out[4+unused] = 5
		got := decodeRFDETR(out, 0.5, 1, 0, 0, 100, 100)
		if len(got) != 1 || got[0].Label != "cat" {
			t.Errorf("column %d: detections = %+v, want one cat", unused, got)
		}
	}
}

func TestDecodeRFDETRRejectsWrongOutputSize(t *testing.T) {
	if got := decodeRFDETR(make([]float32, 10), 0, 1, 0, 0, 100, 100); got != nil {
		t.Fatalf("detections = %+v, want none", got)
	}
}

// The ids are COCO's published category ids, picked on both sides of each
// retired one.
func TestRFDETRLabelsFollowCOCOCategoryIDs(t *testing.T) {
	for id, want := range map[int]string{
		1: "person", 3: "car", 11: "fire hydrant", 13: "stop sign", 17: "cat", 18: "dog",
		25: "giraffe", 27: "backpack", 28: "umbrella", 31: "handbag", 44: "bottle", 46: "wine glass",
		65: "bed", 67: "dining table", 70: "toilet", 72: "tv", 82: "refrigerator", 84: "book", 90: "toothbrush",
	} {
		if got := rfdetrLabels[id]; got != want {
			t.Errorf("id %d = %q, want %q", id, got, want)
		}
	}
	named := 0
	for _, label := range rfdetrLabels {
		if label != "" {
			named++
		}
	}
	if named != len(CocoLabels) {
		t.Errorf("%d columns are named, want %d", named, len(CocoLabels))
	}
}

func TestFormatForInput(t *testing.T) {
	for _, tc := range []struct {
		shape []int64
		want  *modelFormat
	}{
		{[]int64{1, 3, 640, 640}, yoloFormat},
		{[]int64{1, 3, 384, 384}, rfdetrFormat},
		{[]int64{0, 3, 384, 384}, rfdetrFormat},
		{[]int64{1, 3, 0, -1}, yoloFormat},
		{nil, yoloFormat},
		{[]int64{1, 3, 416, 416}, nil},
		{[]int64{1, 3, 384, 640}, nil},
	} {
		got, err := formatForInput(tc.shape)
		if got != tc.want || (err == nil) != (tc.want != nil) {
			t.Errorf("formatForInput(%v) = %v, %v, want %v", tc.shape, got, err, tc.want)
		}
	}
}

func TestFormatForShapesComparesTheWholeShape(t *testing.T) {
	got, err := formatForShapes(modelFormats, []int{1, 3, 384, 384}, []int{1, 300, 95})
	if err != nil || got != rfdetrFormat {
		t.Errorf("got %v, %v, want RF-DETR", got, err)
	}
	if got, err := formatForShapes(modelFormats, []int{1, 3, 384, 384}, []int{1, 95, 300}); err == nil {
		t.Errorf("a transposed output was accepted as %v", got)
	}
}
