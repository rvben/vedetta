package stream

import "math"

// resampleTaps is the filter length in input samples when upsampling.
const resampleTaps = 32

// resampler converts mono PCM between two fixed rates with a windowed-sinc
// filter. It carries its state across calls, so a stream can be fed in chunks
// of any size without a seam between them.
type resampler struct {
	up, down int         // output/input ratio in lowest terms
	filters  [][]float64 // one filter per output phase
	buf      []int16     // input still needed by the filter
	idx      int         // position in buf of the next output sample
	phase    int
}

func newResampler(from, to int) *resampler {
	a, b := from, to
	for b != 0 {
		a, b = b, a%b
	}
	r := &resampler{up: to / a, down: from / a}

	// When downsampling, the filter has to cut off at the output's bandwidth
	// and gets proportionally longer.
	scale := math.Min(1, float64(to)/float64(from))
	half := int(math.Ceil(resampleTaps / 2 / scale))
	cutoff := 0.92 * scale

	r.filters = make([][]float64, r.up)
	for phase := range r.filters {
		filter, sum := make([]float64, 2*half), 0.0
		for k := range filter {
			x := float64(k-half+1) - float64(phase)/float64(r.up)
			sinc := 1.0
			if x != 0 {
				sinc = math.Sin(math.Pi*cutoff*x) / (math.Pi * cutoff * x)
			}
			filter[k] = sinc * (0.5 + 0.5*math.Cos(math.Pi*x/float64(half)))
			sum += filter[k]
		}
		for k := range filter {
			filter[k] /= sum
		}
		r.filters[phase] = filter
	}
	r.buf = make([]int16, half-1)
	return r
}

func (r *resampler) process(in []int16) []int16 {
	r.buf = append(r.buf, in...)
	out := make([]int16, 0, len(in)*r.up/r.down+1)
	if r.up == 6 && r.down == 1 && r.phase == 0 {
		f := &r.filters
		l := len(r.filters[0])
		for r.idx+l <= len(r.buf) {
			base := r.idx
			var s0, s1, s2, s3, s4, s5 float64
			for k := range l {
				x := float64(r.buf[base+k])
				s0 += (*f)[0][k] * x
				s1 += (*f)[1][k] * x
				s2 += (*f)[2][k] * x
				s3 += (*f)[3][k] * x
				s4 += (*f)[4][k] * x
				s5 += (*f)[5][k] * x
			}
			out = append(out, quantizePCM(s0), quantizePCM(s1), quantizePCM(s2),
				quantizePCM(s3), quantizePCM(s4), quantizePCM(s5))
			r.idx++
		}
	} else {
		for r.idx+len(r.filters[0]) <= len(r.buf) {
			sum := 0.0
			for k, c := range r.filters[r.phase] {
				sum += c * float64(r.buf[r.idx+k])
			}
			out = append(out, quantizePCM(sum))
			r.phase += r.down
			r.idx += r.phase / r.up
			r.phase %= r.up
		}
	}
	used := min(r.idx, len(r.buf))
	r.buf = r.buf[:copy(r.buf, r.buf[used:])]
	r.idx -= used
	return out
}

func quantizePCM(sum float64) int16 {
	return int16(math.Round(max(math.MinInt16, min(math.MaxInt16, sum))))
}
