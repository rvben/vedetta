package cry

import (
	"math"
	"math/cmplx"
	"sync"
)

// frontend holds what the feature extraction derives once from a bundle's
// weights: the analysis window, and for each spectrum bin the span of mel bands
// it contributes to. A mel filterbank is triangular, so a bin feeds only a few
// neighbouring bands and the rest of its row is zero.
type frontend struct {
	hann     [400]float64
	melLow   [257]uint8 // first band with a non-zero weight for the bin
	melEnd   [257]uint8 // one past the last such band; equal to melLow when none
	resample []float32
	mel64    []float64
	fft      *fftPlan
}

func newFrontend(meta manifest) frontend {
	var f frontend
	for i := range f.hann {
		f.hann[i] = .5 - .5*math.Cos(2*math.Pi*float64(i)/400)
	}
	f.resample = make([]float32, len(meta.Resample))
	for i, v := range meta.Resample {
		f.resample[i] = float32(v)
	}
	f.mel64 = make([]float64, len(meta.Mel))
	for i, v := range meta.Mel {
		f.mel64[i] = float64(v)
	}
	f.fft = fftPlanFor(512)
	for bin := range f.melLow {
		row := meta.Mel[bin*64 : (bin+1)*64]
		for band, weight := range row {
			if weight == 0 {
				continue
			}
			if f.melEnd[bin] == 0 {
				f.melLow[bin] = uint8(band)
			}
			f.melEnd[bin] = uint8(band + 1)
		}
	}
	return f
}

type featureScratch struct {
	normalized []float32
	padded     []float64
}

var featureScratchPool = sync.Pool{New: func() any { return &featureScratch{} }}

// features matches the official YAMNet frontend: periodic Hann, magnitude
// (not power) STFT, 64 TensorFlow mel bands and natural log with .001 offset.
// Reference waveform padding completes the last patch, never an RTP outage.
func (m *Model) features(pcm []int16) [][]float32 {
	// Upsampling by two interleaves zeros with the samples, so only every other
	// filter tap meets a sample: output n takes the taps j of n's parity, where
	// tap j reads pcm[(n+20-j)/2].
	f := &m.frontend
	scratch := featureScratchPool.Get().(*featureScratch)
	defer featureScratchPool.Put(scratch)

	var normalized []float32
	if cap(scratch.normalized) < len(pcm) {
		normalized = make([]float32, len(pcm))
	} else {
		normalized = scratch.normalized[:len(pcm)]
	}
	scratch.normalized = normalized
	for i, v := range pcm {
		normalized[i] = float32(v) / 32768
	}
	const first = 15600
	waveLen := len(pcm) * 2
	hops := (waveLen - first + 7679) / 7680
	paddedLen := first + hops*7680
	var padded []float64
	if cap(scratch.padded) < paddedLen {
		padded = make([]float64, paddedLen)
	} else {
		padded = scratch.padded[:paddedLen]
		clear(padded[waveLen:])
	}
	scratch.padded = padded
	taps := f.resample
	for n := 0; n < waveLen; n++ {
		var sample float32
		firstTap := n & 1
		if lowest := n + 20 - 2*(len(pcm)-1); lowest > firstTap {
			firstTap = lowest
		}
		last := min(n+20, len(taps)-1)
		for j := firstTap; j <= last; j += 2 {
			sample += normalized[(n+20-j)/2] * taps[j]
		}
		padded[n] = float64(sample)
	}
	frames := (len(padded)-400)/160 + 1
	mel := make([]float32, frames*64)
	var bins [512]complex128
	for frame := range frames {
		window := padded[frame*160:][:len(f.hann)]
		for i, h := range f.hann {
			bins[i] = complex(window[i]*h, 0)
		}
		clear(bins[len(f.hann):])
		f.fft.transform(bins[:])
		var sums [64]float64
		for bin := 0; bin <= 256; bin++ {
			magnitude := math.Sqrt(real(bins[bin])*real(bins[bin]) + imag(bins[bin])*imag(bins[bin]))
			weights := f.mel64[bin*64 : (bin+1)*64]
			for band := int(f.melLow[bin]); band < int(f.melEnd[bin]); band++ {
				sums[band] += magnitude * weights[band]
			}
		}
		for band, v := range sums {
			mel[frame*64+band] = float32(math.Log(v + .001))
		}
	}
	patches := make([][]float32, hops+1)
	for i := range patches {
		patches[i] = mel[i*48*64 : (i*48+96)*64]
	}
	return patches
}

// fft applies an in-place radix-2 FFT using a cached plan for its length.
func fft(a []complex128) {
	fftPlanFor(len(a)).transform(a)
}

type fftSwap struct{ i, j int }

type fftStage struct {
	size int
	tw   []complex128
}

type fftPlan struct {
	swaps  []fftSwap
	stages []fftStage
}

var fftPlanCache sync.Map // int -> *fftPlan

func fftPlanFor(n int) *fftPlan {
	if p, ok := fftPlanCache.Load(n); ok {
		return p.(*fftPlan)
	}
	p := newFFTPlan(n)
	actual, _ := fftPlanCache.LoadOrStore(n, p)
	return actual.(*fftPlan)
}

func newFFTPlan(n int) *fftPlan {
	p := &fftPlan{}
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			p.swaps = append(p.swaps, fftSwap{i, j})
		}
	}
	for size := 2; size <= n; size *= 2 {
		step := cmplx.Exp(complex(0, -2*math.Pi/float64(size)))
		tw := make([]complex128, size/2)
		w := complex(1, 0)
		for j := range tw {
			tw[j] = w
			w *= step
		}
		p.stages = append(p.stages, fftStage{size: size, tw: tw})
	}
	return p
}

func (p *fftPlan) transform(a []complex128) {
	for _, s := range p.swaps {
		a[s.i], a[s.j] = a[s.j], a[s.i]
	}
	for _, stage := range p.stages {
		size := stage.size
		half := size / 2
		for base := 0; base < len(a); base += size {
			for j, w := range stage.tw {
				u := a[base+j]
				v := a[base+j+half] * w
				a[base+j] = u + v
				a[base+j+half] = u - v
			}
		}
	}
}
