package api

import (
	"bytes"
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

func TestEventClipReextraction(t *testing.T) {
	srv, db := newTestServer(t)
	dir := srv.recorder.Path()
	cfg := config.Defaults().Recording
	cfg.Path = dir
	srv.recorder = recording.New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	seedEvent(t, db, "evt", "cam", "person", 0.9, start.Add(5*time.Second))
	path := filepath.Join(dir, "segment.mp4")
	seedSegment(t, db, "cam", path, start, start.Add(time.Minute), 4)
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

	src, err := os.ReadFile(filepath.Join("..", "media", "testdata", "sample_segment.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, src, 0o600); err != nil {
		t.Fatal(err)
	}
	seedSegment(t, db, "cam", path, start, start.Add(time.Minute), int64(len(src)))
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
