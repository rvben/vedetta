package onnxruntime

import (
	"fmt"
	"math"
)

func init() {
	Register("GridSample", opGridSample)
}

// opGridSample samples a [N,C,H,W] image at the [N,outH,outW,2] positions of a
// grid, whose x and y run from -1 to 1 across the image. It implements bilinear
// interpolation with zeros outside the image and corners not aligned.
func opGridSample(inputs []*Tensor, attrs *Attributes) ([]*Tensor, error) {
	if len(inputs) < 2 || inputs[0] == nil || inputs[1] == nil {
		return nil, fmt.Errorf("gridsample: need 2 inputs")
	}
	if mode := attrs.GetString("mode", "bilinear"); mode != "bilinear" && mode != "linear" {
		return nil, fmt.Errorf("gridsample: mode %q is not supported", mode)
	}
	if padding := attrs.GetString("padding_mode", "zeros"); padding != "zeros" {
		return nil, fmt.Errorf("gridsample: padding mode %q is not supported", padding)
	}
	if attrs.GetInt("align_corners", 0) != 0 {
		return nil, fmt.Errorf("gridsample: align_corners is not supported")
	}
	x, grid := inputs[0], inputs[1]
	if len(x.Shape) != 4 || len(grid.Shape) != 4 || grid.Shape[0] != x.Shape[0] || grid.Shape[3] != 2 {
		return nil, fmt.Errorf("gridsample: shapes %v and %v are not an image batch and its grid", x.Shape, grid.Shape)
	}

	n, c := int(x.Shape[0]), int(x.Shape[1])
	h, w := int(x.Shape[2]), int(x.Shape[3])
	points := int(grid.Shape[1] * grid.Shape[2])
	out := NewTensor([]int64{x.Shape[0], x.Shape[1], grid.Shape[1], grid.Shape[2]}, nil)

	for ni := range n {
		image := x.Data[ni*c*h*w:]
		dst := out.Data[ni*c*points:]
		for p := range points {
			at := (ni*points + p) * 2
			px := ((float64(grid.Data[at])+1)*float64(w) - 1) / 2
			py := ((float64(grid.Data[at+1])+1)*float64(h) - 1) / 2
			// A position a full pixel outside touches no pixel. The negated form
			// also catches NaN, which has no integer position.
			if !(px > -1 && px < float64(w) && py > -1 && py < float64(h)) {
				continue
			}
			x0, y0 := math.Floor(px), math.Floor(py)
			fx, fy := float32(px-x0), float32(py-y0)

			for _, corner := range [4]struct {
				x, y   int
				weight float32
			}{
				{int(x0), int(y0), (1 - fx) * (1 - fy)},
				{int(x0) + 1, int(y0), fx * (1 - fy)},
				{int(x0), int(y0) + 1, (1 - fx) * fy},
				{int(x0) + 1, int(y0) + 1, fx * fy},
			} {
				if corner.x < 0 || corner.x >= w || corner.y < 0 || corner.y >= h {
					continue
				}
				src := corner.y*w + corner.x
				for ci := range c {
					dst[ci*points+p] += corner.weight * image[ci*h*w+src]
				}
			}
		}
	}
	return []*Tensor{out}, nil
}
