package onnxruntime

import (
	"runtime"
	"testing"
	"time"
)

func TestSessionReleasesModelFile(t *testing.T) {
	// The unread string attribute and the raw weights both point into the file.
	attr := append(protoString(1, "note"), protoString(4, "unused")...)
	attr = append(attr, protoVarintField(20, attrString)...)
	weights := buildTensorProtoRawData("W", []int64{2}, onnxFloat, make([]byte, 8))
	node := buildNodeProto("", "Add", []string{"X", "W"}, []string{"Y"}, attr)
	graph := buildGraphProto([][]byte{node}, [][]byte{weights}, []string{"X"}, []string{"Y"})

	// Large enough to have an allocation of its own.
	file := append(make([]byte, 0, 1<<20), buildModelProto(9, 20, graph)...)
	released := make(chan struct{})
	runtime.AddCleanup(&file[0], func(c chan struct{}) { close(c) }, released)

	session, err := NewSession(file)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if got := session.cachedAttrs[0].Strings["note"]; got != "unused" {
		t.Fatalf("attribute = %q, want the test model to carry one", got)
	}
	file = nil

	deadline := time.After(5 * time.Second)
	for done := false; !done; {
		runtime.GC()
		select {
		case <-released:
			done = true
		case <-deadline:
			t.Fatal("the session keeps the model file in memory")
		case <-time.After(10 * time.Millisecond):
		}
	}

	out, err := session.Run(map[string]*Tensor{"X": NewTensor([]int64{2}, []float32{3, 4})})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if y := out["Y"].Data; y[0] != 3 || y[1] != 4 {
		t.Errorf("Y = %v, want [3 4]", y)
	}
}
