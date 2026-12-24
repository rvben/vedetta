package detect

import (
	"image"
	"log/slog"
	"math"
	"sort"
)

// numQueries is how many objects a query model can report per frame.
const numQueries = 300

// queryModel describes a detection transformer as the scripts in tools/detr
// write it: the frame stretched to a square, and one row per query holding a
// box and class logits.
type queryModel struct {
	name      string
	inputSize int
	// mean and std normalize pixel values that run from 0 to 1.
	mean, std [3]float32
	// labels names each class column, or is "" for a column that stands for no
	// class.
	labels []string
}

func (m *queryModel) stride() int { return 4 + len(m.labels) }

func (m *queryModel) format() *modelFormat {
	return &modelFormat{
		name:         m.name,
		inputSize:    m.inputSize,
		outputShape:  []int{1, numQueries, m.stride()},
		prepareRGBA:  m.prepareRGBA,
		prepareRGB24: m.prepareRGB24,
		decode:       m.decode,
	}
}

func (m *queryModel) prepareRGBA(buf []float32, img *image.RGBA) ([]float32, float64, float64, float64) {
	b := img.Bounds()
	m.resize(buf, img.Pix[img.PixOffset(b.Min.X, b.Min.Y):], b.Dx(), b.Dy(), img.Stride, 4)
	return buf, 1, 0, 0
}

func (m *queryModel) prepareRGB24(buf []float32, data []byte, w, h int) ([]float32, float64, float64, float64) {
	m.resize(buf, data, w, h, w*3, 3)
	return buf, 1, 0, 0
}

// resizeSpan names the source samples one output sample is averaged from.
type resizeSpan struct {
	first   int
	weights []float32
}

// bilinearSpans computes a triangle filter that widens with the reduction, so
// that shrinking averages every source sample instead of skipping some. This
// is the resize the models were trained with.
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

// resize stretches an interleaved 8-bit image to the model's square input and
// writes it to buf as normalized planar RGB.
func (m *queryModel) resize(buf []float32, pix []byte, w, h, stride, channels int) {
	size := m.inputSize
	plane := size * size
	columns := bilinearSpans(w, size)
	rows := bilinearSpans(h, size)

	var scale, offset [3]float32
	for c := range 3 {
		scale[c] = 1 / (255 * m.std[c])
		offset[c] = -m.mean[c] / m.std[c]
	}
	for c := range 3 {
		fillFloat32(buf[c*plane:(c+1)*plane], offset[c])
	}

	// Each source row is narrowed once and added to every output row it
	// contributes to. Rows arrive in order, so the output rows still open form
	// a window that only moves down.
	line := make([]float32, 3*size)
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

// decode reads one detection per query: its most likely class and its box,
// given as center and size relative to the frame. The network is trained to
// report each object once, so overlapping boxes are kept.
func (m *queryModel) decode(output []float32, scoreThreshold float32, _, _, _ float64, frameW, frameH int) []Detection {
	stride := m.stride()
	if len(output) != numQueries*stride {
		slog.Error("unexpected model output size", "model", m.name,
			"got", len(output), "want", numQueries*stride)
		return nil
	}

	var detections []Detection
	for q := range numQueries {
		row := output[q*stride : (q+1)*stride]
		best, logit := -1, float32(math.Inf(-1))
		for id, v := range row[4:] {
			if v > logit && m.labels[id] != "" {
				best, logit = id, v
			}
		}
		score := float32(1 / (1 + math.Exp(-float64(logit))))
		if best < 0 || score < scoreThreshold {
			continue
		}

		cx, cy := float64(row[0])*float64(frameW), float64(row[1])*float64(frameH)
		w, h := float64(row[2])*float64(frameW), float64(row[3])*float64(frameH)
		box, ok := clampBox([4]int{int(cx - w/2), int(cy - h/2), int(cx + w/2), int(cy + h/2)}, frameW, frameH)
		if !ok {
			continue
		}
		detections = append(detections, Detection{Label: m.labels[best], Score: score, Box: box})
	}

	sort.SliceStable(detections, func(i, j int) bool { return detections[i].Score > detections[j].Score })
	return detections
}
