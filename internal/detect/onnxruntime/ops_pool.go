package onnxruntime

import (
	"fmt"
	"math"
)

func init() {
	Register("MaxPool", opMaxPool)
	Register("GlobalAveragePool", opGlobalAveragePool)
	Register("AveragePool", opAveragePool)
}

func opMaxPool(inputs []*Tensor, attrs *Attributes) ([]*Tensor, error) {
	if len(inputs) < 1 {
		return nil, fmt.Errorf("maxPool: need 1 input, got %d", len(inputs))
	}

	x := inputs[0]
	if x.Dims() != 4 {
		return nil, fmt.Errorf("maxPool: expected 4D input, got %dD", x.Dims())
	}

	N := int(x.Shape[0])
	C := int(x.Shape[1])
	H := int(x.Shape[2])
	W := int(x.Shape[3])

	kernelShape := attrs.GetIntList("kernel_shape")
	if len(kernelShape) < 2 {
		return nil, fmt.Errorf("maxPool: kernel_shape required")
	}
	kH := int(kernelShape[0])
	kW := int(kernelShape[1])

	strides := attrs.GetIntList("strides")
	strideH, strideW := 1, 1
	if len(strides) >= 2 {
		strideH = int(strides[0])
		strideW = int(strides[1])
	}

	pads := attrs.GetIntList("pads")
	padTop, padLeft, padBottom, padRight := 0, 0, 0, 0
	if len(pads) >= 4 {
		padTop = int(pads[0])
		padLeft = int(pads[1])
		padBottom = int(pads[2])
		padRight = int(pads[3])
	}

	dilations := attrs.GetIntList("dilations")
	dilH, dilW := 1, 1
	if len(dilations) >= 2 {
		dilH = int(dilations[0])
		dilW = int(dilations[1])
	}

	ceilMode := attrs.GetInt("ceil_mode", 0)

	effKH := (kH-1)*dilH + 1
	effKW := (kW-1)*dilW + 1

	var outH, outW int
	if ceilMode != 0 {
		outH = int(math.Ceil(float64(H+padTop+padBottom-effKH)/float64(strideH))) + 1
		outW = int(math.Ceil(float64(W+padLeft+padRight-effKW)/float64(strideW))) + 1
	} else {
		outH = (H+padTop+padBottom-effKH)/strideH + 1
		outW = (W+padLeft+padRight-effKW)/strideW + 1
	}

	output := newTensorUninit([]int64{int64(N), int64(C), int64(outH), int64(outW)})

	noPad := padTop == 0 && padLeft == 0 && padBottom == 0 && padRight == 0
	noDil := dilH == 1 && dilW == 1

	if noDil && ceilMode == 0 && strideH == 1 && strideW == 1 && H > 0 && W > 0 && outH > 0 && outW > 0 {
		// Separable max pool: horizontal max into a row buffer, then vertical
		// max over those rows. O(kH+kW) comparisons per output instead of
		// O(kH*kW), with the same max semantics and padded regions as -Inf.
		negInf := float32(math.Inf(-1))
		hmax := getTensorData(H * outW)
		defer putTensorData(hmax)
		if kH == 5 && kW == 5 && padTop == 2 && padLeft == 2 && padBottom == 2 && padRight == 2 &&
			outH == H && outW == W && H >= 5 && W >= 5 {
			for n := range N {
				for c := range C {
					inBase := (n*C + c) * H * W
					outBase := (n*C + c) * outH * outW
					for iy := 0; iy < H; iy++ {
						row := x.Data[inBase+iy*W : inBase+(iy+1)*W]
						hrow := hmax[iy*W : (iy+1)*W]
						for _, ox := range [4]int{0, 1, W - 2, W - 1} {
							m := negInf
							x0 := ox - 2
							for k := max(0, -x0); k < min(5, W-x0); k++ {
								if v := row[x0+k]; v > m {
									m = v
								}
							}
							hrow[ox] = m
						}
						for ox := 2; ox+2 < W; ox++ {
							m := negInf
							if v := row[ox-2]; v > m {
								m = v
							}
							if v := row[ox-1]; v > m {
								m = v
							}
							if v := row[ox]; v > m {
								m = v
							}
							if v := row[ox+1]; v > m {
								m = v
							}
							if v := row[ox+2]; v > m {
								m = v
							}
							hrow[ox] = m
						}
					}
					for _, oh := range [4]int{0, 1, H - 2, H - 1} {
						dstRow := output.Data[outBase+oh*W : outBase+(oh+1)*W]
						for i := range dstRow {
							dstRow[i] = negInf
						}
						for kh := 0; kh < 5; kh++ {
							iy := oh - 2 + kh
							if iy < 0 || iy >= H {
								continue
							}
							hrow := hmax[iy*W : (iy+1)*W]
							for i, v := range hrow {
								if v > dstRow[i] {
									dstRow[i] = v
								}
							}
						}
					}
					for oh := 2; oh+2 < H; oh++ {
						r0 := hmax[(oh-2)*W : (oh-1)*W]
						r1 := hmax[(oh-1)*W : oh*W]
						r2 := hmax[oh*W : (oh+1)*W]
						r3 := hmax[(oh+1)*W : (oh+2)*W]
						r4 := hmax[(oh+2)*W : (oh+3)*W]
						dstRow := output.Data[outBase+oh*W : outBase+(oh+1)*W]
						for i := range dstRow {
							m := negInf
							if v := r0[i]; v > m {
								m = v
							}
							if v := r1[i]; v > m {
								m = v
							}
							if v := r2[i]; v > m {
								m = v
							}
							if v := r3[i]; v > m {
								m = v
							}
							if v := r4[i]; v > m {
								m = v
							}
							dstRow[i] = m
						}
					}
				}
			}
			return []*Tensor{output}, nil
		}
		for n := range N {
			for c := range C {
				inBase := (n*C + c) * H * W
				outBase := (n*C + c) * outH * outW

				for iy := 0; iy < H; iy++ {
					hrow := hmax[iy*outW : (iy+1)*outW]
					for i := range hrow {
						hrow[i] = negInf
					}
					rowBase := inBase + iy*W
					for kw := 0; kw < kW; kw++ {
						oxStart := max(0, padLeft-kw)
						oxEnd := min(outW, W+padLeft-kw)
						if oxStart >= oxEnd {
							continue
						}
						src := x.Data[rowBase+oxStart-padLeft+kw : rowBase+oxEnd-padLeft+kw]
						dst := hrow[oxStart:oxEnd]
						for i, v := range src {
							if v > dst[i] {
								dst[i] = v
							}
						}
					}
				}

				for oh := 0; oh < outH; oh++ {
					dstRow := output.Data[outBase+oh*outW : outBase+(oh+1)*outW]
					for i := range dstRow {
						dstRow[i] = negInf
					}
					for kh := 0; kh < kH; kh++ {
						iy := oh - padTop + kh
						if iy < 0 || iy >= H {
							continue
						}
						hrow := hmax[iy*outW : (iy+1)*outW]
						for i, v := range hrow {
							if v > dstRow[i] {
								dstRow[i] = v
							}
						}
					}
				}
			}
		}
	} else if noPad && noDil && ceilMode == 0 && kH == 2 && kW == 2 && strideH == 2 && strideW == 2 {
		// Fast path for common 2×2 stride 2 max pool (no padding)
		for n := range N {
			for c := range C {
				inBase := (n*C + c) * H * W
				outBase := (n*C + c) * outH * outW
				for oh := range outH {
					ih := oh * 2
					r0 := inBase + ih*W
					r1 := r0 + W
					for ow := range outW {
						iw := ow * 2
						v0 := x.Data[r0+iw]
						v1 := x.Data[r0+iw+1]
						v2 := x.Data[r1+iw]
						v3 := x.Data[r1+iw+1]
						m := v0
						if v1 > m {
							m = v1
						}
						if v2 > m {
							m = v2
						}
						if v3 > m {
							m = v3
						}
						output.Data[outBase+oh*outW+ow] = m
					}
				}
			}
		}
	} else if noPad && noDil && ceilMode == 0 {
		// No padding, no dilation: skip bounds checks entirely
		for n := range N {
			for c := range C {
				inBase := (n*C + c) * H * W
				outBase := (n*C + c) * outH * outW
				for oh := range outH {
					for ow := range outW {
						maxVal := float32(math.Inf(-1))
						for kh := range kH {
							ih := oh*strideH + kh
							rowBase := inBase + ih*W
							for kw := range kW {
								v := x.Data[rowBase+ow*strideW+kw]
								if v > maxVal {
									maxVal = v
								}
							}
						}
						output.Data[outBase+oh*outW+ow] = maxVal
					}
				}
			}
		}
	} else {
		for n := range N {
			for c := range C {
				for oh := range outH {
					for ow := range outW {
						maxVal := float32(math.Inf(-1))
						for kh := range kH {
							ih := oh*strideH - padTop + kh*dilH
							for kw := range kW {
								iw := ow*strideW - padLeft + kw*dilW
								if ih >= 0 && ih < H && iw >= 0 && iw < W {
									v := x.Data[((n*C+c)*H+ih)*W+iw]
									if v > maxVal {
										maxVal = v
									}
								}
							}
						}
						output.Data[((n*C+c)*outH+oh)*outW+ow] = maxVal
					}
				}
			}
		}
	}

	return []*Tensor{output}, nil
}

