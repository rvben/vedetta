package onnxruntime

import "testing"

func TestMaxPool5x5Pad2MatchesDefinition(t *testing.T) {
	for _, hw := range [][2]int{{5, 5}, {6, 7}, {9, 5}, {17, 11}} {
		h, w := hw[0], hw[1]
		in := make([]float32, h*w)
		for i := range in {
			in[i] = float32((i*37)%101) - 50
		}
		x := NewTensor([]int64{1, 1, int64(h), int64(w)}, in)
		attrs := NewAttributes()
		attrs.IntLists["kernel_shape"] = []int64{5, 5}
		attrs.IntLists["strides"] = []int64{1, 1}
		attrs.IntLists["pads"] = []int64{2, 2, 2, 2}
		out, err := Execute("MaxPool", []*Tensor{x}, attrs)
		if err != nil {
			t.Fatal(err)
		}
		if len(out[0].Data) != h*w {
			t.Fatalf("%dx%d: output has %d values", h, w, len(out[0].Data))
		}
		for y := 0; y < h; y++ {
			for x0 := 0; x0 < w; x0++ {
				maxVal := float32(-1e30)
				for ky := -2; ky <= 2; ky++ {
					for kx := -2; kx <= 2; kx++ {
						iy, ix := y+ky, x0+kx
						if iy < 0 || iy >= h || ix < 0 || ix >= w {
							continue
						}
						if v := in[iy*w+ix]; v > maxVal {
							maxVal = v
						}
					}
				}
				if out[0].Data[y*w+x0] != maxVal {
					t.Fatalf("%dx%d at (%d,%d): got %v want %v", h, w, x0, y, out[0].Data[y*w+x0], maxVal)
				}
			}
		}
	}
}
