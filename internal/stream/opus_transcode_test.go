package stream

import (
	"errors"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"github.com/rvben/vedetta/internal/aac"
	"github.com/rvben/vedetta/internal/rtsp"
)

func aacTrack(rate int) *rtsp.TrackInfo {
	return &rtsp.TrackInfo{
		Codec: "AAC", ClockRate: rate, AACRTPRate: rate, ChannelCount: 1,
		AACFormat: &format.MPEG4Audio{
			PayloadTyp: 97, SizeLength: 13, IndexLength: 3, IndexDeltaLength: 3,
			Config: &mpeg4audio.AudioSpecificConfig{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: rate, ChannelConfig: 1},
		},
	}
}

// aacPacket packs access units into one RTP packet (RFC 3640, AAC-hbr).
func aacPacket(ts uint32, aus ...[]byte) *rtp.Packet {
	payload := []byte{0, byte(16 * len(aus))}
	for _, au := range aus {
		payload = append(payload, byte(len(au)>>5), byte(len(au)<<3))
	}
	for _, au := range aus {
		payload = append(payload, au...)
	}
	return &rtp.Packet{Header: rtp.Header{Version: 2, Marker: true, Timestamp: ts}, Payload: payload}
}

// fakeCodecs replaces the native codecs. Every access unit decodes to 1024
// samples, except one starting with 0xEE, which fails.
type fakeCodecs struct {
	rate         int
	pcm          []int16 // everything handed to the encoder
	decs, encs   int     // created
	open, frames int
}

type fakeAACDecoder struct{ f *fakeCodecs }

func (d fakeAACDecoder) Decode(au []byte) ([]int16, int, error) {
	if au[0] == 0xEE {
		return nil, 0, errors.New("damaged")
	}
	return make([]int16, 1024), d.f.rate, nil
}
func (d fakeAACDecoder) Close() { d.f.open-- }

type fakeOpusEncoder struct{ f *fakeCodecs }

func (e fakeOpusEncoder) Encode(pcm []int16) ([]byte, error) {
	e.f.pcm = append(e.f.pcm, pcm...)
	e.f.frames++
	return []byte{byte(e.f.frames)}, nil
}
func (e fakeOpusEncoder) Close() { e.f.open-- }

func useFakeCodecs(t *testing.T, rate int, realDecoder bool) *fakeCodecs {
	t.Helper()
	f := &fakeCodecs{rate: rate}
	oldDec, oldEnc := newAACDecoder, newOpusEncoder
	t.Cleanup(func() { newAACDecoder, newOpusEncoder = oldDec, oldEnc })
	if !realDecoder {
		newAACDecoder = func([]byte) (aac.Decoder, error) { f.decs++; f.open++; return fakeAACDecoder{f}, nil }
	}
	newOpusEncoder = func(int) (opusEncoder, error) { f.encs++; f.open++; return fakeOpusEncoder{f}, nil }
	return f
}

func transcoderFor(at *rtsp.TrackInfo) *opusTranscoder {
	return &opusTranscoder{cameraName: "cam", track: func() *rtsp.TrackInfo { return at }}
}

func timestamps(pkts []*rtp.Packet) (ts []uint32) {
	for _, p := range pkts {
		ts = append(ts, p.Timestamp)
	}
	return ts
}

func toneLevel(pcm []int16, rate int, freq float64) float64 {
	var re, im float64
	for i, s := range pcm {
		w := 2 * math.Pi * freq * float64(i) / float64(rate)
		re += float64(s) * math.Cos(w)
		im += float64(s) * math.Sin(w)
	}
	return 2 * math.Hypot(re, im) / float64(len(pcm))
}

