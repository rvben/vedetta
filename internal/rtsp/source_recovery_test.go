package rtsp

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp"
)

func openVideoStream(t *testing.T) (*net.TCPListener, net.Conn, *Source) {
	t.Helper()
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	url := "rtsp://" + ln.Addr().String() + "/video"
	source := NewSourceWithTransport(url, "tcp")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); source.Connect(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	if err := ln.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	answerVideoPlay(t, c)
	return ln, c, source
}

func answerVideoPlay(t *testing.T, c net.Conn) {
	t.Helper()
	if err := c.SetDeadline(time.Now().Add(12 * time.Second)); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(c)
	for {
		method, seq, err := readRTSPRequest(br)
		if err != nil {
			t.Fatal(err)
		}
		var reply string
		switch method {
		case "OPTIONS":
			reply = "Public: DESCRIBE, SETUP, PLAY, TEARDOWN\r\n\r\n"
		case "DESCRIBE":
			const sdp = "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=Camera\r\nt=0 0\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=control:trackID=0\r\n"
			reply = fmt.Sprintf("Content-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s", len(sdp), sdp)
		case "SETUP":
			reply = "Session: 1234\r\nTransport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n\r\n"
		case "PLAY":
			reply = "Session: 1234\r\n\r\n"
		default:
			t.Fatalf("unexpected method %q", method)
		}
		if _, err := fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n%s", seq, reply); err != nil {
			t.Fatal(err)
		}
		if method == "PLAY" {
			break
		}
	}
}

func sendTestIDR(t *testing.T, c net.Conn, sequence int) {
	t.Helper()
	packet := rtp.Packet{
		Header: rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: uint16(sequence),
			Timestamp: uint32(sequence * 45000), SSRC: 1, Marker: true},
		Payload: []byte{0x65, 1},
	}
	data, err := packet.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(append([]byte{'$', 0, 0, byte(len(data))}, data...)); err != nil {
		t.Fatal(err)
	}
}

func TestFirstVideoTiming(t *testing.T) {
	logs := captureSlog(t)
	_, conn, source := openVideoStream(t)
	waitFor := func(message string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !strings.Contains(logs.String(), message) {
			if time.Now().After(deadline) {
				t.Fatalf("missing %q in %s", message, logs)
			}
			time.Sleep(time.Millisecond)
		}
	}
	waitFor("RTSP connected")
	const event = "RTSP first video packet"
	if strings.Contains(logs.String(), event) {
		t.Fatal("PLAY was reported as video before a packet arrived")
	}
	time.Sleep(100 * time.Millisecond)
	for i := range 2 {
		sendTestIDR(t, conn, i)
	}
	waitFor(event)
	if !source.Connected() || strings.Count(logs.String(), event) != 1 {
		t.Fatalf("want one startup measurement per connection, got %s", logs)
	}
	elapsed := func(field string) time.Duration {
		t.Helper()
		_, value, ok := strings.Cut(logs.String(), field+"=")
		if !ok || len(strings.Fields(value)) == 0 {
			t.Fatalf("missing %s in %s", field, logs)
		}
		d, err := time.ParseDuration(strings.Fields(value)[0])
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	describe, setup, play := elapsed("describe_elapsed"), elapsed("setup_elapsed"), elapsed("play_elapsed")
	if describe <= 0 || describe > setup || setup > play || elapsed("first_video")-play < 100*time.Millisecond {
		t.Fatalf("wrong startup timeline for video delayed after PLAY: %s", logs)
	}
}

// Exercise the actual connection loop. A healthy camera that closes its TCP
// socket produces a read error even after a successful PLAY and video.
func TestReconnectAfterVideoLoss(t *testing.T) {
	ln, c, source := openVideoStream(t)
	for i := range 12 {
		sendTestIDR(t, c, i)
		time.Sleep(500 * time.Millisecond)
	}
	if !source.Connected() || len(source.LatestVideoGOP()) == 0 {
		t.Fatal("camera did not establish a video stream")
	}
	start := time.Now()
	_ = c.Close()
	if err := ln.SetDeadline(start.Add(6 * time.Second)); err != nil {
		t.Fatal(err)
	}
	next, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	gap := time.Since(start)
	start = time.Now()
	_ = next.Close()
	t.Logf("reconnected after %v", gap)
	if gap < 500*time.Millisecond || gap >= 2*time.Second || source.Reconnects() != 1 {
		t.Fatalf("expected one jittered quick reconnect, got %d after %v", source.Reconnects(), gap)
	}

	// The retry failed before PLAY. Its replacement must use the normal
	// initial wait, even though the previous connection delivered video.
	if err := ln.SetDeadline(start.Add(7 * time.Second)); err != nil {
		t.Fatal(err)
	}
	last, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer last.Close()
	if elapsed := time.Since(start); elapsed < 2500*time.Millisecond {
		t.Fatalf("failed handshake retried too quickly after %v", elapsed)
	}
}
