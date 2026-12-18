package stream

import "testing"

func BenchmarkResamplerProcess8kTo48k(b *testing.B) {
	in := make([]int16, 160)
	for i := range in {
		in[i] = int16(12000 * (i%40 - 20))
	}
	r := newResampler(8000, 48000)
	b.ReportAllocs()
	for b.Loop() {
		_ = r.process(in)
	}
}

func BenchmarkUpsamplePCMFactor6(b *testing.B) {
	in := make([]int16, 160)
	for i := range in {
		in[i] = int16(12000 * (i%40 - 20))
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = upsamplePCM(in, 6)
	}
}
