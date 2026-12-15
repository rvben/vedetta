package stream

import (
	"context"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/rtsp"
)

func silenceRepublisherLogs(t testing.TB) {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
}

// republisherRig starts a republisher for one camera whose source already has a
// video track, so Start attaches a consumer the way it does in production.
func republisherRig(t testing.TB, interval time.Duration) (*RTSPServer, *rtsp.Source, *cameraStream) {
	t.Helper()
	return startRepublisherRig(t, interval, nil)
}

func startRepublisherRig(t testing.TB, interval time.Duration, listen func(string, string) (net.Listener, error)) (*RTSPServer, *rtsp.Source, *cameraStream) {
	t.Helper()
	silenceRepublisherLogs(t)

	const url = "rtsp://192.0.2.10:554/main"

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	hub := rtsp.NewHub(ctx)

	source := rtsp.NewSource(url)
	source.SetVideoTrack(&rtsp.TrackInfo{
		Codec:       "H264",
		ClockRate:   90000,
		IsVideo:     true,
		PayloadType: 96,
		SPS:         []byte{0x67, 0x42, 0x00, 0x0a, 0xf8, 0x41, 0xa2},
		PPS:         []byte{0x68, 0xce, 0x38, 0x80},
	})
	hub.SetSourceForTest(url, source)

	rs := NewRTSPServer(hub, config.RTSPServerConfig{Enabled: true}, nil,
		[]config.CameraConfig{{Name: "cam1", URL: url}})
	// A loopback port, and no UDP listeners, so parallel packages do not fight
	// over the fixed ports the production config uses.
	rs.server.RTSPAddress = "127.0.0.1:0"
	rs.server.UDPRTPAddress = ""
	rs.server.UDPRTCPAddress = ""
	rs.server.Listen = listen
	rs.reattachInterval = interval

	if err := rs.Start(); err != nil {
		t.Fatalf("start republisher: %v", err)
	}
	t.Cleanup(rs.Close)

	cs, ok := rs.cameras["cam1"]
	if !ok {
		t.Fatal("camera was not registered")
	}
	if source.ConsumerCount() != 1 {
		t.Fatalf("consumers after start = %d, want 1", source.ConsumerCount())
	}
	return rs, source, cs
}

func videoRTP(seq uint16) *rtp.Packet {
	return &rtp.Packet{
		Header: rtp.Header{
			Version: 2, PayloadType: 96, SequenceNumber: seq,
			Timestamp: uint32(seq) * 3000, SSRC: 0x1234, Marker: true,
		},
		// A single NAL unit packet carrying a non-IDR slice.
		Payload: []byte{0x41, 0x9a, 0x00, 0x01},
	}
}

