// Package gemm multiplies float32 matrices without cgo.
//
// The product is computed in tiles of tileRows x tileCols by a kernel written
// for the processor: AVX2 with FMA or else SSE on amd64, NEON on arm64, plain
// Go elsewhere. The kernels are in a package of their own because Go assembly
// cannot be part of a package that uses cgo.
package gemm

import (
	"runtime"
	"sync"
	"sync/atomic"
)

const (
	// tileRows and tileCols are the part of the result a kernel computes at
	// once. The tile, one row of B and the values of A in use fit in the
	// vector registers of AVX2 (all 16) and NEON (29 of 32).
	tileRows = 6
	tileCols = 16

	// One packed strip of B (blockDepth x tileCols) stays in the level 1
	// cache, one packed block of A (blockRows x blockDepth) and one of B
	// (blockDepth x blockCols) in the level 2 cache.
	blockDepth = 256
	blockRows  = 96
	blockCols  = 256

	// maxWorkers bounds the goroutines of one multiplication, so that a
	// detection does not claim every core of a large machine.
	maxWorkers = 8

	// minWork is the number of multiplications below which starting another
	// goroutine costs more than it saves.
	minWork = 1 << 17
)

type scratch struct {
	a    [blockRows * blockDepth]float32
	b    [blockDepth * blockCols]float32
	edge [tileRows * tileCols]float32
}

var scratchPool = sync.Pool{New: func() any { return new(scratch) }}

// Mul stores A x B in c, where A is m x k, B is k x n and c is m x n, all in
// row-major order. c must not overlap a or b.
func Mul(c, a, b []float32, m, n, k int) {
	mul(c, a, b, m, n, k, min(runtime.GOMAXPROCS(0), maxWorkers))
}

func mul(c, a, b []float32, m, n, k, workers int) {
	c = c[:m*n]
	clear(c)
	if m == 0 || n == 0 || k == 0 {
		return
	}
	a, b = a[:m*k], b[:k*n]

	// The longer side of the result is divided, in whole tiles.
	size, tile := n, tileCols
	if m > n {
		size, tile = m, tileRows
	}
	tiles := (size + tile - 1) / tile
	workers = min(workers, tiles, m*n*k/minWork)
	if workers <= 1 {
		s := scratchPool.Get().(*scratch)
		s.mulRange(c, a, b, n, k, 0, m, 0, n)
		scratchPool.Put(s)
		return
	}

	// Several parts per worker let the others take over from one whose core is
	// busy with something else. Every part packs its own copy of the matrix on
	// the undivided side, which only pays off in parts of a block or more.
	parts := min(workers*4, max(workers, size/blockCols))
	var next atomic.Int64
	work := func() {
		s := scratchPool.Get().(*scratch)
		defer scratchPool.Put(s)
		for {
			part := int(next.Add(1)) - 1
			if part >= parts {
				return
			}
			from := tiles * part / parts * tile
			to := min(tiles*(part+1)/parts*tile, size)
			if m > n {
				s.mulRange(c, a, b, n, k, from, to, 0, n)
			} else {
				s.mulRange(c, a, b, n, k, 0, m, from, to)
			}
		}
	}
	var wg sync.WaitGroup
	for range workers - 1 {
		wg.Go(work)
	}
	work()
	wg.Wait()
}

// mulRange adds rows i0 to i1 and columns j0 to j1 of A x B to c.
func (s *scratch) mulRange(c, a, b []float32, n, k, i0, i1, j0, j1 int) {
	for jj := j0; jj < j1; jj += blockCols {
		cols := min(blockCols, j1-jj)
		for pp := 0; pp < k; pp += blockDepth {
			depth := min(blockDepth, k-pp)
			packB(s.b[:], b[pp*n+jj:], n, depth, cols)
			for ii := i0; ii < i1; ii += blockRows {
				rows := min(blockRows, i1-ii)
				packA(s.a[:], a[ii*k+pp:], k, rows, depth)
				s.mulBlock(c[ii*n+jj:], n, rows, cols, depth)
			}
		}
	}
}

// mulBlock adds the product of the packed blocks to c, whose rows are stride
// apart.
func (s *scratch) mulBlock(c []float32, stride, rows, cols, depth int) {
	for j := 0; j < cols; j += tileCols {
		b := s.b[j*depth:][:tileCols*depth]
		width := min(tileCols, cols-j)
		for i := 0; i < rows; i += tileRows {
			a := s.a[i*depth:][:tileRows*depth]
			height := min(tileRows, rows-i)
			if width == tileCols && height == tileRows {
				// The kernel writes up to the end of this slice.
				tile := c[i*stride+j:][:(tileRows-1)*stride+tileCols]
				kernel(depth, &a[0], &b[0], &tile[0], stride)
				continue
			}
			clear(s.edge[:])
			kernel(depth, &a[0], &b[0], &s.edge[0], tileCols)
			for r := range height {
				row := c[(i+r)*stride+j:][:width]
				for x, v := range s.edge[r*tileCols:][:width] {
					row[x] += v
				}
			}
		}
	}
}

// packA copies a rows x depth block in strips of tileRows rows, each strip
// column by column. Rows missing from the last strip become zero.
func packA(dst, src []float32, stride, rows, depth int) {
	for i := 0; i < rows; i += tileRows {
		strip := dst[i*depth:][:tileRows*depth]
		for r := range tileRows {
			if i+r >= rows {
				for p := range depth {
					strip[p*tileRows+r] = 0
				}
				continue
			}
			for p, v := range src[(i+r)*stride:][:depth] {
				strip[p*tileRows+r] = v
			}
		}
	}
}

// packB copies a depth x cols block in strips of tileCols columns, each strip
// row by row. Columns missing from the last strip become zero.
func packB(dst, src []float32, stride, depth, cols int) {
	for p := range depth {
		row := src[p*stride:][:cols]
		for j := 0; j < cols; j += tileCols {
			out := dst[j*depth+p*tileCols:][:tileCols]
			clear(out[copy(out, row[j:]):])
		}
	}
}

// kernelGo adds the product of a packed strip of A and one of B to the tile of
// tileRows x tileCols at c, whose rows are stride apart.
func kernelGo(depth int, a, b, c []float32, stride int) {
	for r := range tileRows {
		row := (*[tileCols]float32)(c[r*stride:])
		for p := range depth {
			v := a[p*tileRows+r]
			for x, w := range (*[tileCols]float32)(b[p*tileCols:]) {
				row[x] += v * w
			}
		}
	}
}
