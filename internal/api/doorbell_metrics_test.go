package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/storage"
)

func scrapeMetrics(t *testing.T, s *Server) string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics: %d %s", rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func checkDoorbellMetrics(t *testing.T, s *Server, want ...string) {
	t.Helper()
	var got []string
	for line := range strings.Lines(scrapeMetrics(t, s)) {
		if strings.HasPrefix(line, "vedetta_doorbell_") {
			got = append(got, strings.TrimSpace(line))
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("doorbell samples %q, want %q", got, want)
	}
}

func TestDoorbellMetricsRestartAndRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.db")
	open := func() (*Server, *storage.DB) {
		db, err := storage.New(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return New(config.APIConfig{}, nil, db), db
	}
	s, db := open()
	press := func(id, name string, at time.Time) {
		t.Helper()
		if err := db.SaveEvent(camera.Event{ID: id, CameraName: name, Kind: camera.EventKindDoorbell, Label: "doorbell", Timestamp: at}); err != nil {
			t.Fatal(err)
		}
		s.RecordDoorbellPress(name)
	}
	now := time.Now().UTC()
	const (
		frontPress = `vedetta_doorbell_presses_total{camera="front"} 1`
		backPress  = `vedetta_doorbell_presses_total{camera="back"} 1`
		frontRing  = `vedetta_doorbell_unanswered{camera="front"} 1`
		backRing   = `vedetta_doorbell_unanswered{camera="back"} 1`
	)
	press("old", "front", now.Add(-48*time.Hour))
	checkDoorbellMetrics(t, s, frontPress, frontRing)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, db = open()
	checkDoorbellMetrics(t, s, frontRing)
	press("new", "front", now)
	press("expired", "back", now.Add(-24*time.Hour))
	// A matching label on an object event does not make it a ring.
	seedEvent(t, db, "object", "front", "doorbell", 1, now)
	checkDoorbellMetrics(t, s, backPress, frontPress, backRing, `vedetta_doorbell_unanswered{camera="front"} 2`)
	for range 2 {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/cameras/front/doorbell/old/answer", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("answer: %d %s", rec.Code, rec.Body)
		}
		checkDoorbellMetrics(t, s, backPress, frontPress, backRing, frontRing)
	}
	if err := db.DeleteEventsOlderThan(now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	checkDoorbellMetrics(t, s, backPress, frontPress, frontRing)
}

func TestDoorbellMetricsAnsweredRing(t *testing.T) {
	s, db := newTestServer(t)
	if err := db.SaveEvent(camera.Event{ID: "ring", CameraName: "front", Label: "doorbell", Kind: camera.EventKindDoorbell, Timestamp: time.Now()}); err != nil {
		t.Fatal(err)
	}
	s.RecordDoorbellPress("front")
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/cameras/front/doorbell/ring/answer", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("answer: %d %s", rec.Code, rec.Body)
	}
	checkDoorbellMetrics(t, s, `vedetta_doorbell_presses_total{camera="front"} 1`)
}