func requireAAC(t *testing.T, rate int) aacEncoder {
	t.Helper()
	enc, err := newAACEncoder(rate, 1)
	if err != nil {
		if os.Getenv("VEDETTA_REQUIRE_AAC") == "1" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	t.Cleanup(enc.Close)
	return enc
}

func toneAUs(t *testing.T, rate int) [][]byte {
	t.Helper()
	pcm := make([]int16, rate)
	for i := range pcm {
		pcm[i] = int16(16000 * math.Sin(2*math.Pi*1000*float64(i)/float64(rate)))
	}
	aus, err := requireAAC(t, rate).Encode(pcm)
	if err != nil {
		t.Fatal(err)
	}
	return aus
}

// Real AAC must reach the encoder as the same sound at a rate Opus accepts,
// with packets exactly 20 ms apart.
func TestOpusTranscodePreservesSound(t *testing.T) {
	for _, tc := range []struct{ rate, encRate int }{{16000, 16000}, {44100, 48000}, {32000, 48000}} {
		aus := toneAUs(t, tc.rate)
		f := useFakeCodecs(t, tc.rate, true)
		tr := transcoderFor(aacTrack(tc.rate))
		var pkts []*rtp.Packet
		for i, au := range aus {
			pkts = append(pkts, tr.transcode(aacPacket(uint32(i*1024), au))...)
		}
		tr.close()
		want := len(aus) * 1024 * 50 / tc.rate
		if len(pkts) < want-1 || len(pkts) > want {
			t.Errorf("%d Hz: %d packets, want %d", tc.rate, len(pkts), want)
		}
		for i, ts := range timestamps(pkts) {
			if ts != uint32(i*960) {
				t.Fatalf("%d Hz: packet %d at %d, want %d", tc.rate, i, ts, i*960)
			}
		}
		pcm := f.pcm[len(f.pcm)/2:]
		if l := toneLevel(pcm, tc.encRate, 1000); l < 14000 || l > 18000 {
			t.Errorf("%d Hz: 1 kHz amplitude %.0f, want about 16000", tc.rate, l)
		}
	}
}

func TestOpusTranscodeClock(t *testing.T) {
	// 1024 samples at 48 kHz make one packet plus 64 samples.
	const au = 1024
	for _, tc := range []struct {
		name   string
		second uint32 // camera timestamp of the second packet
		want   uint32 // resulting Opus timestamp
	}{
		{"consecutive", au, 960},
		{"jitter is not a gap", au + au/2, 960},
		{"early packet", au / 2, 960},
		{"lost access unit", 2 * au, 960 + au},
		{"four lost", 5 * au, 960 + 4*au},
		{"camera clock jumped ahead", 48000 * 60, 960},
		{"camera clock jumped back", 0x90000000, 960},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useFakeCodecs(t, 48000, false)
			tr := transcoderFor(aacTrack(48000))
			// A base near the top of the range makes every case cross the wrap.
			const base = math.MaxUint32 - 500
			got := append(tr.transcode(aacPacket(base, []byte{1})), tr.transcode(aacPacket(base+tc.second, []byte{1}))...)
			if len(got) != 2 || got[0].Timestamp != 0 || got[1].Timestamp != tc.want {
				t.Fatalf("timestamps %v, want [0 %d]", timestamps(got), tc.want)
			}
		})
	}

	t.Run("damaged access unit inside a packet", func(t *testing.T) {
		useFakeCodecs(t, 48000, false)
		tr := transcoderFor(aacTrack(48000))
		got := tr.transcode(aacPacket(0, []byte{1}, []byte{0xEE}, []byte{1}))
		if len(got) != 2 || got[1].Timestamp != 960+au {
			t.Fatalf("timestamps %v, want [0 %d]", timestamps(got), 960+au)
		}
	})

	t.Run("transport clock differs from the decoded rate", func(t *testing.T) {
		useFakeCodecs(t, 48000, false)
		at := aacTrack(24000)
		at.AACRTPRate = 24000
		tr := transcoderFor(at)
		got := append(tr.transcode(aacPacket(0, []byte{1})), tr.transcode(aacPacket(au, []byte{1}))...)
		// Each unit lasts 512 ticks, so one whole unit is missing.
		if len(got) != 2 || got[1].Timestamp != 960+au {
			t.Fatalf("timestamps %v, want [0 %d]", timestamps(got), 960+au)
		}
	})
}

func TestOpusTranscodeAcrossReconnects(t *testing.T) {
	f := useFakeCodecs(t, 48000, false)
	at := aacTrack(48000)
	tr := &opusTranscoder{cameraName: "cam", track: func() *rtsp.TrackInfo { return at }}
	pkt := aacPacket(7, []byte{1})
	original := pkt.Clone()
	if got := tr.transcode(pkt); len(got) != 1 {
		t.Fatalf("got %d packets", len(got))
	}
	if pkt.Timestamp != original.Timestamp || string(pkt.Payload) != string(original.Payload) {
		t.Error("the packet shared with other consumers was modified")
	}

	tr.reset()
	if f.open != 0 {
		t.Errorf("%d codecs still open after a disconnect", f.open)
	}
	f.rate = 16000
	at = aacTrack(16000)
	got := tr.transcode(aacPacket(900000, []byte{1}))
	if want := []uint32{960, 1920, 2880}; len(got) != 3 || got[0].Timestamp != want[0] || got[2].Timestamp != want[2] {
		t.Fatalf("timestamps after reconnect %v, want %v", timestamps(got), want)
	}

	tr.reset()
	decs := f.decs
	at = &rtsp.TrackInfo{Codec: "PCMU"}
	for range 3 {
		if got := tr.transcode(pkt); got != nil {
			t.Fatal("a camera that switched to G.711 must not be decoded as AAC")
		}
	}
	f.rate = 48000
	at = aacTrack(48000)
	if tr.transcode(pkt) != nil || f.decs != decs {
		t.Error("a failed conversion must wait for the camera to reconnect")
	}
	tr.reset()
	if len(tr.transcode(pkt)) != 1 {
		t.Error("sound must return after the camera reconnects")
	}

	tr.close()
	if f.open != 0 {
		t.Errorf("%d codecs leaked", f.open)
	}
	if tr.transcode(pkt) != nil || f.open != 0 {
		t.Error("a late packet reopened the codecs")
	}
}

