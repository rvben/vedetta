package api

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/liberrors"
)

// probedCamera answers the way a camera does when it is asked what it streams.
type probedCamera struct {
	password string // empty for a camera that tells it to anyone
	streams  map[string]*gortsplib.ServerStream
}

func (c *probedCamera) OnDescribe(ctx *gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	if c.password != "" && !ctx.Conn.VerifyCredentials(ctx.Request, "viewer", c.password) {
		return &base.Response{StatusCode: base.StatusUnauthorized}, nil, liberrors.ErrServerAuth{}
	}
	stream, ok := c.streams[ctx.Path]
	if !ok {
		return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
	}
	return &base.Response{StatusCode: base.StatusOK}, stream, nil
}

func startProbedCamera(t *testing.T, password string, codecs map[string]string) (port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	handler := &probedCamera{password: password, streams: map[string]*gortsplib.ServerStream{}}
	server := &gortsplib.Server{Handler: handler, RTSPAddress: ln.Addr().String()}
	port = ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	for path, codec := range codecs {
		var video format.Format = &format.H264{PayloadTyp: 96, PacketizationMode: 1}
		if codec == "H265" {
			video = &format.H265{PayloadTyp: 96}
		}
		sound := &format.G711{MULaw: true, SampleRate: 8000, ChannelCount: 1}
		stream := &gortsplib.ServerStream{Server: server, Desc: &description.Session{Medias: []*description.Media{
			{Type: description.MediaTypeVideo, Formats: []format.Format{video}},
			{Type: description.MediaTypeAudio, Formats: []format.Format{sound}},
		}}}
		if err := stream.Initialize(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(stream.Close)
		handler.streams[path] = stream
	}
	return port
}

// Vedetta shows and records H.264 only. Many cameras send H.265 on their main
// stream, and setup would add one that never records.
func TestProbeOffersOnlyStreamsVedettaCanRecord(t *testing.T) {
	for _, tc := range []struct {
		name, main, sub string
		status          string
		offered         []string
		says            string
	}{
		{name: "both H.264", main: "H264", sub: "H264", status: "ok", offered: []string{"main", "sub"}},
		{name: "main stream H.265", main: "H265", sub: "H264", status: "ok", offered: []string{"sub"}, says: "main stream"},
		{name: "sub stream H.265", main: "H264", sub: "H265", status: "ok", offered: []string{"main"}},
		{name: "both H.265", main: "H265", sub: "H265", status: "error", says: "H.264"},
	} {
		for _, password := range []string{"", "secret"} {
			t.Run(fmt.Sprintf("%s, asks for credentials %t", tc.name, password != ""), func(t *testing.T) {
				port := startProbedCamera(t, password, map[string]string{"/stream1": tc.main, "/stream2": tc.sub})
				h := NewSetupHandler(filepath.Join(t.TempDir(), "config.yml"), setupTestDB(t), make(chan struct{}))
				body := fmt.Sprintf(`{"cameras":[{"ip":"127.0.0.1","port":%d,"manufacturer":"Tapo"}],"username":"viewer","password":"secret"}`, port)
				w := httptest.NewRecorder()
				h.HandleProbe(w, httptest.NewRequest(http.MethodPost, "/api/discover/probe", strings.NewReader(body)))

				var answer struct {
					Results []struct {
						Status, Error, Warning string
						Streams                []struct{ URL, Resolution string }
					}
				}
				if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || len(answer.Results) != 1 {
					t.Fatalf("status %d, %s", w.Code, w.Body)
				}
				result := answer.Results[0]
				var offered []string
				for _, stream := range result.Streams {
					offered = append(offered, stream.Resolution)
				}
				if result.Status != tc.status || !reflect.DeepEqual(offered, tc.offered) {
					t.Errorf("status %q with streams %v, want %q with %v", result.Status, offered, tc.status, tc.offered)
				}
				if said := result.Error + result.Warning; !strings.Contains(said, tc.says) || (tc.says == "" && said != "") {
					t.Errorf("the page says %q, want something about %q", said, tc.says)
				}
			})
		}
	}
}

func TestProbeWithWrongCredentials(t *testing.T) {
	port := startProbedCamera(t, "other", map[string]string{"/stream1": "H264"})
	h := NewSetupHandler(filepath.Join(t.TempDir(), "config.yml"), setupTestDB(t), make(chan struct{}))
	body := fmt.Sprintf(`{"cameras":[{"ip":"127.0.0.1","port":%d,"manufacturer":"Tapo"}],"username":"viewer","password":"secret"}`, port)
	w := httptest.NewRecorder()
	h.HandleProbe(w, httptest.NewRequest(http.MethodPost, "/api/discover/probe", strings.NewReader(body)))
	if !strings.Contains(w.Body.String(), `"status":"auth_failed"`) {
		t.Errorf("got %s", w.Body)
	}
}

// The connection test answers for the same reason: a stream that connects but
// cannot be recorded is not a working one.
func TestConnectionTestRefusesH265(t *testing.T) {
	port := startProbedCamera(t, "", map[string]string{"/h264": "H264", "/h265": "H265"})
	h := NewSetupHandler(filepath.Join(t.TempDir(), "config.yml"), setupTestDB(t), make(chan struct{}))
	for path, works := range map[string]bool{"/h264": true, "/h265": false} {
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"url":"rtsp://127.0.0.1:%d%s"}`, port, path)
		h.HandleTestRTSP(w, httptest.NewRequest(http.MethodPost, "/api/setup/test-rtsp", strings.NewReader(body)))
		var answer struct {
			OK    bool
			Error string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		if answer.OK != works || strings.Contains(answer.Error, "H.264") == works {
			t.Errorf("%s: got %s", path, w.Body)
		}
	}
}
