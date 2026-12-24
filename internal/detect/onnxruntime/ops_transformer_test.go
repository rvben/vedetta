package onnxruntime

import (
	"math"
	"testing"
)

// The expected values in this file are ONNX Runtime 1.32.0 output for the same
// inputs, except where a comment says otherwise.

const opTolerance = 2e-6

func runOp(t *testing.T, op string, attrs *Attributes, inputs ...*Tensor) *Tensor {
	t.Helper()
	if attrs == nil {
		attrs = NewAttributes()
	}
	out, err := Execute(op, inputs, attrs)
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	return out[0]
}

func vector(values ...float32) *Tensor {
	return NewTensor([]int64{int64(len(values))}, values)
}

func TestReduce(t *testing.T) {
	x := NewTensor([]int64{2, 3, 2}, []float32{3, -1, 4, 1, -5, 9, 2, 6, -5, 3, 5, 8})
	for _, tc := range []struct {
		op             string
		middle, others []float32
	}{
		{"ReduceMean", []float32{2.0 / 3, 3, 2.0 / 3, 17.0 / 3}, []float32{2.5, 0.75, 4.25}},
		{"ReduceSum", []float32{2, 9, 2, 17}, []float32{10, 3, 17}},
		{"ReduceMax", []float32{4, 9, 5, 8}, []float32{6, 4, 9}},
	} {
		t.Run(tc.op, func(t *testing.T) {
			assertTensorApprox(t, runOp(t, tc.op, nil, x, vector(1)), []int64{2, 1, 2}, tc.middle, opTolerance)

			attrs := NewAttributes()
			attrs.Ints["keepdims"] = 0
			assertTensorApprox(t, runOp(t, tc.op, attrs, x, vector(0, -1)), []int64{3}, tc.others, opTolerance)

			// Older opsets name the axes in an attribute instead of an input.
			attrs.IntLists["axes"] = []int64{0, -1}
			assertTensorApprox(t, runOp(t, tc.op, attrs, x), []int64{3}, tc.others, opTolerance)

			// Without any axis left the result is a scalar, which has no dimensions.
			attrs.IntLists["axes"] = []int64{0, 1, 2}
			if out := runOp(t, tc.op, attrs, x); len(out.Shape) != 0 || len(out.Data) != 1 {
				t.Errorf("reducing every axis gave shape %v with %d values, want a scalar", out.Shape, len(out.Data))
			}
		})
	}
}

func TestReduceRejectsAxisOutOfRange(t *testing.T) {
	if _, err := Execute("ReduceSum", []*Tensor{vector(1, 2), vector(1)}, NewAttributes()); err == nil {
		t.Fatal("an axis the input does not have was accepted")
	}
}

func TestUnaryMath(t *testing.T) {
	x := vector(0.25, 0.5, 1, 2)
	for op, want := range map[string][]float32{
		"Sqrt": {0.5, 0.7071068, 1, 1.414214},
		"Exp":  {1.284025, 1.648721, 2.718282, 7.389056},
		"Erf":  {0.2763264, 0.5204999, 0.8427008, 0.9953223},
		"Sin":  {0.247404, 0.4794255, 0.841471, 0.9092974},
		"Cos":  {0.9689124, 0.8775826, 0.5403023, -0.4161468},
	} {
		t.Run(op, func(t *testing.T) {
			assertTensorApprox(t, runOp(t, op, nil, x), []int64{4}, want, opTolerance)
		})
	}
}

func TestPow(t *testing.T) {
	x := vector(0.25, 0.5, 1, 2)
	assertTensorApprox(t, runOp(t, "Pow", nil, x, vector(1.5)), []int64{4}, []float32{0.125, 0.3535534, 1, 2.828427}, opTolerance)
	assertTensorApprox(t, runOp(t, "Pow", nil, x, vector(2)), []int64{4}, []float32{0.0625, 0.25, 1, 4}, opTolerance)
}

