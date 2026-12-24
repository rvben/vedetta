package onnxruntime

import (
	"fmt"
	"math"
)

func init() {
	Register("LayerNormalization", opLayerNormalization)
}

// opLayerNormalization normalizes every slice from axis onward to zero mean
// and unit variance, then applies the scale and optional bias, which broadcast
// to the input.
func opLayerNormalization(inputs []*Tensor, attrs *Attributes) ([]*Tensor, error) {
	if len(inputs) < 2 || inputs[0] == nil || inputs[1] == nil {
		return nil, fmt.Errorf("layernormalization: need at least 2 inputs")
	}
	x, scale := inputs[0], inputs[1]
	ndim := len(x.Shape)
	axis := int(attrs.GetInt("axis", -1))
	if axis < 0 {
		axis += ndim
	}
	if axis < 0 || axis >= ndim {
		return nil, fmt.Errorf("layernormalization: axis out of range for %d dims", ndim)
	}
	size := int(tensorSize(x.Shape[axis:]))
	var bias *Tensor
	if len(inputs) > 2 {
		bias = inputs[2]
	}
	// One scale and bias per element of a slice is what models normally carry,
	// and is applied along with the normalization.
	perElement := shapesEqual(scale.Shape, x.Shape[axis:]) && (bias == nil || shapesEqual(bias.Shape, scale.Shape))
	epsilon := float64(attrs.GetFloat("epsilon", 1e-5))

	out := newTensorUninit(x.Shape)
	for start := 0; start < len(x.Data); start += size {
		src := x.Data[start : start+size]
		dst := out.Data[start : start+size]

		// The sums are kept in float64: an activation far from zero loses the
		// variance to rounding in float32.
		sum := 0.0
		for _, v := range src {
			sum += float64(v)
		}
		mean := sum / float64(size)
		sumSquares := 0.0
		for _, v := range src {
			d := float64(v) - mean
			sumSquares += d * d
		}
		inv := float32(1 / math.Sqrt(sumSquares/float64(size)+epsilon))
		center := float32(mean)

		if !perElement {
			for i, v := range src {
				dst[i] = (v - center) * inv
			}
			continue
		}
		for i, v := range src {
			dst[i] = (v - center) * inv * scale.Data[i]
		}
		if bias != nil {
			for i, b := range bias.Data {
				dst[i] += b
			}
		}
	}
	if perElement {
		return []*Tensor{out}, nil
	}

	result, err := binaryOpSlow(out, scale, func(v, s float32) float32 { return v * s })
	if err == nil && bias != nil {
		result, err = binaryOpSlow(result[0], bias, func(v, b float32) float32 { return v + b })
	}
	if err != nil {
		return nil, fmt.Errorf("layernormalization: %w", err)
	}
	if !shapesEqual(result[0].Shape, x.Shape) {
		return nil, fmt.Errorf("layernormalization: scale or bias does not broadcast to %v", x.Shape)
	}
	return result, nil
}
