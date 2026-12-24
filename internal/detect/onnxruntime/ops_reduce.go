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
	out, count, err := reduce(inputs, attrs, 0, func(acc, v float32) float32 { return acc + v })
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
	out, _, err := reduce(inputs, attrs, 0, func(acc, v float32) float32 { return acc + v })
	if err != nil {
		return nil, fmt.Errorf("reducesum: %w", err)
	}
	return []*Tensor{out}, nil
}

func opReduceMax(inputs []*Tensor, attrs *Attributes) ([]*Tensor, error) {
	out, _, err := reduce(inputs, attrs, float32(math.Inf(-1)), func(acc, v float32) float32 { return max(acc, v) })
	if err != nil {
		return nil, fmt.Errorf("reducemax: %w", err)
	}
	return []*Tensor{out}, nil
}

// reduce folds the reduced dimensions of the first input into one value each,
// starting from initial. It also returns how many input elements went into
// every output element.
func reduce(inputs []*Tensor, attrs *Attributes, initial float32, fold func(acc, v float32) float32) (*Tensor, int, error) {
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
	if ndim == 0 {
		out.Data[0] = fold(initial, data.Data[0])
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

	last := ndim - 1
	inner := int(data.Shape[last])
	coords := make([]int, last)
	base := 0
	for start := 0; start < len(data.Data); start += inner {
		row := data.Data[start : start+inner]
		if reduced[last] {
			acc := out.Data[base]
			for _, v := range row {
				acc = fold(acc, v)
			}
			out.Data[base] = acc
		} else {
			dst := out.Data[base : base+inner]
			for i, v := range row {
				dst[i] = fold(dst[i], v)
			}
		}
		for d := last - 1; d >= 0; d-- {
			coords[d]++
			base += outStrides[d]
			if coords[d] < int(data.Shape[d]) {
				break
			}
			base -= outStrides[d] * coords[d]
			coords[d] = 0
		}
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
