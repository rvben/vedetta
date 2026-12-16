package onnxruntime

import (
	"fmt"
	"slices"
	"testing"
)

// emptyFreeLists gives a test the shared tensor pool to itself.
func emptyFreeLists(t *testing.T) {
	t.Helper()
	clearLists := func() {
		for i := range tensorFreeLists {
			tensorFreeLists[i].mu.Lock()
			tensorFreeLists[i].bufs = nil
			tensorFreeLists[i].mu.Unlock()
		}
	}
	clearLists()
	t.Cleanup(clearLists)
}

func freeBuffers() [][]float32 {
	var all [][]float32
	for i := range tensorFreeLists {
		tensorFreeLists[i].mu.Lock()
		all = append(all, tensorFreeLists[i].bufs...)
		tensorFreeLists[i].mu.Unlock()
	}
	return all
}

// assertFreeListsSound fails when a buffer is on the free lists twice, or is
// still readable through one of the outputs.
func assertFreeListsSound(t *testing.T, outputs map[string]*Tensor) {
	t.Helper()
	free := freeBuffers()
	for i, buf := range free {
		for _, other := range free[i+1:] {
			if sharesBuffer(buf, other) {
				t.Error("a buffer is on the free lists twice")
			}
		}
		for name, out := range outputs {
			if sharesBuffer(buf, out.Data) {
				t.Errorf("output %q reads a buffer that is on the free lists", name)
			}
		}
	}
}

func newTestSession(t *testing.T, outputs []string, nodes ...[]byte) *Session {
	t.Helper()
	shape := buildTensorProtoRawData("shape", []int64{2}, 7, []byte{2, 0, 0, 0, 0, 0, 0, 0, 4, 0, 0, 0, 0, 0, 0, 0})
	graph := buildGraphProto(nodes, [][]byte{shape}, []string{"X"}, outputs)
	session, err := NewSession(buildModelProto(9, 20, graph))
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	return session
}

func runTestSession(t *testing.T, s *Session) map[string]*Tensor {
	t.Helper()
	out, err := s.Run(map[string]*Tensor{"X": NewTensor([]int64{8}, []float32{1, 2, 3, 4, 5, 6, 7, 8})})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return out
}

func TestSessionReusesBuffersWithinARun(t *testing.T) {
	emptyFreeLists(t)
	const layers = 40
	var nodes [][]byte
	in := "X"
	for i := range layers {
		out := fmt.Sprintf("T%d", i)
		nodes = append(nodes, buildNodeProto("", "Relu", []string{in}, []string{out}, nil))
		in = out
	}
	s := newTestSession(t, []string{in}, nodes...)
	for range 3 {
		out := runTestSession(t, s)
		assertFreeListsSound(t, out)
		if want := []float32{1, 2, 3, 4, 5, 6, 7, 8}; !slices.Equal(out[in].Data, want) {
			t.Fatalf("output = %v, want %v", out[in].Data, want)
		}
	}
	// A chain needs the input and the output of the current layer, no more.
	if n := len(freeBuffers()); n > 2 {
		t.Errorf("free lists hold %d buffers after a %d layer chain, want at most 2", n, layers)
	}
}

// A view outlives the tensor it was made from, so the buffer must stay out of
// the free lists until the view has been read too.
func TestSessionKeepsBufferWhileAViewIsRead(t *testing.T) {
	for _, view := range []struct {
		op     string
		inputs []string
	}{
		{"Reshape", []string{"A", "shape"}},
		{"Flatten", []string{"A"}},
		{"Squeeze", []string{"A"}},
	} {
		t.Run(view.op, func(t *testing.T) {
			emptyFreeLists(t)
			s := newTestSession(t, []string{"Y", "Z"},
				buildNodeProto("", "Add", []string{"X", "X"}, []string{"A"}, nil),
				buildNodeProto("", view.op, view.inputs, []string{"V"}, nil),
				// Allocates a buffer of the same size while only V reads A's.
				buildNodeProto("", "Mul", []string{"X", "X"}, []string{"Z"}, nil),
				buildNodeProto("", "Relu", []string{"V"}, []string{"Y"}, nil),
			)
			for range 3 {
				out := runTestSession(t, s)
				assertFreeListsSound(t, out)
				if want := []float32{2, 4, 6, 8, 10, 12, 14, 16}; !slices.Equal(out["Y"].Data, want) {
					t.Fatalf("Y = %v, want %v", out["Y"].Data, want)
				}
			}
		})
	}
}

// The free lists are shared by every session in the process: an output that is
// a view of an intermediate must not be handed to another inference while the
// caller still reads it.
func TestSessionViewOutputStaysValidDuringOtherRuns(t *testing.T) {
	emptyFreeLists(t)
	s := newTestSession(t, []string{"Y", "Y2"},
		buildNodeProto("", "Add", []string{"X", "X"}, []string{"A"}, nil),
		buildNodeProto("", "Reshape", []string{"A", "shape"}, []string{"Y"}, nil),
		buildNodeProto("", "Flatten", []string{"A"}, []string{"Y2"}, nil),
	)
	other := newTestSession(t, []string{"Z"},
		buildNodeProto("", "Mul", []string{"X", "X"}, []string{"Z"}, nil),
	)
	for range 3 {
		out := runTestSession(t, s)
		assertFreeListsSound(t, out)
		runTestSession(t, other)
		for _, name := range []string{"Y", "Y2"} {
			if want := []float32{2, 4, 6, 8, 10, 12, 14, 16}; !slices.Equal(out[name].Data, want) {
				t.Fatalf("%s = %v after another session ran, want %v", name, out[name].Data, want)
			}
		}
	}
}
