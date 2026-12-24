package gemm

import "golang.org/x/sys/cpu"

var hasFMA = cpu.X86.HasAVX2 && cpu.X86.HasFMA

// kernelFMA and kernelSSE add the product of a packed strip of A and one of B
// to the tile of tileRows x tileCols at c, whose rows are stride values apart.
// depth must be at least 1. kernelFMA needs AVX2 and FMA, which small
// processors made as late as 2021 lack. SSE is part of every amd64 processor.
//
//go:noescape
func kernelFMA(depth int, a, b, c *float32, stride int)

//go:noescape
func kernelSSE(depth int, a, b, c *float32, stride int)

func kernel(depth int, a, b, c *float32, stride int) {
	if hasFMA {
		kernelFMA(depth, a, b, c, stride)
		return
	}
	kernelSSE(depth, a, b, c, stride)
}
