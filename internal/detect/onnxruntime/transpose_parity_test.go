package onnxruntime

import "testing"

func perms(n int) [][]int64 {
	var out [][]int64
	cur := make([]int64, n)
	used := make([]bool, n)
	var rec func(int)
	rec = func(pos int) {
		if pos == n {
			p := append([]int64(nil), cur...)
			out = append(out, p)
			return
		}
		for i := 0; i < n; i++ {
			if !used[i] {
				used[i] = true
				cur[pos] = int64(i)
				rec(pos + 1)
				used[i] = false
			}
		}
	}
	rec(0)
	return out
}

func TestTransposeSpecializedMatchesDefinition(t *testing.T) {
	for _, shape := range [][]int64{{2, 3}, {2, 3, 4}, {2, 3, 2, 4}, {2, 2, 2, 2, 2}} {
		n := int(tensorSize(shape))
		data := make([]float32, n)
		for i := range data {
			data[i] = float32(i + 1)
		}
		x := NewTensor(shape, data)
		for _, perm := range perms(len(shape)) {
			got := x.Transpose(perm)
			newShape := make([]int64, len(shape))
			for i, p := range perm {
				newShape[i] = shape[p]
			}
			if len(got.Shape) != len(newShape) {
				t.Fatalf("shape rank %d: got %v want %v", len(shape), got.Shape, newShape)
			}
			for i := range newShape {
				if got.Shape[i] != newShape[i] {
					t.Fatalf("shape %v perm %v: got %v want %v", shape, perm, got.Shape, newShape)
				}
			}
			// Compare each output element against an independent coordinate decode.
			outIdx := 0
			for i := range n {
				rem := i
				coords := make([]int, len(newShape))
				for d := len(newShape) - 1; d >= 0; d-- {
					coords[d] = rem % int(newShape[d])
					rem /= int(newShape[d])
				}
				inCoords := make([]int, len(shape))
				for d := range newShape {
					inCoords[perm[d]] = coords[d]
				}
				inIdx := 0
				for d := range shape {
					stride := 1
					for k := d + 1; k < len(shape); k++ {
						stride *= int(shape[k])
					}
					inIdx += inCoords[d] * stride
				}
				if got.Data[i] != x.Data[inIdx] {
					t.Fatalf("shape %v perm %v index %d: got %v want %v", shape, perm, outIdx, got.Data[i], x.Data[inIdx])
				}
				outIdx++
			}
		}
	}
}
