package gemm

import "testing"

// Test machines have AVX2, so the kernel for processors without it only runs
// when a test selects it.
func withoutFMA(tb testing.TB) {
	detected := hasFMA
	hasFMA = false
	tb.Cleanup(func() { hasFMA = detected })
}

func TestMulMatchesTheDefinitionWithoutFMA(t *testing.T) {
	withoutFMA(t)
	TestMulMatchesTheDefinition(t)
}

func TestMulPropagatesNaNAndInfinityWithoutFMA(t *testing.T) {
	withoutFMA(t)
	TestMulPropagatesNaNAndInfinity(t)
}

func BenchmarkMulWithoutFMA(b *testing.B) {
	withoutFMA(b)
	BenchmarkMul(b)
}
