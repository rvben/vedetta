package onnxruntime

import (
	"fmt"
	"math"
	"reflect"
	"testing"
)

func TestMergeDims(t *testing.T) {
	cases := []struct {
		name    string
		shape   []int64
		strides [][]int
		dims    []int
		merged  [][]int
	}{
		{"same layout becomes one run", []int64{2, 3, 4}, [][]int{{12, 4, 1}, {12, 4, 1}}, []int{24}, [][]int{{1}, {1}}},
		{"per channel", []int64{2, 3, 4, 5}, [][]int{{60, 20, 5, 1}, {0, 1, 0, 0}}, []int{2, 3, 20}, [][]int{{60, 20, 1}, {0, 1, 0}}},
		{"one value", []int64{2, 3}, [][]int{{3, 1}, {0, 0}}, []int{6}, [][]int{{1}, {0}}},
		{"size one is dropped", []int64{2, 1, 3}, [][]int{{3, 0, 1}, {3, 0, 1}}, []int{6}, [][]int{{1}, {1}}},
		{"nothing left", []int64{1, 1}, [][]int{{0, 0}, {0, 0}}, []int{1}, [][]int{{0}, {0}}},
		{"no dimensions", nil, [][]int{{}, {}}, []int{1}, [][]int{{0}, {0}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dims, merged := mergeDims(tc.shape, tc.strides...)
			if !reflect.DeepEqual(dims, tc.dims) || !reflect.DeepEqual(merged, tc.merged) {
				t.Errorf("mergeDims = %v %v, want %v %v", dims, merged, tc.dims, tc.merged)
			}
		})
	}
}

// numbered fills a tensor with distinct, order-dependent values.
func numbered(shape []int64, first float32) *Tensor {
	data := make([]float32, tensorSize(shape))
	for i := range data {
		data[i] = first + float32(i)*0.75
	}
	return NewTensor(shape, data)
}

// Every operator has a separate loop for each way a row can broadcast, so each
// is compared with looking every element up by its coordinates.
func TestBinaryOpsMatchElementwiseLookup(t *testing.T) {
	ops := map[string]func(x, y float32) float32{
		"Add": func(x, y float32) float32 { return x + y },
		"Sub": func(x, y float32) float32 { return x - y },
		"Mul": func(x, y float32) float32 { return x * y },
		"Div": func(x, y float32) float32 { return x / y },
		"Max": func(x, y float32) float32 { return max(x, y) },
		"Pow": func(x, y float32) float32 { return float32(math.Pow(float64(x), float64(y))) },
	}
	shapes := [][2][]int64{
		{{2, 3, 4}, {2, 3, 4}},
		{{2, 3, 4}, {}},
		{{}, {2, 3}},
		{{}, {}},
		{{3}, {1, 1, 1}},
		{{2, 3, 4, 5}, {3, 1, 1}},
		{{1, 3, 1, 1}, {2, 3, 4, 5}},
		{{2, 3, 4}, {4}},
		{{2, 3, 4}, {2, 3, 1}},
		{{2, 1, 4}, {1, 3, 1}},
		{{2, 1, 3, 1}, {4, 1, 5}},
		{{2, 3, 1, 5}, {2, 1, 4, 5}},
		{{0, 3}, {1, 3}},
	}
	for name, op := range ops {
		for _, pair := range shapes {
			t.Run(fmt.Sprintf("%s%v%v", name, pair[0], pair[1]), func(t *testing.T) {
				a, b := numbered(pair[0], 1.5), numbered(pair[1], 0.5)
				result, err := Registry[name]([]*Tensor{a, b}, NewAttributes())
				if err != nil {
					t.Fatal(err)
				}
				shape, err := broadcastShapes(pair[0], pair[1])
				if err != nil {
					t.Fatal(err)
				}
				got := result[0]
				if !shapesEqual(got.Shape, shape) {
					t.Fatalf("shape %v, want %v", got.Shape, shape)
				}
				for i, v := range got.Data {
					x := a.Data[broadcastIndex(int64(i), shape, pair[0])]
					y := b.Data[broadcastIndex(int64(i), shape, pair[1])]
					if want := op(x, y); v != want {
						t.Fatalf("element %d = %v, want %v", i, v, want)
					}
				}
			})
		}
	}
}

func TestReductionsMatchElementwiseLookup(t *testing.T) {
	shape := []int64{2, 3, 1, 4, 5}
	for mask := 1; mask < 1<<len(shape); mask++ {
		var axes []float32
		outShape := append([]int64(nil), shape...)
		for d := range shape {
			if mask>>d&1 == 1 {
				axes = append(axes, float32(d))
				outShape[d] = 1
			}
		}
		in := numbered(shape, -20)
		size := tensorSize(outShape)
		sum := make([]float32, size)
		peak := make([]float32, size)
		for i := range peak {
			peak[i] = float32(math.Inf(-1))
		}
		for i, v := range in.Data {
			o := broadcastIndex(int64(i), shape, outShape)
			sum[o] += v
			peak[o] = max(peak[o], v)
		}
		count := float32(len(in.Data)) / float32(size)

		for name, want := range map[string]func(i int) float32{
			"ReduceSum":  func(i int) float32 { return sum[i] },
			"ReduceMean": func(i int) float32 { return sum[i] / count },
			"ReduceMax":  func(i int) float32 { return peak[i] },
		} {
			result, err := Registry[name]([]*Tensor{in, NewTensor([]int64{int64(len(axes))}, axes)}, NewAttributes())
			if err != nil {
				t.Fatalf("%s %v: %v", name, axes, err)
			}
			if !shapesEqual(result[0].Shape, outShape) {
				t.Fatalf("%s %v: shape %v, want %v", name, axes, result[0].Shape, outShape)
			}
			for i, v := range result[0].Data {
				if v != want(i) {
					t.Fatalf("%s %v: element %d = %v, want %v", name, axes, i, v, want(i))
				}
			}
		}
	}
}
