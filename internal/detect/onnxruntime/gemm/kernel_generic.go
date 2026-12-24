//go:build !amd64 && !arm64

package gemm

import "unsafe"

func kernel(depth int, a, b, c *float32, stride int) {
	kernelGo(depth,
		unsafe.Slice(a, depth*tileRows),
		unsafe.Slice(b, depth*tileCols),
		unsafe.Slice(c, (tileRows-1)*stride+tileCols),
		stride)
}
