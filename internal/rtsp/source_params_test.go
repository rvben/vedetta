package rtsp

import (
	"bytes"
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/sdpunmarshaler"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/pion/rtp"
)

func describeH264(s *Source, sps, pps []byte) {
	s.extractTracks(&description.Session{Medias: []*description.Media{{
		Type:    description.MediaTypeVideo,
		Formats: []format.Format{&format.H264{PayloadTyp: 96, SPS: sps, PPS: pps}},
	}}}, nil)
}

func TestVideoTrackSnapshotWhileLearningParameters(t *testing.T) {
	s := NewSource("rtsp://camera.invalid/stream")
	describeH264(s, nil, nil)
	initial := s.VideoTrack()
	sps := []byte{0x67, 0x64, 0, 0x29}
	s.fanOutVideo(&rtp.Packet{Payload: sps})
	partial := s.VideoTrack()
	pps := []byte{0x68, 0xee}
	s.fanOutVideo(&rtp.Packet{Payload: pps})
	// The RTSP client can reuse both payloads after fan-out returns.
	clear(sps)
	clear(pps)
	if len(initial.SPS) != 0 || len(initial.PPS) != 0 || len(partial.SPS) != 4 || len(partial.PPS) != 0 {
		t.Fatal("in-band learning changed a track already handed to a consumer")
	}
	complete := s.VideoTrack()
	s.notifyDisconnect()
	if !bytes.Equal(complete.SPS, []byte{0x67, 0x64, 0, 0x29}) || !bytes.Equal(complete.PPS, []byte{0x68, 0xee}) || complete.PayloadType != 96 {
		t.Fatalf("lost negotiated parameters on an existing snapshot: %+v", complete)
	}
	if cached := s.VideoTrack(); cached == nil || !bytes.Equal(cached.SPS, complete.SPS) || !bytes.Equal(cached.PPS, complete.PPS) {
		t.Fatal("consumers attaching during backoff lost the last known decoder parameters")
	}
}

func TestDescribeWakesRecorderBeforeInBandParameters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewSource("rtsp://camera.invalid/stream")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		viewer := make(chan bool, 1)
		recorder := make(chan *TrackInfo, 1)
		go func() { viewer <- s.WaitForVideoParams(ctx) }()
		go func() {
			video, _ := s.WaitForVideoTrack(ctx)
			recorder <- video
		}()
		synctest.Wait()
		describeH264(s, nil, nil)
		synctest.Wait()
		if len(recorder) != 1 || len(viewer) != 0 {
			t.Fatal("only the recorder should receive the incomplete SDP track")
		}
		if video := <-recorder; video == nil || video.Codec != "H264" || video.ClockRate != 90000 {
			t.Fatalf("unexpected video track: %+v", video)
		}
		s.fanOutVideo(&rtp.Packet{Payload: []byte{0x67, 0x64, 0, 0x29}})
		s.fanOutVideo(&rtp.Packet{Payload: []byte{0x68, 0xee}})
		synctest.Wait()
		if len(viewer) != 1 || !<-viewer {
			t.Fatal("viewer did not wake after the first SPS and PPS")
		}
	})
}

func TestWaitForVideoParamsAfterReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewSource("rtsp://camera.invalid/stream")
		describeH264(s, []byte{0x67, 0x42, 0, 0x1f}, []byte{0x68, 0xce})
		if !s.WaitForVideoParams(t.Context()) {
			t.Fatal("initial SDP should be ready")
		}
		s.notifyDisconnect()
		describeH264(s, nil, nil)

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		const viewers = 3
		ready := make(chan bool, viewers)
		for range viewers {
			go func() { ready <- s.WaitForVideoParams(ctx) }()
		}
		synctest.Wait()
		if len(ready) != 0 {
			t.Fatal("viewers accepted readiness from the previous connection")
		}
		sps := []byte{0x67, 0x64, 0, 0x29}
		s.fanOutVideo(&rtp.Packet{Payload: sps})
		synctest.Wait()
		if len(ready) != 0 {
			t.Fatal("SPS without a new PPS released viewers")
		}
		s.fanOutVideo(&rtp.Packet{Payload: []byte{0x68, 0xee}})
		for range viewers {
			if !<-ready {
				t.Fatal("viewer timed out waiting for the new pair")
			}
		}
		if vt := s.VideoTrack(); !bytes.Equal(vt.SPS, sps) || !bytes.Equal(vt.PPS, []byte{0x68, 0xee}) {
			t.Fatalf("unexpected reconnected track: %+v", vt)
		}
	})
}

func TestWaitForVideoParamsAcrossDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewSource("rtsp://camera.invalid/stream")
		describeH264(s, []byte{0x67, 0x42, 0, 0x1f}, []byte{0x68, 0xce})
		s.notifyDisconnect()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		canceled := make(chan bool, 1)
		waiting := make(chan bool, 1)
		go func() { canceled <- s.WaitForVideoParams(ctx) }()
		go func() { waiting <- s.WaitForVideoParams(t.Context()) }()
		synctest.Wait()
		cancel()
		if <-canceled {
			t.Fatal("disconnected source reported ready")
		}
		describeH264(s, nil, nil)
		s.notifyDisconnect()
		synctest.Wait()
		if len(waiting) != 0 {
			t.Fatal("incomplete connection released a waiting viewer")
		}
		describeH264(s, []byte{0x67, 0x64, 0, 0x29}, []byte{0x68, 0xee})
		if !<-waiting {
			t.Fatal("new SDP did not release a viewer waiting across reconnects")
		}
	})
}

func TestReconnectDropsTracksOmittedFromNewDescription(t *testing.T) {
	s := NewSource("rtsp://camera.invalid/stream")
	describeH264(s, []byte{0x67, 0x42, 0, 0x1f}, []byte{0x68, 0xce})
	s.SetAudioTrack(&TrackInfo{Codec: "PCMU", ClockRate: 8000})
	s.notifyDisconnect()
	describeH264(s, []byte{0x67, 0x64, 0, 0x29}, []byte{0x68, 0xee})
	if s.AudioTrack() != nil {
		t.Error("video-only SDP retained the previous audio track")
	}
	s.notifyDisconnect()
	s.extractTracks(&description.Session{}, nil)
	if s.VideoTrack() != nil {
		t.Error("SDP without H264 retained the previous video track")
	}
}

func TestWaitForVideoParamsRecoversFromShortSPS(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewSource("rtsp://camera.invalid/stream")
		describeH264(s, nil, nil)
		s.fanOutVideo(&rtp.Packet{Payload: []byte{0x67, 0x64}})
		s.fanOutVideo(&rtp.Packet{Payload: []byte{0x68, 0xee}})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if s.WaitForVideoParams(ctx) {
			t.Fatal("SPS without a profile-level-id reported ready")
		}
		s.fanOutVideo(&rtp.Packet{Payload: []byte{0x67, 0x64, 0, 0x29}})
		ctx, cancel = context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if !s.WaitForVideoParams(ctx) {
			t.Fatal("truncated SPS prevented learning a usable pair")
		}
	})
}

func TestAACExtensionTrack(t *testing.T) {
	s := NewSource("rtsp://camera.invalid/stream")
	f := &format.MPEG4Audio{PayloadTyp: 97, Config: &mpeg4audio.AudioSpecificConfig{
		Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 24000, ChannelConfig: 1,
		ExtensionType: mpeg4audio.ObjectTypeSBR, ExtensionSampleRate: 48000,
	}}
	s.extractTracks(&description.Session{Medias: []*description.Media{{
		Type: description.MediaTypeAudio, Formats: []format.Format{f},
	}}}, nil)
	if tr := s.AudioTrack(); tr == nil || tr.ClockRate != 24000 || tr.AACRTPRate != 48000 || tr.AACFormat != f {
		t.Fatalf("lost AAC core or extension clock for %s: %+v", f.RTPMap(), tr)
	}
}

func TestAACImplicitExtensionTrack(t *testing.T) {
	body := []byte("v=0\r\no=- 1 1 IN IP4 192.0.2.1\r\ns=Camera\r\nt=0 0\r\n" +
		"m=video 0 RTP/AVP 97\r\na=rtpmap:97 H264/90000\r\n" +
		"m=audio 0 RTP/AVP 97\r\na=rtpmap:97 MPEG4-GENERIC/48000/1\r\n" +
		"a=fmtp:97 mode=AAC-hbr;config=1308;sizelength=13;indexlength=3;indexdeltalength=3\r\n")
	parsed, err := sdpunmarshaler.Unmarshal(body)
	if err != nil {
		t.Fatal(err)
	}
	var desc description.Session
	if err := desc.Unmarshal2(parsed); err != nil {
		t.Fatal(err)
	}
	s := NewSource("rtsp://camera.invalid/stream")
	s.extractTracks(&desc, body)
	if tr := s.AudioTrack(); tr == nil || tr.ClockRate != 24000 || tr.AACRTPRate != 48000 {
		t.Fatalf("want 24 kHz core and 48 kHz RTP clock, got %+v", tr)
	}
}
