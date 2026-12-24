package onnxruntime

import "fmt"

func init() {
	Register("Add", binaryOp(addRows))
	Register("Sub", binaryOp(subRows))
	Register("Mul", binaryOp(mulRows))
	Register("Div", binaryOp(divRows))
	Register("MatMul", opMatMul)
	Register("Gemm", opGemm)
}

// shapesEqual returns true if two shapes are identical.
func shapesEqual(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// isPerChannelBroadcast detects [N,C,H,W] op [C,1,1] or [1,C,1,1] patterns
// common in neural networks (bias add, batch norm scale).
// Returns (channelStride, channels, true) if the pattern matches.
func isPerChannelBroadcast(big, small []int64) (int, int, bool) {
	if len(big) != 4 {
		return 0, 0, false
	}
	// small must be [C,1,1] or [1,C,1,1]
	var c int64
	switch len(small) {
	case 3:
		if small[1] != 1 || small[2] != 1 {
			return 0, 0, false
		}
		c = small[0]
	case 4:
		if small[0] != 1 || small[2] != 1 || small[3] != 1 {
			return 0, 0, false
		}
		c = small[1]
	default:
		return 0, 0, false
	}
	if c != big[1] {
		return 0, 0, false
	}
	return int(big[2] * big[3]), int(c), true
}

// isScalarBroadcast reports whether b is one value applied to every element of
// a without changing its shape. A one-element b of higher rank than a adds
// leading dimensions to the result.
func isScalarBroadcast(a, b *Tensor) bool {
	return len(b.Data) == 1 && len(b.Shape) <= len(a.Shape)
}

// rowOp applies a binary operator along one run of elements. Broadcasting
// leaves three cases: both operands advance, or one of them stays on a single
// value. Each has its own loop so the operator compiles into it.
type rowOp struct {
	both func(dst, x, y []float32)
	fixY func(dst, x []float32, y float32)
	fixX func(dst []float32, x float32, y []float32)
}

var (
	addRows = rowOp{
		both: func(dst, x, y []float32) {
			x, y = x[:len(dst)], y[:len(dst)]
			for i := range dst {
				dst[i] = x[i] + y[i]
			}
		},
		fixY: func(dst, x []float32, y float32) {
			x = x[:len(dst)]
			for i := range dst {
				dst[i] = x[i] + y
			}
		},
		fixX: func(dst []float32, x float32, y []float32) {
			y = y[:len(dst)]
			for i := range dst {
				dst[i] = x + y[i]
			}
		},
	}
	subRows = rowOp{
		both: func(dst, x, y []float32) {
			x, y = x[:len(dst)], y[:len(dst)]
			for i := range dst {
				dst[i] = x[i] - y[i]
			}
		},
		fixY: func(dst, x []float32, y float32) {
			x = x[:len(dst)]
			for i := range dst {
				dst[i] = x[i] - y
			}
		},
		fixX: func(dst []float32, x float32, y []float32) {
			y = y[:len(dst)]
			for i := range dst {
				dst[i] = x - y[i]
			}
		},
	}
	mulRows = rowOp{
		both: func(dst, x, y []float32) {
			x, y = x[:len(dst)], y[:len(dst)]
			for i := range dst {
				dst[i] = x[i] * y[i]
			}
		},
		fixY: func(dst, x []float32, y float32) {
			x = x[:len(dst)]
			for i := range dst {
				dst[i] = x[i] * y
			}
		},
		fixX: func(dst []float32, x float32, y []float32) {
			y = y[:len(dst)]
			for i := range dst {
				dst[i] = x * y[i]
			}
		},
	}
	divRows = rowOp{
		both: func(dst, x, y []float32) {
			x, y = x[:len(dst)], y[:len(dst)]
			for i := range dst {
				dst[i] = x[i] / y[i]
			}
		},
		fixY: func(dst, x []float32, y float32) {
			x = x[:len(dst)]
			for i := range dst {
				dst[i] = x[i] / y
			}
		},
		fixX: func(dst []float32, x float32, y []float32) {
			y = y[:len(dst)]
			for i := range dst {
				dst[i] = x / y[i]
			}
		},
	}
)

// rowsOf applies op element by element, for operators too rare or too
// expensive to need loops of their own.
func rowsOf(op func(x, y float32) float32) rowOp {
	return rowOp{
		both: func(dst, x, y []float32) {
			for i := range dst {
				dst[i] = op(x[i], y[i])
			}
		},
		fixY: func(dst, x []float32, y float32) {
			for i := range dst {
				dst[i] = op(x[i], y)
			}
		},
		fixX: func(dst []float32, x float32, y []float32) {
			for i := range dst {
				dst[i] = op(x, y[i])
			}
		},
	}
}

func binaryOp(rows rowOp) OpFunc {
	return func(inputs []*Tensor, _ *Attributes) ([]*Tensor, error) {
		if len(inputs) < 2 {
			return nil, fmt.Errorf("binary op requires 2 inputs, got %d", len(inputs))
		}
		out, err := broadcastRows(inputs[0], inputs[1], rows)
		if err != nil {
			return nil, err
		}
		return []*Tensor{out}, nil
	}
}

// broadcastRows combines a and b, broadcast against each other, in runs as
// long as their shapes allow.
func broadcastRows(a, b *Tensor, rows rowOp) (*Tensor, error) {
	outShape, err := broadcastShapes(a.Shape, b.Shape)
	if err != nil {
		return nil, err
	}
	out := newTensorUninit(outShape)
	if len(out.Data) == 0 {
		return out, nil
	}

	dims, strides := mergeDims(outShape, broadcastStrides(a, len(outShape)), broadcastStrides(b, len(outShape)))
	last := len(dims) - 1
	inner := dims[last]
	aFixed, bFixed := strides[0][last] == 0, strides[1][last] == 0

	walk := newRowWalk(dims[:last], strides[0][:last], strides[1][:last])
	for start := 0; start < len(out.Data); start += inner {
		dst := out.Data[start : start+inner]
		x, y := a.Data[walk.pos[0]:], b.Data[walk.pos[1]:]
		switch {
		case bFixed:
			rows.fixY(dst, x, y[0])
		case aFixed:
			rows.fixX(dst, x[0], y)
		default:
			rows.both(dst, x, y)
		}
		walk.next()
	}
	return out, nil
}

// broadcastStrides returns t's strides aligned to an output of the given rank,
// with 0 for the dimensions t repeats along.
func broadcastStrides(t *Tensor, rank int) []int {
	strides := make([]int, rank)
	offset := rank - len(t.Shape)
	step := 1
	for d := len(t.Shape) - 1; d >= 0; d-- {
		if t.Shape[d] != 1 {
			strides[offset+d] = step
			step *= int(t.Shape[d])
		}
	}
	return strides
}

// transposeMatrix2D returns a new row-major matrix with rows and columns swapped.
// src is (rows x cols), result is (cols x rows). Uses pooled buffer.
func transposeMatrix2D(src []float32, rows, cols int) []float32 {
	dst := getGemmBuffer(rows * cols)
	for i := range rows {
		for j := range cols {
			dst[j*rows+i] = src[i*cols+j]
		}
	}
	return dst
}

func opGemm(inputs []*Tensor, attrs *Attributes) ([]*Tensor, error) {
	if len(inputs) < 2 {
		return nil, fmt.Errorf("gemm requires at least 2 inputs, got %d", len(inputs))
	}
	a, b := inputs[0], inputs[1]

	if len(a.Shape) != 2 || len(b.Shape) != 2 {
		return nil, fmt.Errorf("gemm requires 2D inputs, got %dD and %dD", len(a.Shape), len(b.Shape))
	}

	alpha := attrs.GetFloat("alpha", 1.0)
	beta := attrs.GetFloat("beta", 1.0)
	transA := attrs.GetInt("transA", 0) != 0
	transB := attrs.GetInt("transB", 0) != 0

	// Determine M, K from A (possibly transposed)
	aRows, aCols := int(a.Shape[0]), int(a.Shape[1])
	var m, k int
	if transA {
		m, k = aCols, aRows
	} else {
		m, k = aRows, aCols
	}

	// Determine K2, N from B (possibly transposed)
	bRows, bCols := int(b.Shape[0]), int(b.Shape[1])
	var k2, n int
	if transB {
		k2, n = bCols, bRows
	} else {
		k2, n = bRows, bCols
	}

	if k != k2 {
		return nil, fmt.Errorf("gemm: inner dimensions mismatch %d vs %d", k, k2)
	}

	// Prepare row-major A' and B' for Sgemm (which computes C = A' * B')
	aData := a.Data
	if transA {
		aData = transposeMatrix2D(a.Data, aRows, aCols)
	}
	bData := b.Data
	if transB {
		bData = transposeMatrix2D(b.Data, bRows, bCols)
	}

	// C = A' * B' via Sgemm
	result := Sgemm(aData, bData, m, n, k)

	// Return transpose buffers to pool
	if transA {
		putGemmBuffer(aData)
	}
	if transB {
		putGemmBuffer(bData)
	}

	// Apply alpha if not 1.0
	if alpha != 1.0 {
		for i := range result {
			result[i] *= alpha
		}
	}

	// Add beta * C (bias) if provided
	if len(inputs) > 2 && inputs[2] != nil && beta != 0 {
		c := inputs[2]
		if len(c.Shape) == 1 && c.Shape[0] == int64(n) {
			// 1D bias broadcast: add to each row
			for i := range m {
				for j := range n {
					result[i*n+j] += beta * c.Data[j]
				}
			}
		} else if len(c.Shape) == 2 && c.Shape[0] == int64(m) && c.Shape[1] == int64(n) {
			// 2D bias: element-wise add
			for i := range result {
				result[i] += beta * c.Data[i]
			}
		} else if len(c.Shape) == 0 || len(c.Data) == 1 {
			// Scalar bias
			bv := beta * c.Data[0]
			for i := range result {
				result[i] += bv
			}
		} else {
			putGemmBuffer(result)
			return nil, fmt.Errorf("gemm: unsupported bias shape %v for output [%d, %d]", c.Shape, m, n)
		}
	}

	// Copy result into properly-pooled tensor and return Sgemm buffer
	outShape := []int64{int64(m), int64(n)}
	out := NewTensor(outShape, nil)
	copy(out.Data, result)
	putGemmBuffer(result)
	return []*Tensor{out}, nil
}

func opMatMul(inputs []*Tensor, _ *Attributes) ([]*Tensor, error) {
	if len(inputs) < 2 {
		return nil, fmt.Errorf("matMul requires 2 inputs, got %d", len(inputs))
	}
	a, b := inputs[0], inputs[1]

	if a.Dims() < 2 || b.Dims() < 2 {
		return nil, fmt.Errorf("matMul requires at least 2D inputs, got %dD and %dD", a.Dims(), b.Dims())
	}

	aShape := a.Shape
	bShape := b.Shape

	m := int(aShape[len(aShape)-2])
	k := int(aShape[len(aShape)-1])
	n := int(bShape[len(bShape)-1])

	if int(bShape[len(bShape)-2]) != k {
		return nil, fmt.Errorf("matMul: inner dimensions mismatch %d vs %d", k, bShape[len(bShape)-2])
	}

	// Compute batch dimensions
	aBatch := aShape[:len(aShape)-2]
	bBatch := bShape[:len(bShape)-2]

	batchShape, err := broadcastShapes(aBatch, bBatch)
	if err != nil {
		return nil, fmt.Errorf("matMul: %w", err)
	}

	batchSize := int(tensorSize(batchShape))
	aMatSize := m * k
	bMatSize := k * n
	outMatSize := m * n

	outShape := make([]int64, len(batchShape)+2)
	copy(outShape, batchShape)
	outShape[len(batchShape)] = int64(m)
	outShape[len(batchShape)+1] = int64(n)

	out := newTensorUninit(outShape)

	for batch := range batchSize {
		ai := int(broadcastIndex(int64(batch), batchShape, aBatch)) * aMatSize
		bi := int(broadcastIndex(int64(batch), batchShape, bBatch)) * bMatSize
		oi := batch * outMatSize

		SgemmInto(a.Data[ai:ai+aMatSize], b.Data[bi:bi+bMatSize], out.Data[oi:oi+outMatSize], m, n, k)
	}

	return []*Tensor{out}, nil
}
