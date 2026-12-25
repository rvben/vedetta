package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/recording"
)

func TestGetHealth_RecompressionStats(t *testing.T) {
	srv, _ := newTestServer(t)

	req := httptest.NewRequest("GET", "/api/health", nil)
	w := httptest.NewRecorder()
	srv.GetHealth(w, req)

	var body map[string]any
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode health response: %v", err)
	}

	checks, ok := body["checks"].(map[string]any)
	if !ok {
		t.Fatalf("health response missing checks map")
	}
	audioErrors, ok := checks["recording_audio_errors"].(map[string]any)
	if !ok || len(audioErrors) != 0 {
		t.Fatalf("unexpected recording audio health: %v", checks["recording_audio_errors"])
	}
	storageMap, ok := checks["storage"].(map[string]any)
	if !ok {
		t.Fatalf("health checks missing storage map")
	}
	recompression, ok := storageMap["recompression"].(map[string]any)
	if !ok {
		t.Fatalf("health storage missing recompression map")
	}
	for _, key := range []string{
		"clips_recompressed", "transcode_failures", "worker_crashes", "worker_timeouts",
	} {
		v, ok := recompression[key]
		if !ok {
			t.Errorf("health storage.recompression missing %s", key)
			continue
		}
		n, ok := v.(float64)
		if !ok {
			t.Errorf("%s not a JSON number: %T", key, v)
			continue
		}
		if n != 0 {
			t.Errorf("%s = %v, want 0 for unseeded recorder", key, n)
		}
	}
}

// assertSingleTypeBeforeSamples verifies that the metrics body contains exactly
// one "# TYPE <name> <typ>" line and that it appears before the first sample
// line for the family. A sample line is one that starts with "<name> " or
// "<name>{".
func assertSingleTypeBeforeSamples(t *testing.T, body, name, typ string) {
	t.Helper()
	typeLine := "# TYPE " + name + " " + typ
	lines := strings.Split(body, "\n")

	typeIdx := -1
	for i, l := range lines {
		if l == typeLine {
			if typeIdx != -1 {
				t.Errorf("metric %q: duplicate # TYPE line at lines %d and %d", name, typeIdx, i)
			}
			typeIdx = i
		}
	}
	if typeIdx == -1 {
		t.Errorf("metric %q: missing %q", name, typeLine)
		return
	}

	sampleIdx := -1
	for i, l := range lines {
		if strings.HasPrefix(l, name+" ") || strings.HasPrefix(l, name+"{") {
			sampleIdx = i
			break
		}
	}
	if sampleIdx == -1 {
		// No samples is acceptable for empty families (e.g. stream_clients with
		// zero viewers).  The TYPE line alone is still valid.
		return
	}
	if typeIdx >= sampleIdx {
		t.Errorf("metric %q: # TYPE at line %d must precede first sample at line %d", name, typeIdx, sampleIdx)
	}
}

