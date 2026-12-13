package api

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/recording"
)

func newEventClipServer(t *testing.T) (*Server, string, time.Time) {
	t.Helper()
	srv, db := newTestServer(t)
	dir := srv.recorder.Path()
	cfg := config.Defaults().Recording
	cfg.Path = dir
	srv.recorder = recording.New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	seedEvent(t, db, "evt", "cam", "person", 0.9, start.Add(5*time.Second))
	path := filepath.Join(dir, "segment.mp4")
	return srv, path, start
}

func writeClipSource(t *testing.T, srv *Server, path string, start time.Time) {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "media", "testdata", "sample_segment.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, src, 0o600); err != nil {
		t.Fatal(err)
	}
	seedSegment(t, srv.db, "cam", path, start, start.Add(time.Minute), int64(len(src)))
}

func TestEventClipReextraction(t *testing.T) {
	srv, path, start := newEventClipServer(t)
	seedSegment(t, srv.db, "cam", path, start, start.Add(time.Minute), 4)
	request := func(method string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/events/evt/clip", nil)
		w := httptest.NewRecorder()
		srv.mux.ServeHTTP(w, req)
		return w
	}
	if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	post, get := request(http.MethodPost), request(http.MethodGet)
	if post.Code != http.StatusInternalServerError || get.Code != http.StatusNotFound {
		dur, err := media.ProbeDurationReader(bytes.NewReader(get.Body.Bytes()))
		t.Errorf("unreadable segment: POST %d GET %d (%d bytes, duration %v, probe %v), want 500 and 404", post.Code, get.Code, get.Body.Len(), dur, err)
	}

	writeClipSource(t, srv, path, start)
	post, get = request(http.MethodPost), request(http.MethodGet)
	duration, err := media.ProbeDurationReader(bytes.NewReader(get.Body.Bytes()))
	if post.Code != http.StatusOK || get.Code != http.StatusOK || err != nil || duration < 15*time.Second {
		t.Fatalf("valid segment: POST %d GET %d duration %v, probe %v", post.Code, get.Code, duration, err)
	}
	original := get.Body.Bytes()
	if err := os.Truncate(path, 4); err != nil {
		t.Fatal(err)
	}
	post, get = request(http.MethodPost), request(http.MethodGet)
	if post.Code != http.StatusInternalServerError || get.Code != http.StatusOK || !bytes.Equal(get.Body.Bytes(), original) {
		t.Fatalf("failed replacement: POST %d GET %d (%d bytes), want 500 and original %d bytes", post.Code, get.Code, get.Body.Len(), len(original))
	}
}

// A download sets the attachment header after looking up the event. Publish
// the replacement at this point to exercise the overlap without sleeps.
type clipDownloadWriter struct {
	*httptest.ResponseRecorder
	replace func()
}

func (w *clipDownloadWriter) Header() http.Header {
	if replace := w.replace; replace != nil {
		w.replace = nil
		replace()
	}
	return w.ResponseRecorder.Header()
}

func TestEventClipDownloadDuringReplacement(t *testing.T) {
	t.Run("available", func(t *testing.T) { checkClipReplacement(t, true) })
	t.Run("unavailable", func(t *testing.T) { checkClipReplacement(t, false) })
}

func checkClipReplacement(t *testing.T, available bool) {
	t.Helper()
	srv, path, start := newEventClipServer(t)
	writeClipSource(t, srv, path, start)
	const route = "/api/events/evt/clip"
	request := func(method string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.mux.ServeHTTP(w, httptest.NewRequest(method, route, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s clip: HTTP %d", method, w.Code)
		}
		return w
	}
	request(http.MethodPost)
	event, err := srv.db.GetEventByID("evt")
	if err != nil || event == nil || event.ClipPath == "" {
		t.Fatalf("missing first clip: %v", err)
	}
	w := &clipDownloadWriter{ResponseRecorder: httptest.NewRecorder(), replace: func() {
		request(http.MethodPost)
		if _, err := os.Stat(event.ClipPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("first clip was not retired: %v", err)
		}
		if !available {
			if err := srv.db.UpdateEventClipAvailability("evt", false); err != nil {
				t.Fatal(err)
			}
		}
	}}
	req := httptest.NewRequest(http.MethodGet, route+"?download=1", nil)
	req.Header.Set("Range", "bytes=0-31")
	srv.GetEventClip(w, req, "evt")
	if w.replace != nil {
		t.Fatal("download did not trigger replacement")
	}
	header := w.Result().Header
	if !available {
		if w.Code != http.StatusNotFound || header.Get("Content-Disposition") != "" || header.Get("Cache-Control") != "no-store" {
			t.Fatalf("unavailable replacement: HTTP %d, headers %v", w.Code, header)
		}
		return
	}
	current := request(http.MethodGet)
	if w.Code != http.StatusPartialContent || header.Get("Content-Disposition") == "" ||
		current.Body.Len() < 32 || !bytes.Equal(w.Body.Bytes(), current.Body.Bytes()[:32]) {
		t.Fatalf("overlapping download: HTTP %d (%d bytes), want 206 with 32 bytes and attachment header", w.Code, w.Body.Len())
	}
}

func TestExportRecordingOmitsStoragePathOnFailure(t *testing.T) {
	srv, db := newTestServer(t)
	path := filepath.Join(srv.recorder.Path(), "unreadable.mp4")
	if err := os.WriteFile(path, []byte("invalid header"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	seedSegment(t, db, "cam", path, start, start.Add(time.Minute), 14)
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/recordings/export/cam?start=2026-01-01T12:00:00Z&end=2026-01-01T12:01:00Z", nil))
	if w.Code != http.StatusNotFound || bytes.Contains(w.Body.Bytes(), []byte(path)) {
		t.Fatalf("export failure: %d %s", w.Code, w.Body.String())
	}
}
