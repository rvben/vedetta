package rtsp

import (
	"net"
	"testing"
	"time"
)

// countingCamera accepts connections the way a camera would and reports each.
func countingCamera(t *testing.T) (string, <-chan struct{}) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	dials := make(chan struct{}, 16)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			dials <- struct{}{}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	return "rtsp://" + ln.Addr().String() + "/stream", dials
}

func TestHeldStreamIsDialedOnlyAfterRelease(t *testing.T) {
	hub := NewHub(t.Context())
	defer hub.Close()
	url, dials := countingCamera(t)

	hub.Hold(url)
	source := hub.GetOrCreate(url)
	select {
	case <-dials:
		t.Fatal("a held stream was opened")
	case <-time.After(300 * time.Millisecond):
	}

	hub.Release(url)
	select {
	case <-dials:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream was not opened after release")
	}
	if hub.GetOrCreate(url) != source {
		t.Error("release replaced the source its consumers are attached to")
	}
}
