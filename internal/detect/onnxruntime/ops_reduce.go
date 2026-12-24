package onnxruntime

import (
	"fmt"
	"math"
)

func init() {
	Register("ReduceMean", opReduceMean)
	Register("ReduceSum", opReduceSum)
	Register("ReduceMax", opReduceMax)
}

func opReduceMean(inputs []*Tensor, attrs *Attributes) ([]*Tensor, error) {
	out, count, err := reduce(inputs, attrs, 0, sumFold)
	if err != nil {
		return nil, fmt.Errorf("reducemean: %w", err)
	}
	if count > 0 {
		for i := range out.Data {
			out.Data[i] /= float32(count)
		}
	}
	return []*Tensor{out}, nil
}

func opReduceSum(inputs []*Tensor, attrs *Attributes) ([]*Tensor, error) {
	out, _, err := reduce(inputs, attrs, 0, sumFold)
	if err != nil {
		return nil, fmt.Errorf("reducesum: %w", err)
	}
	return []*Tensor{out}, nil
}

func opReduceMax(inputs []*Tensor, attrs *Attributes) ([]*Tensor, error) {
	out, _, err := reduce(inputs, attrs, float32(math.Inf(-1)), maxFold)
	if err != nil {
		return nil, fmt.Errorf("reducemax: %w", err)
	}
	return []*Tensor{out}, nil
}

// rowFold accumulates one run of input elements: into a single value when the
// run is reduced, or element by element into dst when it is kept.
type rowFold struct {
	into func(acc float32, row []float32) float32
	each func(dst, row []float32)
}

var (
	sumFold = rowFold{
		into: func(acc float32, row []float32) float32 {
			for _, v := range row {
				acc += v
			}
			return acc
		},
		each: func(dst, row []float32) {
			row = row[:len(dst)]
			for i := range dst {
				dst[i] += row[i]
			}
		},
	}
	maxFold = rowFold{
		into: func(acc float32, row []float32) float32 {
			for _, v := range row {
				acc = max(acc, v)
			}
			return acc
		},
		each: func(dst, row []float32) {
			row = row[:len(dst)]
			for i := range dst {
				dst[i] = max(dst[i], row[i])
			}
		},
	}
)

// reduce folds the reduced dimensions of the first input into one value each,
// starting from initial. It also returns how many input elements went into
// every output element.
func reduce(inputs []*Tensor, attrs *Attributes, initial float32, fold rowFold) (*Tensor, int, error) {
	if len(inputs) < 1 || inputs[0] == nil {
		return nil, 0, fmt.Errorf("need at least 1 input")
	}
	data := inputs[0]
	ndim := len(data.Shape)

	reduced, err := reducedDims(inputs, attrs, ndim)
	if err != nil {
		return nil, 0, err
	}

	keepdims := attrs.GetInt("keepdims", 1) != 0
	outShape := make([]int64, 0, ndim)
	count := 1
	for d, dim := range data.Shape {
		switch {
		case !reduced[d]:
			outShape = append(outShape, dim)
		case keepdims:
			outShape = append(outShape, 1)
			count *= int(dim)
		default:
			count *= int(dim)
		}
	}
	out := newTensorUninit(outShape)
	out.Fill(initial)
	if len(data.Data) == 0 {
		return out, count, nil
	}
	outStrides := make([]int, ndim)
	step := 1
	for d := ndim - 1; d >= 0; d-- {
		if !reduced[d] {
			outStrides[d] = step
			step *= int(data.Shape[d])
		}
	}

	inStrides := make([]int, ndim)
	step = 1
	for d := ndim - 1; d >= 0; d-- {
		inStrides[d] = step
		step *= int(data.Shape[d])
	}

	// A kept dimension never joins a reduced one: only one of them moves
	// through the output.
	dims, strides := mergeDims(data.Shape, inStrides, outStrides)
	last := len(dims) - 1
	inner := dims[last]
	kept := strides[1][last] != 0
	walk := newRowWalk(dims[:last], strides[1][:last])
	for start := 0; start < len(data.Data); start += inner {
		row := data.Data[start : start+inner]
		base := walk.pos[0]
		if kept {
			fold.each(out.Data[base:base+inner], row)
		} else {
			out.Data[base] = fold.into(out.Data[base], row)
		}
		walk.next()
	}
	return out, count, nil
}

// reducedDims marks the dimensions a reduction folds. The axes are the second
// input in newer opsets and an attribute in older ones; without any, every
// dimension is reduced unless noop_with_empty_axes says none is.
func reducedDims(inputs []*Tensor, attrs *Attributes, ndim int) ([]bool, error) {
	axes := attrs.GetIntList("axes")
	if len(inputs) > 1 && inputs[1] != nil && len(inputs[1].Data) > 0 {
		axes = toInt64Slice(inputs[1].Data)
	}

	reduced := make([]bool, ndim)
	if len(axes) == 0 {
		all := attrs.GetInt("noop_with_empty_axes", 0) == 0
		for d := range reduced {
			reduced[d] = all
		}
		return reduced, nil
	}
	for _, axis := range axes {
		if axis < 0 {
			axis += int64(ndim)
		}
		if axis < 0 || axis >= int64(ndim) {
			return nil, fmt.Errorf("axis out of range for %d dims", ndim)
		}
		reduced[axis] = true
	}
	return reduced, nil
}