// All viewers of a camera share one conversion, and it ends with the last one.
func TestWebrtcConsumerSharesConversion(t *testing.T) {
	f := useFakeCodecs(t, 48000, false)
	hub := rtsp.NewHub(t.Context())
	defer hub.Close()
	const url = "rtsp://camera.invalid/stream"
	src := rtsp.NewSource(url)
	hub.SetSourceForTest(url, src)
	src.SetAudioTrack(aacTrack(48000))
	sm := NewStreamManager(hub, nil)
	defer sm.Close()
	wc := sm.getOrCreateConsumer("cam", url)

	peer := func(opus bool) (*peerState, *fakeWriter) {
		w := &fakeWriter{}
		p := &peerState{audio: &trackState{track: w}, audioOpus: opus, keyframeSeen: true, transportReady: true}
		wc.addPeer(p)
		return p, w
	}
	pkt := aacPacket(0, []byte{1})

	raw, rawW := peer(false)
	src.SimulateAudioRTPForTest(pkt)
	if f.decs != 0 {
		t.Error("audio converted although no viewer needs it")
	}
	if got := rawW.snapshot(); len(got) != 1 || string(got[0].Payload) != string(pkt.Payload) {
		t.Errorf("passthrough viewer got %v", got)
	}

	a, aW := peer(true)
	b, bW := peer(true)
	src.SimulateAudioRTPForTest(pkt)
	if f.decs != 1 || f.frames != 1 {
		t.Errorf("%d decoders and %d encoded frames for two viewers, want 1 and 1", f.decs, f.frames)
	}
	for _, w := range []*fakeWriter{aW, bW} {
		if got := w.snapshot(); len(got) != 1 || string(got[0].Payload) != "\x01" {
			t.Errorf("Opus viewer got %v", got)
		}
	}
	src.SimulateReconnectForTest()

	for _, p := range []*peerState{raw, a, b} {
		src.SimulateAudioRTPForTest(pkt)
		wc.removePeer(p)
		sm.removeConsumerIfEmpty(url, wc)
	}
	if f.open != 0 {
		t.Errorf("%d codecs open with nobody watching", f.open)
	}
}

// offerAudio negotiates a browser-like viewer against an AAC camera.
func offerAudio(t *testing.T, onTrack func(*webrtc.TrackRemote)) (*rtsp.Source, string) {
	t.Helper()
	const url = "rtsp://camera.invalid/stream"
	hub := rtsp.NewHub(t.Context())
	t.Cleanup(hub.Close)
	src := rtsp.NewSource(url)
	hub.SetSourceForTest(url, src)
	src.SetVideoTrack(h264Params())
	src.SetAudioTrack(aacTrack(16000))
	src.SimulateVideoRTPForTest(idrPacket(10, 1000))
	src.SimulateVideoRTPForTest(pPacket(11, 4000))
	src.SimulateVideoRTPForTest(pPacket(12, 7000))
	sm := NewStreamManager(hub, nil)
	t.Cleanup(sm.Close)
	client, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	client.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		onTrack(track)
	})
	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeAudio, webrtc.RTPCodecTypeVideo} {
		if _, err := client.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
			t.Fatal(err)
		}
	}
	offer, err := client.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gather := webrtc.GatheringCompletePromise(client)
	if err := client.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gather
	answer, err := sm.HandleOffer("cam", url, *client.LocalDescription())
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SetRemoteDescription(*answer); err != nil {
		t.Fatal(err)
	}
	_, audio, _ := strings.Cut(answer.SDP, "m=audio ")
	audio, _, _ = strings.Cut(audio, "m=video")
	return src, audio
}

