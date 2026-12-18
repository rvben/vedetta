//go:build darwin

package onnxruntime

/*
#include <Accelerate/Accelerate.h>

// sigmoid(x) = 1 / (1 + exp(-x)). The work is blocked so intermediate buffers
// stay in L1, matching the existing vectorized SiLU path.
#define VEDETTA_SIGMOID_BLOCK 1024

static void vedetta_sigmoid(float *dst, const float *src, int n) {
	float t[VEDETTA_SIGMOID_BLOCK];
	const float one = 1.0f;
	while (n > 0) {
		int m = n < VEDETTA_SIGMOID_BLOCK ? n : VEDETTA_SIGMOID_BLOCK;
		vDSP_vneg(src, 1, t, 1, (vDSP_Length)m);
		vvexpf(t, t, &m);
		vDSP_vsadd(t, 1, &one, t, 1, (vDSP_Length)m);
		for (int i = 0; i < m; i++) {
			dst[i] = one;
		}
		vDSP_vdiv(t, 1, dst, 1, dst, 1, (vDSP_Length)m);
		src += m;
		dst += m;
		n -= m;
	}
}
*/
import "C"

// sigmoidVectorThreshold is the element count below which the exact scalar
// lookup-table loop is cheaper than a cgo/Accelerate call.
const sigmoidVectorThreshold = 256

// applySigmoid writes sigmoid(src[i]) into dst[i]. Large tensors use
// Accelerate's vectorized exp, which matters because model logits often sit in
// the tails where the scalar lookup table falls back to math.Exp.
func applySigmoid(dst, src []float32) {
	n := len(src)
	if n == 0 {
		return
	}
	if n < sigmoidVectorThreshold {
		for i, v := range src {
			dst[i] = fastSigmoid(v)
		}
		return
	}
	C.vedetta_sigmoid((*C.float)(&dst[0]), (*C.float)(&src[0]), C.int(n))
}
