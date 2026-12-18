package cry

import "testing"

func BenchmarkFeatures(b *testing.B) {
	meta := testManifest()
	m := &Model{manifest: meta, frontend: newFrontend(meta)}
	pcm := testPCM(1)
	b.ReportAllocs()
	for b.Loop() {
		_ = m.features(pcm)
	}
}