// Source.deliver detaches a consumer whose callback panicked, leaving the owner
// to reattach. The republisher never did. Its recovery on reconnect cannot
// help: initLateCamera re-initializes only while cs.stream is nil, and a
// detached consumer leaves the stream in place, so DESCRIBE keeps returning it
// and a client negotiates successfully onto a stream that is permanently
// silent. That is worse than an error, because nothing reports a fault.
func TestRepublishedStreamRecoversAfterTheSourceDetachesIt(t *testing.T) {
	rs, source, cs := republisherRig(t, 5*time.Millisecond)

	cs.mu.RLock()
	first := cs.consumer
	cs.mu.RUnlock()

	// The state deliver leaves behind after it recovers a consumer panic.
	source.RemoveConsumer(first)

	// The failure is invisible from the client's side: the stream is still
	// advertised, so nothing upstream will ever trigger a re-init.
	resp, stream, err := rs.OnDescribe(&gortsplib.ServerHandlerOnDescribeCtx{
		Path:    "/cam1",
		Request: &base.Request{},
	})
	if err != nil {
		t.Fatalf("OnDescribe: %v", err)
	}
	if resp.StatusCode != base.StatusOK || stream == nil {
		t.Fatalf("DESCRIBE after detach = %d (stream %v), want 200 with a stream: "+
			"the premise is that this failure is invisible to clients", resp.StatusCode, stream != nil)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if source.ConsumerCount() == 1 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if source.ConsumerCount() != 1 {
		t.Fatalf("consumers = %d, want 1: the republished stream stays silent forever", source.ConsumerCount())
	}

	cs.mu.RLock()
	next := cs.consumer
	cs.mu.RUnlock()
	if next == first {
		t.Fatal("the detached consumer was re-registered: its decoder state is where the panic happened")
	}
	if !source.HasConsumer(next) {
		t.Fatal("cameraStream tracks a consumer the source does not have")
	}

	// The replacement has to actually publish, not merely be registered.
	source.SimulateVideoRTPForTest(videoRTP(1))
}

// The accepting bound: an attached consumer is left exactly as it is, so the
// check cannot churn a working stream. A rebuild would reset the H264
// depacketizer mid-GOP and drop frames for every connected client.
func TestRepublishedStreamSurvivesTicksWhileAttached(t *testing.T) {
	_, source, cs := republisherRig(t, 2*time.Millisecond)

	cs.mu.RLock()
	first := cs.consumer
	cs.mu.RUnlock()

	time.Sleep(60 * time.Millisecond)

	cs.mu.RLock()
	still := cs.consumer
	cs.mu.RUnlock()
	if still != first {
		t.Fatal("an attached consumer was replaced")
	}
	if source.ConsumerCount() != 1 {
		t.Fatalf("consumers = %d, want 1: the check registered a duplicate", source.ConsumerCount())
	}
}

// A camera whose source had no tracks at startup has no consumer at all. That
// is OnDescribe's late-init case, not a detach, and the check must leave it
// alone rather than treat nil as something to rebuild from.
func TestRepublisherIgnoresACameraThatWasNeverInitialized(t *testing.T) {
	silenceRepublisherLogs(t)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	hub := rtsp.NewHub(ctx)

	const url = "rtsp://192.0.2.11:554/main"
	hub.SetSourceForTest(url, rtsp.NewSource(url))

	rs := NewRTSPServer(hub, config.RTSPServerConfig{Enabled: true}, nil,
		[]config.CameraConfig{{Name: "late", URL: url}})
	rs.server.RTSPAddress = "127.0.0.1:0"
	rs.server.UDPRTPAddress = ""
	rs.server.UDPRTCPAddress = ""
	rs.reattachInterval = 2 * time.Millisecond

	if err := rs.Start(); err != nil {
		t.Fatalf("start republisher: %v", err)
	}
	t.Cleanup(rs.Close)

	cs := rs.cameras["late"]
	cs.mu.RLock()
	consumer := cs.consumer
	cs.mu.RUnlock()
	if consumer != nil {
		t.Fatal("a source with no tracks must not produce a consumer, or this test proves nothing")
	}

	// Long enough for many ticks. The failure mode is a panic on the reattach
	// goroutine, which takes the process down rather than failing a check.
	time.Sleep(60 * time.Millisecond)

	cs.mu.RLock()
	consumer = cs.consumer
	cs.mu.RUnlock()
	if consumer != nil {
		t.Fatal("the check invented a consumer for an uninitialized camera")
	}
}

// Count writes at the server boundary. The library only counts packets
// delivered to real sockets, even though it marshals every write.
type countingPublisher struct {
	*gortsplib.ServerStream
	writes int
}

func (p *countingPublisher) WritePacketRTP(m *description.Media, pkt *rtp.Packet) error {
	p.writes++
	return p.ServerStream.WritePacketRTP(m, pkt)
}

func countPublisherWrites(cs *cameraStream) *countingPublisher {
	p := &countingPublisher{ServerStream: cs.stream}
	cs.consumer.stream = p
	return p
}

func setupViewer(t testing.TB, rs *RTSPServer, session *gortsplib.ServerSession) {
	t.Helper()
	resp, _, err := rs.OnSetup(&gortsplib.ServerHandlerOnSetupCtx{Session: session, Path: "/cam1/trackID=0", Request: &base.Request{}})
	if err != nil || resp.StatusCode != base.StatusOK {
		t.Fatalf("SETUP: %v, %v", resp, err)
	}
}

func TestRepublisherOnlyPacketizesForViewers(t *testing.T) {
	rs, source, cs := republisherRig(t, time.Hour)
	out := countPublisherWrites(cs)
	var seq uint16
	check := func(want bool) {
		t.Helper()
		before := out.writes
		for range 3 {
			seq++
			source.SimulateVideoRTPForTest(videoRTP(seq))
		}
		if sent := out.writes - before; (sent > 0) != want {
			t.Fatalf("published %d packets, expected active=%v", sent, want)
		}
	}
	check(false)
	a, b := &gortsplib.ServerSession{}, &gortsplib.ServerSession{}
	setupViewer(t, rs, a)
	setupViewer(t, rs, a)
	setupViewer(t, rs, b)
	check(true)
	rs.OnSessionClose(&gortsplib.ServerHandlerOnSessionCloseCtx{Session: a})
	source.RemoveConsumer(cs.consumer)
	rs.reattachDetached()
	check(true)
	rs.OnSessionClose(&gortsplib.ServerHandlerOnSessionCloseCtx{Session: b})
	check(false)
	setupViewer(t, rs, &gortsplib.ServerSession{})
	check(true)
}

func BenchmarkRepublish(b *testing.B) {
	for _, name := range []string{"idle", "watching"} {
		b.Run(name, func(b *testing.B) {
			rs, source, cs := republisherRig(b, time.Hour)
			out := countPublisherWrites(cs)
			if name == "watching" {
				setupViewer(b, rs, &gortsplib.ServerSession{})
			}
			p := videoRTP(0)
			p.Payload = make([]byte, 1200)
			p.Payload[0] = 0x7c
			b.SetBytes(16 * 1198)
			b.ReportAllocs()
			for b.Loop() {
				p.Timestamp += 3000
				for i := range 16 {
					p.SequenceNumber++
					p.Payload[1] = 1
					if i == 0 {
						p.Payload[1] |= 0x80
					}
					p.Marker = i == 15
					if p.Marker {
						p.Payload[1] |= 0x40
					}
					source.SimulateVideoRTPForTest(p)
				}
			}
			if name == "watching" && b.N > 1 && out.writes == 0 {
				b.Fatal("no published packets")
			}
		})
	}
}

// For passthrough tracks, the camera advances the sequence numbers even
// while idle. The server needs those packets to populate RTP-Info on PLAY.
func TestRepublisherKeepsPassthroughSequenceCurrent(t *testing.T) {
	stream, video, audio := newTestServerStream(t)
	p := &countingPublisher{ServerStream: stream}
	cs := &cameraStream{}
	c := &rtspServerConsumer{stream: p, viewers: &cs.viewers, videoMedia: video, audioMedia: audio, videoPT: 96, audioPT: 0}
	c.OnVideoRTP(videoRTP(11))
	c.OnAudioRTP(videoRTP(12))
	if p.writes != 2 {
		t.Fatalf("passed through %d packets while idle, want both", p.writes)
	}
}

// A TCP writer can be descheduled for the duration of a single encoder
// burst. Hold the first interleaved write until the whole picture is queued.
type burstListener struct {
	net.Listener
	release <-chan struct{}
}

func (l burstListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return burstConn{conn, l.release}, nil
}

type burstConn struct {
	net.Conn
	release <-chan struct{}
}

func (c burstConn) Write(data []byte) (int, error) {
	if len(data) > 0 && data[0] == '$' {
		<-c.release
	}
	return c.Conn.Write(data)
}

func TestRepublisherDeliversLargeKeyframeBurst(t *testing.T) {
	release := make(chan struct{})
	var addr string
	_, src, _ := startRepublisherRig(t, time.Hour, func(network, address string) (net.Listener, error) {
		l, err := net.Listen(network, address)
		if err != nil {
			return nil, err
		}
		addr = l.Addr().String()
		return burstListener{l, release}, nil
	})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	u, err := base.ParseURL("rtsp://" + addr + "/cam1")
	if err != nil {
		t.Fatal(err)
	}
	protocol := gortsplib.ProtocolTCP
	client := &gortsplib.Client{Scheme: u.Scheme, Host: u.Host, Protocol: &protocol}
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	desc, _, err := client.Describe(u)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SetupAll(desc.BaseURL, desc.Medias); err != nil {
		t.Fatal(err)
	}
	var video *format.H264
	media := desc.FindFormat(&video)
	if media == nil {
		t.Fatal("no H264 track")
	}
	decoder, err := video.CreateDecoder()
	if err != nil {
		t.Fatal(err)
	}
	sizes := make(chan int, 2)
	client.OnPacketRTP(media, video, func(pkt *rtp.Packet) {
		if au, err := decoder.Decode(pkt); err == nil && len(au) > 0 {
			sizes <- len(au[0])
		}
	})
	if _, err := client.Play(nil); err != nil {
		t.Fatal(err)
	}

	// 480 input fragments form a 562 KiB IDR. Repacketizing releases
	// the entire picture in one call when the next timestamp arrives.
	const fragments = 480
	for i := range fragments {
		p := videoRTP(uint16(i + 1))
		p.Timestamp = 3000
		p.Payload = make([]byte, 1200)
		p.Payload[0], p.Payload[1] = 0x7c, 5
		if i == 0 {
			p.Payload[1] |= 0x80
		}
		p.Marker = i == fragments-1
		if p.Marker {
			p.Payload[1] |= 0x40
		}
		src.SimulateVideoRTPForTest(p)
	}
	src.SimulateVideoRTPForTest(videoRTP(fragments + 1))
	unblock()
	select {
	case n := <-sizes:
		if n != 1+fragments*1198 {
			t.Fatalf("incomplete IDR, got %d bytes", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reader could not reconstruct the keyframe after the burst")
	}
}