// Expected values follow from the operator's definition.
func TestClipAndMax(t *testing.T) {
	x := vector(-3, 0.5, 7)
	assertTensorApprox(t, runOp(t, "Clip", nil, x, vector(0), vector(1)), []int64{3}, []float32{0, 0.5, 1}, opTolerance)
	assertTensorApprox(t, runOp(t, "Clip", nil, x, nil, vector(1)), []int64{3}, []float32{-3, 0.5, 1}, opTolerance)
	attrs := NewAttributes()
	attrs.Floats["min"] = 0
	assertTensorApprox(t, runOp(t, "Clip", attrs, x), []int64{3}, []float32{0, 0.5, 7}, opTolerance)

	column := NewTensor([]int64{2, 1}, []float32{0, 5})
	assertTensorApprox(t, runOp(t, "Max", nil, x, column), []int64{2, 3}, []float32{0, 0.5, 7, 5, 5, 7}, opTolerance)
}

func TestLayerNormalization(t *testing.T) {
	x := NewTensor([]int64{2, 4}, []float32{1, 2, 4, 8, -3, 0, 3, 9})
	out := runOp(t, "LayerNormalization", nil, x, vector(1, 2, 0.5, -1), vector(0, 0.1, 0.2, 0.3))
	assertTensorApprox(t, out, []int64{2, 4}, []float32{
		-1.025755, -1.205506, 0.2466252, -1.285257,
		-1.183216, -0.9141848, 0.2845154, -1.221277,
	}, opTolerance)
}

// Scale and bias broadcast to the input. The last two cases have as many scale
// values as a normalized slice has elements, laid out along another axis.
func TestLayerNormalizationBroadcastsScaleAndBias(t *testing.T) {
	attrs := NewAttributes()
	attrs.Ints["axis"] = 1
	x := NewTensor([]int64{2, 2, 2}, []float32{1, 2, 4, 8, -3, 0, 3, 9})

	out := runOp(t, "LayerNormalization", attrs, x, vector(2, -1), vector(0.5))
	assertTensorApprox(t, out, x.Shape, []float32{
		-1.551509, 1.152753, 0.6865008, -1.085257,
		-1.866431, 1.007092, 0.8380616, -1.021277,
	}, opTolerance)

	out = runOp(t, "LayerNormalization", attrs, x, NewTensor([]int64{2, 2, 1}, []float32{2, -1, 3, 0.5}))
	assertTensorApprox(t, out, x.Shape, []float32{
		-2.051509, -1.305506, -0.09325042, -1.585257,
		-3.549647, -1.521277, 0.08451541, 0.7606387,
	}, opTolerance)

	square := NewTensor([]int64{2, 2}, []float32{1, 2, 4, 8})
	out = runOp(t, "LayerNormalization", attrs, square, NewTensor([]int64{2, 1}, []float32{2, -1}))
	assertTensorApprox(t, out, square.Shape, []float32{-1.99996, 1.99996, 0.9999987, -0.9999987}, opTolerance)

	for _, scale := range []*Tensor{vector(1, 2, 3), NewTensor([]int64{3, 2, 2, 2}, make([]float32, 24))} {
		if _, err := Execute("LayerNormalization", []*Tensor{x, scale}, attrs); err == nil {
			t.Errorf("a scale of shape %v was accepted for input %v", scale.Shape, x.Shape)
		}
	}
}

// The grid covers the center, points between pixels, both corners, where part
// of the weight falls outside, and a point entirely outside.
func TestGridSample(t *testing.T) {
	image := NewTensor([]int64{1, 2, 2, 3}, []float32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12})
	grid := NewTensor([]int64{1, 2, 3, 2}, []float32{0, 0, -1, -1, 0.5, 0.25, 1, 1, -0.4, 0.9, 3, 0})
	want := []float32{3.5, 0.25, 5, 1.5, 2.64, 0, 9.5, 1.75, 11, 3, 6.24, 0}
	assertTensorApprox(t, runOp(t, "GridSample", nil, image, grid), []int64{1, 2, 2, 3}, want, opTolerance)

	grid.Data[0] = float32(math.NaN())
	want[0], want[6] = 0, 0
	assertTensorApprox(t, runOp(t, "GridSample", nil, image, grid), []int64{1, 2, 2, 3}, want, opTolerance)
}

