package gemm

// kernel adds the product of a packed strip of A and one of B to the tile of
// tileRows x tileCols at c, whose rows are stride values apart. depth must be
// at least 1. NEON is part of every arm64 processor.
//
//go:noescape
func kernel(depth int, a, b, c *float32, stride int)
