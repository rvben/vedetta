package detect

import (
	"image"
	"log/slog"
	"math"
	"sort"
)

const (
	rfdetrInputSize = 384
	rfdetrQueries   = 300
	// rfdetrClasses counts the class columns, which are numbered by original
	// COCO category id. Column 0 and the ids COCO retired are never trained.
	rfdetrClasses = 91
	rfdetrStride  = 4 + rfdetrClasses
)

// rfdetrFormat is RF-DETR nano as tools/rfdetr/prepare.py writes it: the frame
// stretched to a square, and one row per query holding a box and class logits.
var rfdetrFormat = &modelFormat{
	name:         "RF-DETR",
	inputSize:    rfdetrInputSize,
	outputShape:  []int{1, rfdetrQueries, rfdetrStride},
	prepareRGBA:  prepareRFDETRInput,
	prepareRGB24: prepareRFDETRInputFromRGB24,
	decode:       decodeRFDETR,
}

// The ImageNet statistics RF-DETR normalizes its input with.
var (
	rfdetrMean = [3]float32{0.485, 0.456, 0.406}
	rfdetrStd  = [3]float32{0.229, 0.224, 0.225}
)

// rfdetrLabels maps each class column to its label, or "" for a column that
// stands for no class.
var rfdetrLabels = func() [rfdetrClasses]string {
	retired := map[int]bool{12: true, 26: true, 29: true, 30: true, 45: true, 66: true, 68: true, 69: true, 71: true, 83: true}
	var labels [rfdetrClasses]string
	next := 0
	for id := 1; id < rfdetrClasses; id++ {
		if !retired[id] {
			labels[id] = CocoLabels[next]
			next++
		}
	}
	return labels
}()

func prepareRFDETRInput(buf []float32, img *image.RGBA) ([]float32, float64, float64, float64) {
	b := img.Bounds()
	resizeNormalized(buf, img.Pix[img.PixOffset(b.Min.X, b.Min.Y):], b.Dx(), b.Dy(), img.Stride, 4)
	return buf, 1, 0, 0
}

func prepareRFDETRInputFromRGB24(buf []float32, data []byte, w, h int) ([]float32, float64, float64, float64) {
	resizeNormalized(buf, data, w, h, w*3, 3)
	return buf, 1, 0, 0
}

// resizeSpan names the source samples one output sample is averaged from.
type resizeSpan struct {
	first   int
	weights []float32
}

// bilinearSpans computes a triangle filter that widens with the reduction, so
// that shrinking averages every source sample instead of skipping some. This
// is the resize the model was trained with.
func bilinearSpans(src, dst int) []resizeSpan {
	scale := float64(src) / float64(dst)
	support := max(scale, 1)
	spans := make([]resizeSpan, dst)
	for i := range spans {
		center := (float64(i) + 0.5) * scale
		first := max(int(center-support+0.5), 0)
		last := min(int(center+support+0.5), src)
		weights := make([]float32, last-first)
		sum := 0.0
		for j := range weights {
			w := max(1-math.Abs((float64(first+j)+0.5-center)/support), 0)
			weights[j] = float32(w)
			sum += w
		}
		for j := range weights {
			weights[j] /= float32(sum)
		}
		spans[i] = resizeSpan{first, weights}
	}
	return spans
}

// resizeNormalized stretches an interleaved 8-bit image to the model's square
// input and writes it to buf as normalized planar RGB.
func resizeNormalized(buf []float32, pix []byte, w, h, stride, channels int) {
	const size = rfdetrInputSize
	const plane = size * size
	columns := bilinearSpans(w, size)
	rows := bilinearSpans(h, size)

	var scale, offset [3]float32
	for c := range 3 {
		scale[c] = 1 / (255 * rfdetrStd[c])
		offset[c] = -rfdetrMean[c] / rfdetrStd[c]
	}
	for c := range 3 {
		fillFloat32(buf[c*plane:(c+1)*plane], offset[c])
	}

	// Each source row is narrowed once and added to every output row it
	// contributes to. Rows arrive in order, so the output rows still open form
	// a window that only moves down.
	var line [3 * size]float32
	open := 0
	for y := range h {
		for open < size && rows[open].first+len(rows[open].weights) <= y {
			open++
		}
		if open == size {
			break
		}
		src := pix[y*stride:]
		for x, span := range columns {
			var r, g, b float32
			at := span.first * channels
			for _, weight := range span.weights {
				px := src[at : at+3 : at+3]
				r += weight * float32(px[0])
				g += weight * float32(px[1])
				b += weight * float32(px[2])
				at += channels
			}
			line[x], line[size+x], line[2*size+x] = r*scale[0], g*scale[1], b*scale[2]
		}
		for out := open; out < size && rows[out].first <= y; out++ {
			weight := rows[out].weights[y-rows[out].first]
			for c := range 3 {
				dst := buf[c*plane+out*size : c*plane+(out+1)*size]
				for x, v := range line[c*size : (c+1)*size] {
					dst[x] += weight * v
				}
			}
		}
	}
}

// decodeRFDETR reads one detection per query: its most likely class and its
// box, given as center and size relative to the frame. The network is trained
// to report each object once, so overlapping boxes are kept.
func decodeRFDETR(output []float32, scoreThreshold float32, _, _, _ float64, frameW, frameH int) []Detection {
	if len(output) != rfdetrQueries*rfdetrStride {
		slog.Error("unexpected model output size", "model", "RF-DETR",
			"got", len(output), "want", rfdetrQueries*rfdetrStride)
		return nil
	}

	var detections []Detection
	for q := range rfdetrQueries {
		row := output[q*rfdetrStride : (q+1)*rfdetrStride]
		best, logit := 0, float32(math.Inf(-1))
		for id, v := range row[4:] {
			if v > logit && rfdetrLabels[id] != "" {
				best, logit = id, v
			}
		}
		score := float32(1 / (1 + math.Exp(-float64(logit))))
		if best == 0 || score < scoreThreshold {
			continue
		}

		cx, cy := float64(row[0])*float64(frameW), float64(row[1])*float64(frameH)
		w, h := float64(row[2])*float64(frameW), float64(row[3])*float64(frameH)
		box, ok := clampBox([4]int{int(cx - w/2), int(cy - h/2), int(cx + w/2), int(cy + h/2)}, frameW, frameH)
		if !ok {
			continue
		}
		detections = append(detections, Detection{Label: rfdetrLabels[best], Score: score, Box: box})
	}

	sort.SliceStable(detections, func(i, j int) bool { return detections[i].Score > detections[j].Score })
	return detections
}
