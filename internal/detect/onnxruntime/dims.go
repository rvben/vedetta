package onnxruntime

// mergeDims joins neighbouring dimensions that every operand steps through as
// one longer run, and drops dimensions of size 1. strides holds one entry per
// dimension for each operand. The result always has at least one dimension.
func mergeDims(shape []int64, strides ...[]int) ([]int, [][]int) {
	dims := make([]int, 0, len(shape)+1)
	merged := make([][]int, len(strides))
	for i := range merged {
		merged[i] = make([]int, 0, len(shape)+1)
	}

	for d, size := range shape {
		if size == 1 {
			continue
		}
		last := len(dims) - 1
		joins := last >= 0
		for i := range strides {
			joins = joins && merged[i][last] == strides[i][d]*int(size)
		}
		if joins {
			dims[last] *= int(size)
			for i := range strides {
				merged[i][last] = strides[i][d]
			}
			continue
		}
		dims = append(dims, int(size))
		for i := range strides {
			merged[i] = append(merged[i], strides[i][d])
		}
	}

	if len(dims) == 0 {
		dims = append(dims, 1)
		for i := range merged {
			merged[i] = append(merged[i], 0)
		}
	}
	return dims, merged
}

// rowWalk steps through the outer dimensions of a tensor operation, keeping the
// position every operand's current row starts at.
type rowWalk struct {
	dims    []int
	strides [][]int
	coords  []int
	pos     []int
}

func newRowWalk(dims []int, strides ...[]int) *rowWalk {
	return &rowWalk{dims: dims, strides: strides, coords: make([]int, len(dims)), pos: make([]int, len(strides))}
}

func (w *rowWalk) next() {
	for d := len(w.dims) - 1; d >= 0; d-- {
		w.coords[d]++
		for i := range w.pos {
			w.pos[i] += w.strides[i][d]
		}
		if w.coords[d] < w.dims[d] {
			return
		}
		for i := range w.pos {
			w.pos[i] -= w.strides[i][d] * w.dims[d]
		}
		w.coords[d] = 0
	}
}