func TestGridSampleRejectsUnsupportedModes(t *testing.T) {
	image := NewTensor([]int64{1, 1, 1, 1}, []float32{1})
	grid := NewTensor([]int64{1, 1, 1, 2}, []float32{0, 0})
	for name, set := range map[string]func(*Attributes){
		"mode":          func(a *Attributes) { a.Strings["mode"] = "nearest" },
		"padding":       func(a *Attributes) { a.Strings["padding_mode"] = "border" },
		"align_corners": func(a *Attributes) { a.Ints["align_corners"] = 1 },
	} {
		attrs := NewAttributes()
		set(attrs)
		if _, err := Execute("GridSample", []*Tensor{image, grid}, attrs); err == nil {
			t.Errorf("%s: an unsupported setting was accepted", name)
		}
	}
}

// Exporters write an open-ended slice as the largest int64, which float32
// rounds up to 2^63, one past what an int64 can hold.
func TestSliceToTheEnd(t *testing.T) {
	x := NewTensor([]int64{2, 3}, []float32{1, 2, 3, 4, 5, 6})
	out := runOp(t, "Slice", nil, x, vector(1), vector(float32(math.MaxInt64)), vector(1), vector(1))
	assertTensorApprox(t, out, []int64{2, 2}, []float32{2, 3, 5, 6}, opTolerance)

	if got := toInt64Slice([]float32{math.MaxInt64, math.MinInt64, -7}); got[0] != math.MaxInt64 || got[1] != math.MinInt64 || got[2] != -7 {
		t.Fatalf("converted to %v, want the int64 limits and -7", got)
	}
}

// Every combination of whole, partial and stepped dimensions is compared with
// an element-by-element walk.
func TestSliceMatchesDefinition(t *testing.T) {
	x := NewTensor([]int64{3, 4, 5}, patternData(60, 3))
	type span struct{ start, end, step int }
	choices := [3][]span{
		{{0, 3, 1}, {1, 3, 1}, {0, 3, 2}},
		{{0, 4, 1}, {1, 3, 1}, {1, 4, 2}},
		{{0, 5, 1}, {2, 5, 1}, {0, 5, 3}},
	}
	for _, a := range choices[0] {
		for _, b := range choices[1] {
			for _, c := range choices[2] {
				var want []float32
				var shape [3]int64
				for i := a.start; i < a.end; i += a.step {
					shape[0]++
					shape[1] = 0
					for j := b.start; j < b.end; j += b.step {
						shape[1]++
						shape[2] = 0
						for k := c.start; k < c.end; k += c.step {
							shape[2]++
							want = append(want, x.Data[i*20+j*5+k])
						}
					}
				}
				out := runOp(t, "Slice", nil, x,
					vector(float32(a.start), float32(b.start), float32(c.start)),
					vector(float32(a.end), float32(b.end), float32(c.end)),
					vector(0, 1, 2),
					vector(float32(a.step), float32(b.step), float32(c.step)))
				assertTensorApprox(t, out, shape[:], want, opTolerance)
			}
		}
	}
}

// A one-element operand of higher rank adds dimensions to the result.
func TestBinaryOpsKeepTheHigherRankOfASingleValue(t *testing.T) {
	x := vector(1, 2)
	one := NewTensor([]int64{1, 1, 1}, []float32{3})
	assertTensorApprox(t, runOp(t, "Add", nil, x, one), []int64{1, 1, 2}, []float32{4, 5}, opTolerance)
	assertTensorApprox(t, runOp(t, "Mul", nil, x, one), []int64{1, 1, 2}, []float32{3, 6}, opTolerance)
}

func TestBroadcastBothWays(t *testing.T) {
	a := NewTensor([]int64{2, 1, 3}, []float32{1, 2, 3, 4, 5, 6})
	b := NewTensor([]int64{2, 1}, []float32{10, 20})
	assertTensorApprox(t, runOp(t, "Sub", nil, a, b), []int64{2, 2, 3},
		[]float32{-9, -8, -7, -19, -18, -17, -6, -5, -4, -16, -15, -14}, opTolerance)
}
