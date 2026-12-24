package onnxruntime

import "fmt"

func init() {
	Register("Add", opAdd)
	Register("Sub", opSub)
	Register("Mul", opMul)
	Register("Div", opDiv)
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

func opAdd(inputs []*Tensor, _ *Attributes) ([]*Tensor, error) {
	if len(inputs) < 2 {
		return nil, fmt.Errorf("binary op requires 2 inputs, got %d", len(inputs))
	}
	a, b := inputs[0], inputs[1]

	// Fast path: same shape
	if shapesEqual(a.Shape, b.Shape) {
		out := newTensorUninit(a.Shape)
		for i := range out.Data {
			out.Data[i] = a.Data[i] + b.Data[i]
		}
		return []*Tensor{out}, nil
	}

	// Fast path: scalar broadcast
	if isScalarBroadcast(a, b) {
		bv := b.Data[0]
		out := newTensorUninit(a.Shape)
		for i := range out.Data {
			out.Data[i] = a.Data[i] + bv
		}
		return []*Tensor{out}, nil
	}

	// Fast path: per-channel broadcast [N,C,H,W] + [C,1,1]
	if spatialSize, channels, ok := isPerChannelBroadcast(a.Shape, b.Shape); ok {
		out := newTensorUninit(a.Shape)
		n := int(a.Shape[0])
		idx := 0
		for ni := 0; ni < n; ni++ {
			for c := 0; c < channels; c++ {
				bv := b.Data[c]
				for s := 0; s < spatialSize; s++ {
					out.Data[idx] = a.Data[idx] + bv
					idx++
				}
			}
		}
		return []*Tensor{out}, nil
	}

	return binaryOpSlow(a, b, func(x, y float32) float32 { return x + y })
}

func opSub(inputs []*Tensor, _ *Attributes) ([]*Tensor, error) {
	if len(inputs) < 2 {
		return nil, fmt.Errorf("binary op requires 2 inputs, got %d", len(inputs))
	}
	a, b := inputs[0], inputs[1]

	if shapesEqual(a.Shape, b.Shape) {
		out := newTensorUninit(a.Shape)
		for i := range out.Data {
			out.Data[i] = a.Data[i] - b.Data[i]
		}
		return []*Tensor{out}, nil
	}

	return binaryOpSlow(a, b, func(x, y float32) float32 { return x - y })
}

func opMul(inputs []*Tensor, _ *Attributes) ([]*Tensor, error) {
	if len(inputs) < 2 {
		return nil, fmt.Errorf("binary op requires 2 inputs, got %d", len(inputs))
	}
	a, b := inputs[0], inputs[1]

	if shapesEqual(a.Shape, b.Shape) {
		out := newTensorUninit(a.Shape)
		for i := range out.Data {
			out.Data[i] = a.Data[i] * b.Data[i]
		}
		return []*Tensor{out}, nil
	}

	if isScalarBroadcast(a, b) {
		bv := b.Data[0]
		out := newTensorUninit(a.Shape)
		for i := range out.Data {
			out.Data[i] = a.Data[i] * bv
		}
		return []*Tensor{out}, nil
	}

	if spatialSize, channels, ok := isPerChannelBroadcast(a.Shape, b.Shape); ok {
		out := newTensorUninit(a.Shape)
		n := int(a.Shape[0])
		idx := 0
		for ni := 0; ni < n; ni++ {
			for c := 0; c < channels; c++ {
				bv := b.Data[c]
				for s := 0; s < spatialSize; s++ {
					out.Data[idx] = a.Data[idx] * bv
					idx++
				}
			}
		}
		return []*Tensor{out}, nil
	}

	return binaryOpSlow(a, b, func(x, y float32) float32 { return x * y })
}

func opDiv(inputs []*Tensor, _ *Attributes) ([]*Tensor, error) {
	if len(inputs) < 2 {
		return nil, fmt.Errorf("binary op requires 2 inputs, got %d", len(inputs))
	}
	a, b := inputs[0], inputs[1]

	if shapesEqual(a.Shape, b.Shape) {
		out := newTensorUninit(a.Shape)
		for i := range out.Data {
			out.Data[i] = a.Data[i] / b.Data[i]
		}
		return []*Tensor{out}, nil
	}

	return binaryOpSlow(a, b, func(x, y float32) float32 { return x / y })
}

// binaryOpSlow broadcasts a and b against each other for any pair of
// compatible shapes, stepping through both with precomputed strides.
func binaryOpSlow(a, b *Tensor, op func(x, y float32) float32) ([]*Tensor, error) {
	outShape, err := broadcastShapes(a.Shape, b.Shape)
	if err != nil {
		return nil, err
	}

	out := newTensorUninit(outShape)
	if len(out.Data) == 0 {
		return []*Tensor{out}, nil
	}
	last := len(outShape) - 1
	if last < 0 {
		out.Data[0] = op(a.Data[0], b.Data[0])
		return []*Tensor{out}, nil
	}

	aStrides := broadcastStrides(a, len(outShape))
	bStrides := broadcastStrides(b, len(outShape))
	inner := int(outShape[last])
	aStep, bStep := aStrides[last], bStrides[last]
	coords := make([]int, last)
	aBase, bBase := 0, 0

	for start := 0; start < len(out.Data); start += inner {
		row := out.Data[start : start+inner]
		ai, bi := aBase, bBase
		for i := range row {
			row[i] = op(a.Data[ai], b.Data[bi])
			ai += aStep
			bi += bStep
		}
		for d := last - 1; d >= 0; d-- {
			coords[d]++
			aBase += aStrides[d]
			bBase += bStrides[d]
			if coords[d] < int(outShape[d]) {
				break
			}
			aBase -= aStrides[d] * coords[d]
			bBase -= bStrides[d] * coords[d]
			coords[d] = 0
		}
	}

	return []*Tensor{out}, nil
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
