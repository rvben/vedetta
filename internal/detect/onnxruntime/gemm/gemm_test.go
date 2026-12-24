package gemm

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
)

func random(rng *rand.Rand, size int) []float32 {
	values := make([]float32, size)
	for i := range values {
		values[i] = rng.Float32()*2 - 1
	}
	return values
}

// checkProduct compares c with the product computed in float64 from the
// definition. The tolerance is the rounding error bound of a sum of k products.
func checkProduct(t *testing.T, c, a, b []float32, m, n, k int) {
	t.Helper()
	const epsilon = 1.0 / (1 << 23)
	for i := range m {
		for j := range n {
			var want, size float64
			for p := range k {
				v := float64(a[i*k+p]) * float64(b[p*n+j])
				want += v
				size += math.Abs(v)
			}
			got := float64(c[i*n+j])
			if !(math.Abs(got-want) <= float64(k+1)*epsilon*size) {
				t.Fatalf("%dx%dx%d: c[%d,%d] = %v, want %v", m, n, k, i, j, got, want)
			}
		}
	}
}

// Every side takes sizes around the tile and block limits, where a tile or
// block is partly filled.
func TestMulMatchesTheDefinition(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	shapes := [][3]int{
		{1, 1, 1}, {1, 1000, 3}, {1000, 1, 3}, {1, 1, 1000},
		{blockRows + 1, blockCols + 1, blockDepth + 1},
		{blockRows, blockCols, blockDepth},
		{2*blockRows + 5, 30, 2*blockDepth + 3},
		{30, 2*blockCols + 15, 2*blockDepth + 3},
	}
	for m := 1; m <= 2*tileRows+1; m++ {
		for n := 1; n <= 2*tileCols+1; n++ {
			shapes = append(shapes, [3]int{m, n, 1 + rng.IntN(9)})
		}
	}
	for _, s := range shapes {
		m, n, k := s[0], s[1], s[2]
		a, b := random(rng, m*k), random(rng, k*n)
		for _, workers := range []int{1, 2, 7} {
			// Stale values in c must not reach the result, and the values
			// behind it must stay.
			c := make([]float32, m*n+tileCols)
			for i := range c {
				c[i] = 1e9
			}
			mul(c[:m*n], a, b, m, n, k, workers)
			checkProduct(t, c, a, b, m, n, k)
			for i, v := range c[m*n:] {
				if v != 1e9 {
					t.Fatalf("%dx%dx%d: value %d behind the result was overwritten", m, n, k, i)
				}
			}
		}
	}
}

func TestMulOfNothingIsZero(t *testing.T) {
	c := []float32{1, 2, 3, 4, 5, 6}
	Mul(c, nil, nil, 2, 3, 0)
	for i, v := range c {
		if v != 0 {
			t.Errorf("c[%d] = %v, want 0", i, v)
		}
	}
	Mul(nil, nil, nil, 0, 0, 0)
	Mul(nil, nil, make([]float32, 6), 0, 3, 2)
}

// The division over goroutines must not change a single bit, or detections
// would depend on the number of cores.
func TestMulDoesNotDependOnTheNumberOfWorkers(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for _, s := range [][3]int{{64, 1601, 300}, {1601, 64, 300}} {
		m, n, k := s[0], s[1], s[2]
		a, b := random(rng, m*k), random(rng, k*n)
		one, many := make([]float32, m*n), make([]float32, m*n)
		mul(one, a, b, m, n, k, 1)
		mul(many, a, b, m, n, k, 8)
		for i := range one {
			if one[i] != many[i] {
				t.Fatalf("%v: value %d is %v with 1 worker, %v with 8", s, i, one[i], many[i])
			}
		}
	}
}

func TestMulPropagatesNaNAndInfinity(t *testing.T) {
	nan, inf := float32(math.NaN()), float32(math.Inf(1))
	c := make([]float32, 4)
	Mul(c, []float32{nan, 0, 0, inf}, []float32{1, 1, 1, 1}, 2, 2, 2)
	if c[0] == c[0] || c[1] == c[1] || c[2] != inf || c[3] != inf {
		t.Errorf("c = %v, want [NaN NaN +Inf +Inf]", c)
	}
}

// The plain Go kernel serves processors no test machine has, so it is checked
// against the definition directly.
func TestKernelGoMatchesTheDefinition(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	const depth, stride = 37, tileCols + 3
	a, b := random(rng, tileRows*depth), random(rng, tileCols*depth)
	c := make([]float32, tileRows*stride)
	want := make([]float32, tileRows*stride)
	for i := range c {
		c[i] = float32(i)
		want[i] = float32(i)
	}
	kernelGo(depth, a, b, c, stride)
	for r := range tileRows {
		for x := range tileCols {
			for p := range depth {
				want[r*stride+x] += a[p*tileRows+r] * b[p*tileCols+x]
			}
		}
	}
	for i := range c {
		if math.Abs(float64(c[i]-want[i])) > 1e-4 {
			t.Fatalf("c[%d] = %v, want %v", i, c[i], want[i])
		}
	}
}

// The shapes are convolutions of the detection models: channels out x
// positions x inputs per position.
func BenchmarkMul(b *testing.B) {
	rng := rand.New(rand.NewPCG(7, 8))
	for _, s := range [][3]int{{32, 25600, 144}, {64, 1600, 576}, {128, 400, 1152}, {300, 256, 256}} {
		m, n, k := s[0], s[1], s[2]
		x, y, z := random(rng, m*k), random(rng, k*n), make([]float32, m*n)
		for _, workers := range []int{1, 4} {
			b.Run(fmt.Sprintf("%dx%dx%d/workers=%d", m, n, k, workers), func(b *testing.B) {
				for b.Loop() {
					mul(z, x, y, m, n, k, workers)
				}
				b.ReportMetric(float64(m*n*k)*float64(b.N)/b.Elapsed().Seconds()/1e9, "GMAC/s")
			})
		}
	}
}
