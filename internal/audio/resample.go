package audio

import (
	"math"
	"slices"
)

// Upsampler interpolates mono PCM at an integer ratio with a 64-tap,
// Blackman-windowed low-pass filter. It retains history and 32 input samples
// of lookahead across calls; RTP packet boundaries never become audio edges.
// Flush supplies only the lookahead, preserving exactly N*factor output samples.
type Upsampler struct {
	factor  int
	coeffT  [64][6]float64 // transposed: coeffT[tap][phase]
	history [128]float64
	input   int64
	flushed bool
}

func NewUpsampler(factor int) *Upsampler {
	if factor < 1 || factor > 6 {
		panic("audio upsample factor must be 1..6")
	}
	r := &Upsampler{factor: factor}
	var raw [6][64]float64
	var sums [6]float64
	for phase := range factor {
		for tap := range 64 {
			x := float64(tap-31) - float64(phase)/float64(factor)
			v := 0.94
			if x != 0 {
				v = math.Sin(math.Pi*0.94*x) / (math.Pi * x)
			}
			window := 0.42 - 0.5*math.Cos(2*math.Pi*float64(tap)/63) + 0.08*math.Cos(4*math.Pi*float64(tap)/63)
			raw[phase][tap] = v * window
			sums[phase] += v * window
		}
	}
	for phase := range factor {
		for tap := range 64 {
			r.coeffT[tap][phase] = raw[phase][tap] / sums[phase]
		}
	}
	return r
}

func (r *Upsampler) Process(pcm []int16) []int16 {
	if r.flushed || len(pcm) == 0 {
		return nil
	}
	out := make([]int16, 0, len(pcm)*r.factor)
	for _, sample := range pcm {
		out = r.appendSample(out, sample)
	}
	return out
}

// AppendG711 decodes a packet directly into the filter, appending the
// resulting PCM to dst. The caller owns dst and can reuse it after encoding.
func (r *Upsampler) AppendG711(dst []int16, payload []byte, aLaw bool) []int16 {
	if r.flushed {
		return dst
	}
	table := muLawPCM
	if aLaw {
		table = aLawPCM
	}
	dst = slices.Grow(dst, len(payload)*r.factor)
	for _, code := range payload {
		dst = r.appendSample(dst, table[code])
	}
	return dst
}

func (r *Upsampler) appendSample(out []int16, sample int16) []int16 {
	if r.factor == 1 {
		return append(out, sample)
	}
	// Mirror the ring so the last 64 samples are contiguous for every
	// phase. The zero-initialized prefix supplies the leading silence.
	pos := int(r.input & 63)
	r.history[pos], r.history[pos+64] = float64(sample), float64(sample)
	r.input++
	if r.input <= 32 {
		return out
	}
	window := r.history[pos+1 : pos+65]
	if r.factor == 6 {
		var s0, s1, s2, s3, s4, s5 float64
		for tap, x := range window {
			c := &r.coeffT[tap]
			s0 += x * c[0]
			s1 += x * c[1]
			s2 += x * c[2]
			s3 += x * c[3]
			s4 += x * c[4]
			s5 += x * c[5]
		}
		return append(out, clamp16(s0), clamp16(s1), clamp16(s2), clamp16(s3), clamp16(s4), clamp16(s5))
	}
	var sums [6]float64
	for tap, x := range window {
		c := &r.coeffT[tap]
		for phase := range r.factor {
			sums[phase] += x * c[phase]
		}
	}
	for phase := range r.factor {
		out = append(out, clamp16(sums[phase]))
	}
	return out
}

func clamp16(value float64) int16 {
	value = math.Round(value)
	value = math.Max(-32768, math.Min(32767, value))
	return int16(value)
}

func (r *Upsampler) Flush() []int16 {
	if r.flushed {
		return nil
	}
	var out []int16
	if r.factor != 1 && r.input > 0 {
		out = r.Process(make([]int16, 32))
	}
	r.flushed = true
	return out
}