func TestGetMetricsExposition(t *testing.T) {
	srv, _ := newTestServer(t)
	cam := camera.NewTestCamera("front")
	srv.cameras.RegisterForTest(cam)

	rec := httptest.NewRecorder()
	srv.GetMetrics(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()

	assertSingleTypeBeforeSamples(t, body, "vedetta_up", "gauge")
	assertSingleTypeBeforeSamples(t, body, "vedetta_camera_online", "gauge")
	assertSingleTypeBeforeSamples(t, body, "vedetta_camera_reconnects_total", "counter")
	// Renamed gauges must be present with the new names.
	assertSingleTypeBeforeSamples(t, body, "vedetta_events", "gauge")
	assertSingleTypeBeforeSamples(t, body, "vedetta_segments", "gauge")
	// Old _total names must be gone.
	if strings.Contains(body, "vedetta_events_total") || strings.Contains(body, "vedetta_segments_total") {
		t.Errorf("old _total metric names must be gone:\n%s", body)
	}
}

func TestGetMetricsDatabaseUnavailable(t *testing.T) {
	s, db := newTestServer(t)
	now := time.Now().UTC()
	if err := db.SaveEvent(camera.Event{ID: "ring", CameraName: "front", Label: "doorbell", Kind: camera.EventKindDoorbell, Timestamp: now}); err != nil {
		t.Fatal(err)
	}
	s.RecordDoorbellPress("front")
	seedSegment(t, db, "front", "clip.mp4", now, now.Add(time.Minute), 100)
	body := scrapeMetrics(t, s)
	for _, line := range []string{"vedetta_events 1", "vedetta_segments 1", `vedetta_doorbell_unanswered{camera="front"} 1`, "vedetta_database_metrics_available 1"} {
		if !strings.Contains(body, "\n"+line+"\n") {
			t.Errorf("missing sample %s", line)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	body = scrapeMetrics(t, s)
	for _, prefix := range []string{"vedetta_events ", "vedetta_segments ", "vedetta_doorbell_unanswered{"} {
		if strings.Contains(body, "\n"+prefix) {
			t.Errorf("reported %s with the database closed", prefix)
		}
	}
	for _, line := range []string{"vedetta_up 1", "vedetta_database_metrics_available 0", `vedetta_doorbell_presses_total{camera="front"} 1`} {
		if !strings.Contains(body, "\n"+line+"\n") {
			t.Errorf("missing sample %s", line)
		}
	}
}

func TestGetMetricsStreamClients(t *testing.T) {
	srv, _ := newTestServer(t)
	cam := camera.NewTestCamera("front")
	srv.cameras.RegisterForTest(cam)

	srv.mjpegViewers.add("front")
	srv.mjpegViewers.add("front")

	// Two distinct HLS clients keep separate RemoteAddr keys; a repeated
	// hit from the first does not double-count it.
	srv.hlsViewers.seen("front", "192.0.2.1:5001")
	srv.hlsViewers.seen("front", "192.0.2.1:5001")
	srv.hlsViewers.seen("front", "198.51.100.5:33000")

	rec := httptest.NewRecorder()
	srv.GetMetrics(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()

	if !strings.Contains(body, `vedetta_stream_clients{camera="front",transport="mjpeg"} 2`) {
		t.Fatalf("missing mjpeg stream_clients series:\n%s", body)
	}
	if !strings.Contains(body, `vedetta_stream_clients{camera="front",transport="hls"} 2`) {
		t.Fatalf("missing hls stream_clients series:\n%s", body)
	}
	assertSingleTypeBeforeSamples(t, body, "vedetta_stream_clients", "gauge")
}

func TestHealthDegradedWhileWaitingForRecordingVolume(t *testing.T) {
	withOpenH264APITestHooks(t, func() media.OpenH264Status {
		return media.OpenH264Status{Available: true, Supported: true}
	}, nil)
	srv, _ := newTestServer(t)
	// The only refresh happens before the outage: once the disk stops
	// answering, the background refresh is stuck and caches nothing new.
	srv.recorder.RefreshStats()
	root := srv.recorder.Path()
	if err := os.Rename(root, root+".offline"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	srv.recorder.StartTemporaryRecording(t.Context(), "front", "rtsp://camera.invalid/front")
	defer srv.recorder.StopCameraRecording("front")
	deadline := time.Now().Add(2 * time.Second)
	for !srv.recorder.AnyCameraPaused() {
		if time.Now().After(deadline) {
			t.Fatal("recorder never reported a pause")
		}
		time.Sleep(10 * time.Millisecond)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)
	var body struct{ Status string }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Status != "degraded" {
		t.Errorf("health while recording paused: %s", body.Status)
	}
	metrics := httptest.NewRecorder()
	srv.GetMetrics(metrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(metrics.Body.String(), "\nvedetta_recording_paused 1\n") {
		t.Error("metrics do not report the paused recording")
	}
}

func TestHealthDegradedWhileNextFileIsBlocked(t *testing.T) {
	withOpenH264APITestHooks(t, func() media.OpenH264Status {
		return media.OpenH264Status{Available: true, Supported: true}
	}, nil)
	srv, _ := newTestServer(t)
	srv.recorder.RegisterFakeOpenConsumer("garage", "")
	front := srv.recorder.RegisterFakeOpenConsumer("front", "")
	for _, tc := range []struct {
		since   time.Time
		blocked bool
		status  string
	}{
		{time.Now().Add(-time.Second), false, "ok"}, // a slow disk
		{time.Now().Add(-time.Minute), true, "degraded"},
	} {
		front.SetTestNextFileBlocked(tc.since)
		w := httptest.NewRecorder()
		srv.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/health", nil))
		var body struct {
			Status string
			Checks struct {
				Storage struct {
					NextFileBlocked *bool `json:"next_file_blocked"`
					RecordingPaused *bool `json:"recording_paused"`
				}
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		st := body.Checks.Storage
		if st.NextFileBlocked == nil || st.RecordingPaused == nil {
			t.Fatalf("health lacks the recording state: %s", w.Body)
		}
		if body.Status != tc.status || *st.NextFileBlocked != tc.blocked || *st.RecordingPaused {
			t.Errorf("blocked since %v: status %s, blocked %v, paused %v", time.Since(tc.since), body.Status, *st.NextFileBlocked, *st.RecordingPaused)
		}
		metrics := httptest.NewRecorder()
		srv.GetMetrics(metrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if want := fmt.Sprintf("\nvedetta_recording_next_file_blocked %d\n", boolMetric(tc.blocked)); !strings.Contains(metrics.Body.String(), want) {
			t.Errorf("metrics lack %q", want)
		}
	}
}

func TestSummaryDoesNotProjectUnwrittenFootage(t *testing.T) {
	srv, db := newTestServer(t)
	now := time.Date(2026, 3, 23, 10, 0, 0, 0, time.UTC)
	seedSegment(t, db, "porch", "/open.mp4", now, now.Add(10*time.Minute), 0)
	req := httptest.NewRequest(http.MethodGet, "/api/recordings/summary?date=2026-03-23&tz=UTC", nil)
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"cameras":[]`) {
		t.Fatalf("unwritten footage appeared in summary: %s", w.Body)
	}
}

func TestRecordingFreshnessAndCameraCounts(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		end      time.Time
		starting bool
		want     string
	}{
		{time.Time{}, true, "starting"}, {time.Time{}, false, "missing"},
		{now.Add(-29 * time.Second), false, "recording"},
		{now.Add(-30 * time.Second), false, "stale"},
		{now.Add(time.Minute), false, "clock_error"},
	} {
		if got := recordingState(tc.end, now, tc.starting); got != tc.want {
			t.Fatalf("got %s, want %s", got, tc.want)
		}
	}
	counts := cameraCounts([]camera.CameraStatus{{Online: true}, {Sleeping: true}, {Stopped: true, Sleeping: true}, {}, {}})
	if counts["online"] != 1 || counts["stopped"] != 1 || counts["sleeping"] != 1 || counts["offline"] != 2 {
		t.Fatal(counts)
	}
}

func TestCoverageHandlesRotationDuringSummary(t *testing.T) {
	srv, db := newTestServer(t)
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	seedSegment(t, db, "porch", "/rotated.mp4", start, end.Add(time.Minute), 0)
	old, err := db.GetSegmentsOverlapping("porch", start, end)
	if err != nil || len(old) != 1 {
		t.Fatal("missing open segment", err)
	}
	seedSegment(t, db, "porch", "/rotated.mp4", start, end, 100)
	got, err := srv.coverage(old, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].EndTime.Equal(end) {
		t.Fatalf("lost finalized coverage: %+v", got)
	}
}

func TestMetricsRecordingFreshness(t *testing.T) {
	s, db := newTestServer(t)
	s.recorder = recording.New(config.RecordingConfig{Path: t.TempDir(), Continuous: true}, config.EventConfig{}, nil, db, nil, "", "", nil)
	for _, name := range []string{"porch", "battery", "stopped"} {
		s.cameras.RegisterForTest(camera.NewTestCamera(name))
		s.recorder.RegisterCamera(name, "rtsp://camera.invalid/"+name)
	}
	battery := s.cameras.GetCamera("battery")
	battery.SetTestOnDemand(true)
	battery.SetTestOnline(true)
	// A pending configuration edit takes effect only at restart.
	s.cameraConfigs = []config.CameraConfig{{Name: "renamed", OnDemand: true}}
	if err := s.cameras.StopCamera("stopped"); err != nil {
		t.Fatal(err)
	}
	seedSegment(t, db, "porch", "/open.mp4", time.Now(), time.Now().Add(10*time.Minute), 0)
	w := httptest.NewRecorder()
	s.GetMetrics(w, httptest.NewRequest("GET", "/metrics", nil))
	body := w.Body.String()
	if !strings.Contains(body, `vedetta_recording_video_state{camera="porch",state="starting"} 1`) && !strings.Contains(body, `vedetta_recording_video_state{camera="porch",state="missing"} 1`) {
		t.Fatal("no state for a continuous camera without flushed video")
	}
	for _, bad := range []string{`vedetta_recording_video_state{camera="battery"`, `vedetta_recording_video_state{camera="stopped"`, `vedetta_recording_written_timestamp_seconds{camera=`} {
		if strings.Contains(body, bad) {
			t.Errorf("unexpected metric %s", bad)
		}
	}
}
