package rtsp

import (
	"net"
	"sync"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/pion/rtp"
)

// cameraServer serves one stream the way a camera does.
type cameraServer struct {
	stream  *gortsplib.ServerStream
	playing chan struct{}
	once    sync.Once
}

func (s *cameraServer) OnDescribe(*gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return &base.Response{StatusCode: base.StatusOK}, s.stream, nil
}

func (s *cameraServer) OnSetup(*gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return &base.Response{StatusCode: base.StatusOK}, s.stream, nil
}

func (s *cameraServer) OnPlay(*gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	s.once.Do(func() { close(s.playing) })
	return &base.Response{StatusCode: base.StatusOK}, nil
}

type audioCollector struct {
	audio chan string
}

func (c *audioCollector) OnVideoRTP(*rtp.Packet)     {}
func (c *audioCollector) OnAudioRTP(pkt *rtp.Packet) { c.audio <- string(pkt.Payload) }
func (c *audioCollector) OnDisconnect()              {}

// ONVIF cameras can send what they detect along with the picture and sound, and
// some offer their sound twice. Consumers would play or forward it all as one
// sound track.
func TestOnlyTheAudioTrackIsDeliveredAsSound(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	handler := &cameraServer{playing: make(chan struct{})}
	server := &gortsplib.Server{Handler: handler, RTSPAddress: ln.Addr().String()}
	_ = ln.Close()
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	// Both sound tracks have the payload type that is fixed for this codec.
	newSound := func() *description.Media {
		return &description.Media{Type: description.MediaTypeAudio, Formats: []format.Format{&format.G711{MULaw: true, SampleRate: 8000, ChannelCount: 1}}}
	}
	otherSound, sound := newSound(), newSound()
	events := &format.Generic{PayloadTyp: 107, RTPMa: "vnd.onvif.metadata/90000"}
	if err := events.Init(); err != nil {
		t.Fatal(err)
	}
	metadata := &description.Media{Type: description.MediaTypeApplication, Formats: []format.Format{events}}
	handler.stream = &gortsplib.ServerStream{Server: server, Desc: &description.Session{Medias: []*description.Media{otherSound, sound, metadata}}}
	if err := handler.stream.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer handler.stream.Close()

	source := NewSource("rtsp://" + server.RTSPAddress + "/live")
	consumer := &audioCollector{audio: make(chan string, 16)}
	source.AddConsumer(consumer)
	go source.Connect(t.Context())
	select {
	case <-handler.playing:
	case <-time.After(10 * time.Second):
		t.Fatal("the source did not connect")
	}
	time.Sleep(100 * time.Millisecond)
	for _, sent := range []struct {
		media   *description.Media
		payload string
	}{{metadata, "metadata"}, {otherSound, "other sound"}, {sound, "sound"}} {
		pkt := &rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: sent.media.Formats[0].PayloadType()}, Payload: []byte(sent.payload)}
		if err := handler.stream.WritePacketRTP(sent.media, pkt); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case got := <-consumer.audio:
		if got != "sound" {
			t.Errorf("a packet of the %s arrived as sound", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no sound arrived")
	}
}