func opGlobalAveragePool(inputs []*Tensor, attrs *Attributes) ([]*Tensor, error) {
	if len(inputs) < 1 {
		return nil, fmt.Errorf("globalAveragePool: need 1 input, got %d", len(inputs))
	}

	x := inputs[0]
	if x.Dims() != 4 {
		return nil, fmt.Errorf("globalAveragePool: expected 4D input, got %dD", x.Dims())
	}

	N := int(x.Shape[0])
	C := int(x.Shape[1])
	H := int(x.Shape[2])
	W := int(x.Shape[3])
	spatial := H * W

	output := NewTensor([]int64{int64(N), int64(C), 1, 1}, nil)

	for n := 0; n < N; n++ {
		for c := 0; c < C; c++ {
			sum := float32(0)
			base := (n*C + c) * spatial
			for i := 0; i < spatial; i++ {
				sum += x.Data[base+i]
			}
			output.Data[n*C+c] = sum / float32(spatial)
		}
	}

	return []*Tensor{output}, nil
}

func opAveragePool(inputs []*Tensor, attrs *Attributes) ([]*Tensor, error) {
	if len(inputs) < 1 {
		return nil, fmt.Errorf("averagePool: need 1 input, got %d", len(inputs))
	}

	x := inputs[0]
	if x.Dims() != 4 {
		return nil, fmt.Errorf("averagePool: expected 4D input, got %dD", x.Dims())
	}

	N := int(x.Shape[0])
	C := int(x.Shape[1])
	H := int(x.Shape[2])
	W := int(x.Shape[3])

	kernelShape := attrs.GetIntList("kernel_shape")
	if len(kernelShape) < 2 {
		return nil, fmt.Errorf("averagePool: kernel_shape required")
	}
	kH := int(kernelShape[0])
	kW := int(kernelShape[1])

	strides := attrs.GetIntList("strides")
	strideH, strideW := 1, 1
	if len(strides) >= 2 {
		strideH = int(strides[0])
		strideW = int(strides[1])
	}

	pads := attrs.GetIntList("pads")
	padTop, padLeft, padBottom, padRight := 0, 0, 0, 0
	if len(pads) >= 4 {
		padTop = int(pads[0])
		padLeft = int(pads[1])
		padBottom = int(pads[2])
		padRight = int(pads[3])
	}

	countIncludePad := attrs.GetInt("count_include_pad", 0)

	outH := (H+padTop+padBottom-kH)/strideH + 1
	outW := (W+padLeft+padRight-kW)/strideW + 1

	output := NewTensor([]int64{int64(N), int64(C), int64(outH), int64(outW)}, nil)

	for n := 0; n < N; n++ {
		for c := 0; c < C; c++ {
			for oh := 0; oh < outH; oh++ {
				for ow := 0; ow < outW; ow++ {
					sum := float32(0)
					count := 0
					for kh := 0; kh < kH; kh++ {
						ih := oh*strideH - padTop + kh
						for kw := 0; kw < kW; kw++ {
							iw := ow*strideW - padLeft + kw
							if ih >= 0 && ih < H && iw >= 0 && iw < W {
								sum += x.Data[((n*C+c)*H+ih)*W+iw]
								count++
							} else if countIncludePad != 0 {
								count++
							}
						}
					}
					if countIncludePad != 0 {
						count = kH * kW
					}
					if count > 0 {
						output.Data[((n*C+c)*outH+oh)*outW+ow] = sum / float32(count)
					}
				}
			}
		}
	}

	return []*Tensor{output}, nil
}
