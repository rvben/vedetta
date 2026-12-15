package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/rtsp"
	"github.com/rvben/vedetta/internal/stream"
)

// The browser is the WebRTC offerer, so its RTCPeerConnection ICE servers are
// not signaled by the server's answer - the client must fetch them. The
// privacy-first default means this endpoint returns an empty list (never a
// hardcoded public STUN), so a default install leaks no viewer IP to a third
// party.
func TestGetWebRTCICEServers_DefaultEmpty(t *testing.T) {
	srv, _ := newTestServer(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/streaming/ice-servers", nil)
	srv.GetWebRTCICEServers(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "stun.l.google.com") {
		t.Fatalf("default response must not advertise a public STUN server: %s", rec.Body.String())
	}
	var resp struct {
		ICEServers []config.ICEServerConfig `json:"ice_servers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v (body %s)", err, rec.Body.String())
	}
	if len(resp.ICEServers) != 0 {
		t.Fatalf("default ICE servers must be empty, got %+v", resp.ICEServers)
	}
	// Must serialize as [] not null so the browser can spread it directly.
	if !strings.Contains(rec.Body.String(), `"ice_servers":[]`) {
		t.Fatalf("empty list must serialize as [], got %s", rec.Body.String())
	}
}

func TestGetWebRTCICEServers_ReturnsConfigured(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.webrtcConfig = config.WebRTCConfig{ICEServers: []config.ICEServerConfig{
		{URLs: []string{"stun:stun.example.net:3478"}},
		{URLs: []string{"turn:turn.example.net:3478"}, Username: "u", Credential: "p"},
	}}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/streaming/ice-servers", nil)
	srv.GetWebRTCICEServers(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp struct {
		ICEServers []config.ICEServerConfig `json:"ice_servers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.ICEServers) != 2 {
		t.Fatalf("expected 2 ICE servers, got %d", len(resp.ICEServers))
	}
	if resp.ICEServers[0].URLs[0] != "stun:stun.example.net:3478" || resp.ICEServers[0].Username != "" {
		t.Fatalf("stun entry mismapped: %+v", resp.ICEServers[0])
	}
	if resp.ICEServers[1].Username != "u" || resp.ICEServers[1].Credential != "p" {
		t.Fatalf("turn credentials mismapped: %+v", resp.ICEServers[1])
	}
}

func TestPickWebRTCRTSPURL(t *testing.T) {
	const (
		sub  = "rtsp://cam/stream2"
		main = "rtsp://cam/stream1"
	)
	tests := []struct {
		name    string
		quality string
		want    string
	}{
		{"default picks sub-stream", "", sub},
		{"unknown quality picks sub-stream", "medium", sub},
		{"quality=high picks main stream", "high", main},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pickWebRTCRTSPURL(sub, main, tt.quality); got != tt.want {
				t.Errorf("pickWebRTCRTSPURL(%q, %q, %q) = %q, want %q",
					sub, main, tt.quality, got, tt.want)
			}
		})
	}
}

func TestPickHLSRTSPURL(t *testing.T) {
	const (
		sub  = "rtsp://cam/stream2"
		main = "rtsp://cam/stream1"
	)
	tests := []struct {
		name    string
		quality string
		want    string
	}{
		{"default picks sub-stream", "", sub},
		{"quality=low picks sub-stream", "low", sub},
		{"unknown quality picks sub-stream", "medium", sub},
		{"quality=high picks main stream", "high", main},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pickHLSRTSPURL(sub, main, tt.quality); got != tt.want {
				t.Errorf("pickHLSRTSPURL(%q, %q, %q) = %q, want %q",
					sub, main, tt.quality, got, tt.want)
			}
		})
	}
}

func TestLiveHLSPlaylistRoutesEveryResourceToRequestedStream(t *testing.T) {
	hub := rtsp.NewHub(t.Context())
	defer hub.Close()
	cfg := config.CameraConfig{Name: "porch", URL: "rtsp://camera.invalid/sub", RecordURL: "rtsp://camera.invalid/main"}
	mgr := camera.NewManager([]config.CameraConfig{cfg}, nil, config.MotionConfig{}, nil, nil, nil, hub, "", 85, config.RecordingConfig{}, nil, nil, nil, nil)
	s := &Server{cameras: mgr, hls: stream.NewHLSManager(hub)}
	defer s.hls.Close()
	handler := Handler(s)

	// Only the selected track has media. A relative URI without the
	// requested quality will send the reader to the wrong consumer.
	for _, tc := range []struct{ source, query string }{
		{cfg.RecordURL, "?quality=high&ignored=value"},
		{cfg.URL, ""},
	} {
		src := rtsp.NewSource(tc.source)
		hub.SetSourceForTest(tc.source, src)
		src.SetVideoTrack(&rtsp.TrackInfo{Codec: "H264", ClockRate: 90000,
			SPS: []byte{0x67, 0x64, 0, 0x0b, 0xac, 0xb4, 0x0a, 0x0c, 0xd8, 8, 0x80, 0, 0, 3, 0, 0x80, 0, 0, 0x0a, 7, 0x8a, 0x15, 0x50},
			PPS: []byte{0x68, 0xef, 0x0f, 0x2c, 0x8b}})
		s.hls.Playlist(tc.source)
		for i := range 62 {
			payload := []byte{0x41, 0x9a, 0x21, 0x6c, 0x45, 0xff}
			if i%10 == 0 {
				payload = []byte{0x65, 0x88, 0x84, 0, 0x33, 0xff}
			}
			src.SimulateVideoRTPForTest(&rtp.Packet{Header: rtp.Header{SequenceNumber: uint16(i), Timestamp: uint32(i * 9000)}, Payload: payload})
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)

		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/cameras/porch/live.m3u8"+tc.query, nil)
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		cancel()
		if out.Code != 200 {
			t.Fatalf("playlist: %d %s", out.Code, out.Body.String())
		}
		init, segments := 0, 0
		for line := range strings.SplitSeq(out.Body.String(), "\n") {
			isMap := strings.HasPrefix(line, "#EXT-X-MAP:")
			if isMap {
				_, line, _ = strings.Cut(line, "URI=\"")
				line = strings.TrimSuffix(line, "\"")
			} else if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			u, err := req.URL.Parse(line)
			if err != nil {
				t.Fatal(err)
			}
			if u.Query().Get("ignored") != "" || u.Query().Get("quality") != req.URL.Query().Get("quality") {
				t.Fatalf("wrong query for %s: %s", tc.query, line)
			}
			child := httptest.NewRequest(http.MethodGet, u.String(), nil)
			res := httptest.NewRecorder()
			if isMap {
				if u.Query().Get("v") == "" {
					t.Fatal("missing init version")
				}
				init++
			} else {
				segments++
			}
			handler.ServeHTTP(res, child)
			if res.Code != 200 || res.Body.Len() == 0 {
				t.Fatalf("%s: %d", line, res.Code)
			}
		}
		if init != 1 || segments != 6 {
			t.Fatalf("got %d init and %d segment URIs", init, segments)
		}
	}
}
