package onnxruntime

// sgemmPureGo performs matrix multiplication in pure Go with tiled loops.
// Zeroes the output buffer before accumulating.
func sgemmPureGo(a []float32, b []float32, c []float32, m, n, k int) {
	for i := range c[:m*n] {
		c[i] = 0
	}

	const tileSize = 64

	for ii := 0; ii < m; ii += tileSize {
		iEnd := min(ii+tileSize, m)
		for kk := 0; kk < k; kk += tileSize {
			kEnd := min(kk+tileSize, k)
			for jj := 0; jj < n; jj += tileSize {
				jEnd := min(jj+tileSize, n)
				for i := ii; i < iEnd; i++ {
					for p := kk; p < kEnd; p++ {
						aip := a[i*k+p]
						for j := jj; j < jEnd; j++ {
							c[i*n+j] += aip * b[p*n+j]
						}
					}
				}
			}
		}
	}
}
