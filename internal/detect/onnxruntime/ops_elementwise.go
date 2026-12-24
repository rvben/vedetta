package onnxruntime

import (
	"fmt"
	"math"
)

func init() {
	Register("Sqrt", unaryOp("sqrt", math.Sqrt))
	Register("Exp", unaryOp("exp", math.Exp))
	Register("Erf", unaryOp("erf", math.Erf))
	Register("Sin", unaryOp("sin", math.Sin))
	Register("Cos", unaryOp("cos", math.Cos))
	Register("Clip", opClip)
	Register("Max", opMax)
	Register("Pow", opPow)
}

func unaryOp(name string, fn func(float64) float64) OpFunc {
	return func(inputs []*Tensor, _ *Attributes) ([]*Tensor, error) {
		if len(inputs) < 1 || inputs[0] == nil {
			return nil, fmt.Errorf("%s: need 1 input", name)
		}
		x := inputs[0]
		out := newTensorUninit(x.Shape)
		for i, v := range x.Data {
			out.Data[i] = float32(fn(float64(v)))
		}
		return []*Tensor{out}, nil
	}
}

// opClip limits values to a range. Either bound may be left out; opset 11 and
// later pass them as inputs, older ones as attributes.
func opClip(inputs []*Tensor, attrs *Attributes) ([]*Tensor, error) {
	if len(inputs) < 1 || inputs[0] == nil {
		return nil, fmt.Errorf("clip: need at least 1 input")
	}
	lo := attrs.GetFloat("min", -math.MaxFloat32)
	hi := attrs.GetFloat("max", math.MaxFloat32)
	for i, bound := range []*float32{&lo, &hi} {
		if len(inputs) <= i+1 || inputs[i+1] == nil {
			continue
		}
		if len(inputs[i+1].Data) != 1 {
			return nil, fmt.Errorf("clip: bound has %d elements, want 1", len(inputs[i+1].Data))
		}
		*bound = inputs[i+1].Data[0]
	}

	x := inputs[0]
	out := newTensorUninit(x.Shape)
	for i, v := range x.Data {
		out.Data[i] = min(max(v, lo), hi)
	}
	return []*Tensor{out}, nil
}

var (
	maxRows = rowsOf(func(x, y float32) float32 { return max(x, y) })
	powRows = rowsOf(func(x, y float32) float32 { return float32(math.Pow(float64(x), float64(y))) })
)

func opMax(inputs []*Tensor, _ *Attributes) ([]*Tensor, error) {
	if len(inputs) < 1 {
		return nil, fmt.Errorf("max: need at least 1 input")
	}
	result := inputs[0]
	for _, next := range inputs[1:] {
		var err error
		result, err = broadcastRows(result, next, maxRows)
		if err != nil {
			return nil, fmt.Errorf("max: %w", err)
		}
	}
	return []*Tensor{result}, nil
}

func opPow(inputs []*Tensor, _ *Attributes) ([]*Tensor, error) {
	if len(inputs) < 2 {
		return nil, fmt.Errorf("pow: need 2 inputs, got %d", len(inputs))
	}
	base, exponent := inputs[0], inputs[1]

	if isScalarBroadcast(base, exponent) && exponent.Data[0] == 2 {
		out := newTensorUninit(base.Shape)
		for i, v := range base.Data {
			out.Data[i] = v * v
		}
		return []*Tensor{out}, nil
	}

	out, err := broadcastRows(base, exponent, powRows)
	if err != nil {
		return nil, fmt.Errorf("pow: %w", err)
	}
	return []*Tensor{out}, nil
}
