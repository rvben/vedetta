package stream

import (
	"context"
	"sync"
	"testing"

	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/rtsp"
)

func mseRig(t *testing.T) (*MSEManager, *rtsp.Source, string) {
	t.Helper()
	silenceRepublisherLogs(t)

	const url = "rtsp://192.0.2.20:554/main"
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

	m := NewMSEManager(hub, nil, nil)
	t.Cleanup(m.Close)
	return m, source, url
}

// A hand-built viewer. close() only closes the done channel, so a viewer needs
// no WebSocket to observe whether the manager disconnected it.
func newTestViewer() *mseClient {
	return &mseClient{ch: make(chan []byte, 1), done: make(chan struct{})}
}

func viewerWasDisconnected(c *mseClient) bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// getOrCreateConsumer replaces a consumer the Source detached, which is right,
// but the viewers already watching through it were left behind: still holding
// an open WebSocket, still inside the old consumer's client list, and attached
// to nothing. writePump keeps pinging, so the connection never drops, and the
// browser has no reason to reconnect. The picture simply freezes for as long as
// the tab stays open.
//
// Closing them turns that into the one thing the client already handles: an
// onclose, which reconnects and lands on the live consumer.
func TestReplacingADetachedConsumerDisconnectsItsViewers(t *testing.T) {
	m, source, url := mseRig(t)

	first := m.getOrCreateConsumer("cam1", url)
	viewer := newTestViewer()
	first.addClient(viewer)

	// The state Source.deliver leaves behind after recovering a consumer panic.
	source.RemoveConsumer(first)

	second := m.getOrCreateConsumer("cam1", url)
	if second == first {
		t.Fatal("the detached consumer was reused, so this test proves nothing")
	}

	if !viewerWasDisconnected(viewer) {
		t.Fatal("the viewer was left on the replaced consumer: its WebSocket stays open " +
			"and its video is frozen for as long as the tab is")
	}
}

// The accepting bound: a live consumer is returned as it is, and its viewers
// keep watching. Disconnecting on every request would drop every viewer each
// time another one connects.
func TestASecondViewerDoesNotDisconnectTheFirst(t *testing.T) {
	m, _, url := mseRig(t)

	first := m.getOrCreateConsumer("cam1", url)
	viewer := newTestViewer()
	first.addClient(viewer)

	if again := m.getOrCreateConsumer("cam1", url); again != first {
		t.Fatal("an attached consumer was replaced")
	}
	if viewerWasDisconnected(viewer) {
		t.Fatal("an existing viewer was disconnected by another viewer connecting")
	}
}

// A page can open before the camera answers. The source has no tracks then, and
// the consumer made for that viewer cannot decode what arrives later. Its
// viewer has to come back for one that can.
func TestViewerWhoJoinedBeforeTheTracksComesBack(t *testing.T) {
	for _, tc := range []struct {
		name   string
		arrive func(m *MSEManager, source *rtsp.Source, url string, packet *rtp.Packet)
	}{
		{"with the first packet", func(_ *MSEManager, source *rtsp.Source, _ string, packet *rtp.Packet) {
			source.SimulateVideoRTPForTest(packet)
		}},
		{"with the next viewer", func(m *MSEManager, _ *rtsp.Source, url string, _ *rtp.Packet) {
			m.getOrCreateConsumer("cam1", url)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, source, url := mseRig(t)
			source.SetVideoTrack(nil)
			viewer := newTestViewer()
			m.getOrCreateConsumer("cam1", url).addClient(viewer)
			packets := idrPackets(t)

			// Not a keyframe: the source learns the track from one of those.
			source.SimulateVideoRTPForTest(packets[len(packets)-1])
			if viewerWasDisconnected(viewer) {
				t.Fatal("the viewer was disconnected before there was anything to come back for")
			}
			source.SetVideoTrack(&rtsp.TrackInfo{Codec: "H264", IsVideo: true, SPS: seiTestSPS, PPS: seiTestPPS})
			tc.arrive(m, source, url, packets[0])
			if !viewerWasDisconnected(viewer) {
				t.Fatal("the viewer stays on a consumer that never sends a picture")
			}

			again := newTestViewer()
			codec := m.getOrCreateConsumer("cam1", url).addClient(again)
			if want := fmp4CodecString(seiTestSPS, nil); codec != want {
				t.Errorf("codec %q, want %q", codec, want)
			}
			for _, packet := range packets {
				source.SimulateVideoRTPForTest(packet)
			}
			if viewerWasDisconnected(again) {
				t.Error("the viewer was disconnected again")
			}
			if len(again.ch) == 0 {
				t.Error("the viewer got no video")
			}
		})
	}
}

// A viewer can be handed the consumer just before it is replaced, and join it
// just after.
func TestViewerWhoJoinsAReplacedConsumerComesBack(t *testing.T) {
	m, source, url := mseRig(t)
	source.SetVideoTrack(nil)
	first := m.getOrCreateConsumer("cam1", url)
	source.SetVideoTrack(&rtsp.TrackInfo{Codec: "H264", IsVideo: true, SPS: seiTestSPS, PPS: seiTestPPS})
	if m.getOrCreateConsumer("cam1", url) == first {
		t.Fatal("the consumer without a track was kept")
	}
	viewer := newTestViewer()
	first.addClient(viewer)
	if !viewerWasDisconnected(viewer) {
		t.Fatal("the viewer stays on a consumer that never sends a picture")
	}
}

// The browser can leave at the moment the consumer sends its viewers away.
// Closing a channel twice ends the process.
func TestViewerCanLeaveWhileItIsDisconnected(t *testing.T) {
	for range 20000 {
		viewer := newTestViewer()
		mc := &mseConsumer{clients: []*mseClient{viewer}}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, leave := range []func(){viewer.close, mc.disconnectAll} {
			wg.Go(func() {
				<-start
				leave()
			})
		}
		close(start)
		wg.Wait()
		if !viewerWasDisconnected(viewer) {
			t.Fatal("the viewer is still connected")
		}
	}
}

// A track that cannot be decoded stays that way. Its viewer is not sent round
// in circles.
func TestViewerOfAnUnusableTrackIsNotDisconnected(t *testing.T) {
	for name, track := range map[string]*rtsp.TrackInfo{
		"H.265":                   {Codec: "H265", IsVideo: true},
		"H.264 without a decoder": {Codec: "H264", IsVideo: true, SPS: seiTestSPS, PPS: seiTestPPS},
	} {
		t.Run(name, func(t *testing.T) {
			m, source, url := mseRig(t)
			source.SetVideoTrack(track)
			consumer := m.getOrCreateConsumer("cam1", url)
			consumer.h264Decoder = nil
			viewer := newTestViewer()
			consumer.addClient(viewer)
			for _, packet := range idrPackets(t) {
				source.SimulateVideoRTPForTest(packet)
			}
			if m.getOrCreateConsumer("cam1", url) != consumer {
				t.Error("the consumer was replaced")
			}
			if viewerWasDisconnected(viewer) {
				t.Error("the viewer was disconnected")
			}
		})
	}
}

// idrPackets returns the packets of a keyframe and the frames after it.
func idrPackets(t *testing.T) []*rtp.Packet {
	t.Helper()
	enc := seiTestEncoder(t)
	packets := encodeAU(t, enc, [][]byte{seiTestSPS, seiTestPPS, seiTestIDR}, 90000)
	for i := range uint32(3) {
		packets = append(packets, encodeAU(t, enc, [][]byte{seiTestP}, 93000+3000*i)...)
	}
	return packets
}
