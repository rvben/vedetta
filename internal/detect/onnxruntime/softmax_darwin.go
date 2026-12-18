//go:build darwin

package onnxruntime

/*
#include <Accelerate/Accelerate.h>
#include <math.h>

// softmax over rows: dst[o,a,c] = exp(src[o,a,c] - max_a) / sum_a exp(...).
// Blocks of columns keep the max/sum scratch in L1 while every vector pass is
// contiguous along the softmax's inner axis.
#define VEDETTA_SOFTMAX_BLOCK 1024

static void vedetta_softmax(float *dst, const float *src, int outer, int rows, int cols) {
	float maxv[VEDETTA_SOFTMAX_BLOCK];
	float sum[VEDETTA_SOFTMAX_BLOCK];
	const float negInf = -INFINITY;
	for (int o = 0; o < outer; o++) {
		const float *sbase = src + (size_t)o * (size_t)rows * (size_t)cols;
		float *dbase = dst + (size_t)o * (size_t)rows * (size_t)cols;
		for (int c = 0; c < cols; c += VEDETTA_SOFTMAX_BLOCK) {
			int n = cols - c < VEDETTA_SOFTMAX_BLOCK ? cols - c : VEDETTA_SOFTMAX_BLOCK;
			for (int i = 0; i < n; i++) {
				maxv[i] = negInf;
			}
			for (int a = 0; a < rows; a++) {
				const float *row = sbase + (size_t)a * (size_t)cols + c;
				vDSP_vmax(maxv, 1, row, 1, maxv, 1, (vDSP_Length)n);
			}
			for (int i = 0; i < n; i++) {
				sum[i] = 0.0f;
			}
			for (int a = 0; a < rows; a++) {
				const float *row = sbase + (size_t)a * (size_t)cols + c;
				float *drow = dbase + (size_t)a * (size_t)cols + c;
				// vDSP_vsub(B, A, C) computes C = A - B: row - maxv.
				vDSP_vsub(maxv, 1, row, 1, drow, 1, (vDSP_Length)n);
				vvexpf(drow, drow, &n);
				vDSP_vadd(sum, 1, drow, 1, sum, 1, (vDSP_Length)n);
			}
			for (int a = 0; a < rows; a++) {
				float *drow = dbase + (size_t)a * (size_t)cols + c;
				// vDSP_vdiv(B, A, C) computes C = A / B: drow / sum.
				vDSP_vdiv(sum, 1, drow, 1, drow, 1, (vDSP_Length)n);
			}
		}
	}
}
*/
import "C"

// softmaxVectorThreshold is the element count below which the Go
// lookup-table path is cheaper than an Accelerate call.
const softmaxVectorThreshold = 4096

// applySoftmaxVector computes softmax over axisSize for innerSize > 1 using
// Accelerate's vectorized exp and arithmetic. It reports whether the vector
// path handled the tensor.
func applySoftmaxVector(dst, src []float32, outer, axisSize, innerSize int) bool {
	n := outer * axisSize * innerSize
	if n < softmaxVectorThreshold || innerSize <= 1 || n == 0 {
		return false
	}
	C.vedetta_softmax(
		(*C.float)(&dst[0]), (*C.float)(&src[0]),
		C.int(outer), C.int(axisSize), C.int(innerSize),
	)
	return true
}