func TestHandleOfferSendsAACCameraAsOpus(t *testing.T) {
	aus := toneAUs(t, 16000)
	if err := checkOpusTranscode(aacTrack(16000)); err != nil {
		if os.Getenv("VEDETTA_REQUIRE_OPUS") == "1" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	got := make(chan *rtp.Packet, 100)
	src, sdp := offerAudio(t, func(track *webrtc.TrackRemote) {
		if track.Kind() != webrtc.RTPCodecTypeAudio {
			return
		}
		for {
			pkt, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			select {
			case got <- pkt:
			default:
			}
		}
	})
	if strings.HasPrefix(sdp, "0 ") || !strings.Contains(strings.ToLower(sdp), "opus/48000/2") {
		t.Fatalf("answer does not offer Opus:\n%s", sdp)
	}

	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(10 * time.Second)
	var prev *rtp.Packet
	for sent, seen := 0, 0; seen < 5; {
		select {
		case <-tick.C:
			src.SimulateAudioRTPForTest(aacPacket(uint32(sent*1024), aus[sent%len(aus)]))
			sent++
		case pkt := <-got:
			// TOC bits: the top five select mode and frame size, then stereo, then
			// the frame count code. Mono, one frame.
			if pkt.Payload[0]&0x07 != 0 {
				t.Fatalf("unexpected Opus TOC byte %08b", pkt.Payload[0])
			}
			if prev != nil && pkt.SequenceNumber == prev.SequenceNumber+1 && pkt.Timestamp-prev.Timestamp != 960 {
				t.Fatalf("packets %d ticks apart, want 960", pkt.Timestamp-prev.Timestamp)
			}
			prev = pkt
			seen++
		case <-deadline:
			t.Fatalf("only %d Opus packets arrived", seen)
		}
	}
}

func TestHandleOfferWithoutCodecsKeepsVideo(t *testing.T) {
	for _, missing := range []string{"aac", "opus"} {
		f := useFakeCodecs(t, 16000, false)
		if missing == "aac" {
			newAACDecoder = func([]byte) (aac.Decoder, error) { return nil, errors.New("no libfdk-aac") }
		} else {
			newOpusEncoder = func(int) (opusEncoder, error) { return nil, errors.New("no libopus") }
		}
		video := make(chan struct{}, 1)
		_, sdp := offerAudio(t, func(track *webrtc.TrackRemote) {
			if track.Kind() == webrtc.RTPCodecTypeVideo {
				video <- struct{}{}
			}
		})
		select {
		case <-video:
		case <-time.After(10 * time.Second):
			t.Errorf("without %s: no video arrived", missing)
		}
		if strings.HasPrefix(sdp, "0 ") {
			t.Errorf("without %s: m=audio rejected, which breaks ICE for the video", missing)
		}
		if strings.Contains(strings.ToLower(sdp), "opus") {
			t.Errorf("without %s: the answer promises Opus", missing)
		}
		if f.open != 0 {
			t.Errorf("without %s: %d codecs leaked", missing, f.open)
		}
	}
}

func TestResamplerIsSeamlessAndClean(t *testing.T) {
	const n = 44100
	in := make([]int16, n)
	for i := range in {
		in[i] = int16(16000 * math.Sin(2*math.Pi*10000*float64(i)/n))
	}
	whole := newResampler(n, 48000).process(in)
	r := newResampler(n, 48000)
	var chunked []int16
	for i := 0; i < n; i += 777 {
		chunked = append(chunked, r.process(in[i:min(i+777, n)])...)
	}
	if len(whole) < 47900 || len(whole) > 48000 || len(chunked) != len(whole) {
		t.Fatalf("%d samples whole, %d in chunks, want just under 48000", len(whole), len(chunked))
	}
	for i := range whole {
		if whole[i] != chunked[i] {
			t.Fatalf("chunked output differs at sample %d", i)
		}
	}
	mid := whole[4800:43200]
	if l := toneLevel(mid, 48000, 10000); l < 15500 || l > 16500 {
		t.Errorf("10 kHz amplitude %.0f, want 16000", l)
	}
	// The image of 10 kHz around 44.1 kHz would fold back to 13.9 kHz.
	if l := toneLevel(mid, 48000, 13900); l > 50 {
		t.Errorf("image at 13.9 kHz has amplitude %.0f", l)
	}

	// Downsampling has to remove what the output cannot carry.
	for i := range in {
		in[i] = int16(16000 * math.Sin(2*math.Pi*30000*float64(i)/96000))
	}
	if l := toneLevel(newResampler(96000, 48000).process(in)[4800:19200], 48000, 18000); l > 50 {
		t.Errorf("30 kHz aliased to 18 kHz with amplitude %.0f", l)
	}
}
