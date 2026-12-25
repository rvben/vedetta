package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/storage"
)

func TestGetStorage_ReturnsBreakdown(t *testing.T) {
	s, db := newTestServer(t)
	now := time.Now().UTC()
	seedSegment(t, db, "cam-a", "/tmp/cam-a/seg-1.mp4",
		now.Add(-time.Hour), now.Add(-30*time.Minute), 1024)

	req := httptest.NewRequest(http.MethodGet, "/api/storage", nil)
	w := httptest.NewRecorder()
	s.GetStorage(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if _, ok := out["recording"]; !ok {
		t.Errorf("response missing 'recording' key: %v", out)
	}
}

func TestGetStorage_IncludesRecompression(t *testing.T) {
	s, _ := newTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/api/storage", nil)
	w := httptest.NewRecorder()
	s.GetStorage(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}

	rc, ok := out["recompression"].(map[string]any)
	if !ok {
		t.Fatalf("response missing 'recompression' object; got %v", out["recompression"])
	}
	for _, key := range []string{
		"enabled", "is_running", "segments_recompressed",
		"clips_recompressed", "bytes_reclaimed", "transcode_failures",
		"worker_crashes", "worker_timeouts",
	} {
		if _, present := rc[key]; !present {
			t.Errorf("recompression missing key %q", key)
		}
	}
	// The test recorder has tiered storage disabled and an idle recompressor.
	if rc["enabled"] != false {
		t.Errorf("enabled=%v, want false (tiered storage off in test)", rc["enabled"])
	}
	if rc["is_running"] != false {
		t.Errorf("is_running=%v, want false for idle recompressor", rc["is_running"])
	}
}

func TestPostStorageDelete_DryRun(t *testing.T) {
	s, db := newTestServer(t)

	camDir := filepath.Join(s.recorder.Path(), "cam-a")
	if err := os.MkdirAll(camDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	paths := []string{}
	for i := 0; i < 3; i++ {
		start := now.AddDate(0, 0, -10-i)
		end := start.Add(time.Hour)
		p := filepath.Join(camDir, fmt.Sprintf("seg-%d.mp4", i))
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		seedSegment(t, db, "cam-a", p, start, end, 1024)
		paths = append(paths, p)
	}

	body := `{"target":"segments","camera":"cam-a","older_than_days":7}`
	req := httptest.NewRequest(http.MethodPost, "/api/storage/delete?dry_run=true",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	dryRun := true
	s.PostStorageDelete(w, req, PostStorageDeleteParams{DryRun: &dryRun})

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var res map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if int(res["segments"].(float64)) != 3 {
		t.Errorf("dry-run reported %v segments, want 3", res["segments"])
	}
	// Files must still exist after a dry-run.
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("dry-run removed %s: %v", p, err)
		}
	}
}

func TestPostStorageDelete_409WhenLockHeld(t *testing.T) {
	s, _ := newTestServer(t)
	s.recorder.LockForTest()
	defer s.recorder.UnlockForTest()

	body := `{"target":"segments","camera":"cam-a","older_than_days":7}`
	req := httptest.NewRequest(http.MethodPost, "/api/storage/delete", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.PostStorageDelete(w, req, PostStorageDeleteParams{})

	if w.Code != http.StatusConflict {
		t.Errorf("status=%d, want 409", w.Code)
	}
	if got := w.Header().Get("Retry-After"); got != "5" {
		t.Errorf("Retry-After=%q, want 5", got)
	}
}

func TestPostStorageCleanup_Started(t *testing.T) {
	s, _ := newTestServer(t)

	req := httptest.NewRequest(http.MethodPost, "/api/storage/cleanup", nil)
	w := httptest.NewRecorder()
	s.PostStorageCleanup(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var res map[string]bool
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res["started"] {
		t.Errorf("started=false, want true")
	}
}

func TestGetStorageAudit_ReturnsEntries(t *testing.T) {
	s, db := newTestServer(t)
	if err := db.InsertStorageAudit(storage.StorageAuditEntry{
		Timestamp: time.Now().UTC(),
		Actor:     "admin",
		ScopeJSON: `{"camera":"cam-a"}`,
		Bytes:     1 << 30,
		Files:     7,
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/storage/audit?limit=10", nil)
	w := httptest.NewRecorder()
	limit := 10
	s.GetStorageAudit(w, req, GetStorageAuditParams{Limit: &limit})
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var out []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 {
		t.Fatalf("got %d entries, want 1", len(out))
	}
	if out[0]["actor"] != "admin" {
		t.Errorf("actor=%v, want admin", out[0]["actor"])
	}
}

func TestPostStorageDelete_RequiresWriteScope(t *testing.T) {
	_, handler, checker := newTestServerWithAuth(t)

	_, rawToken, err := checker.CreateToken("admin", "read-only", []string{"api:read"}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	body := `{"target":"segments","camera":"cam-a","older_than_days":7}`
	req := httptest.NewRequest(http.MethodPost, "/api/storage/delete", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+rawToken)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Errorf("read-only token got status=%d body=%s, want 403", w.Code, w.Body.String())
	}
}

func TestGetStorage_AllowsReadScope(t *testing.T) {
	_, handler, checker := newTestServerWithAuth(t)

	_, rawToken, err := checker.CreateToken("admin", "read-only", []string{"api:read"}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/storage", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("read token denied: status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestStorageDelete_ProtectsOpenSegment(t *testing.T) {
	s, db := newTestServer(t)

	// Write a "live" segment file under the recorder's recording path.
	openDir := filepath.Join(s.recorder.Path(), "cam-a")
	if err := os.MkdirAll(openDir, 0o755); err != nil {
		t.Fatal(err)
	}
	openPath := filepath.Join(openDir, "live.mp4")
	if err := os.WriteFile(openPath, []byte("live"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Register it in the DB as today's segment.
	now := time.Now().UTC()
	seedSegment(t, db, "cam-a", openPath, now, now.Add(time.Hour), 4)

	// Wire a fake open consumer pointing at this path.
	s.recorder.RegisterFakeOpenConsumer("cam-a", openPath)

	body := `{"target":"segments","camera":"cam-a","from":"` +
		now.Format("2006-01-02") + `","to":"` + now.Format("2006-01-02") + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/storage/delete", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.PostStorageDelete(w, req, PostStorageDeleteParams{})

	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d body=%s, want 422", w.Code, w.Body.String())
	}
	var body422 struct {
		ProtectedPaths []string `json:"protected_paths"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body422); err != nil {
		t.Fatal(err)
	}
	if len(body422.ProtectedPaths) != 1 || body422.ProtectedPaths[0] != openPath {
		t.Errorf("protected_paths=%v, want [%q]", body422.ProtectedPaths, openPath)
	}
	if _, err := os.Stat(openPath); err != nil {
		t.Errorf("open segment was deleted despite 422: %v", err)
	}
}

func TestStorageDelete_ConcurrentWithCleanup_Returns409(t *testing.T) {
	s, db := newTestServer(t)

	// Seed 5 segments older than 7 days for cam-a, with real files on disk.
	// Lock contention should be detected before any of this matters, but we
	// model a realistic state: a cleanup goroutine is mid-flight while a
	// user-initiated delete arrives.
	camDir := filepath.Join(s.recorder.Path(), "cam-a")
	if err := os.MkdirAll(camDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i := 0; i < 5; i++ {
		start := now.AddDate(0, 0, -10-i)
		end := start.Add(time.Hour)
		p := filepath.Join(camDir, fmt.Sprintf("cleanup-seg-%d.mp4", i))
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		seedSegment(t, db, "cam-a", p, start, end, 1024)
	}

	// Hold the lock as if a periodic cleanup is running.
	s.recorder.LockForTest()
	defer s.recorder.UnlockForTest()

	body := `{"target":"segments","camera":"cam-a","older_than_days":7}`
	req := httptest.NewRequest(http.MethodPost, "/api/storage/delete", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.PostStorageDelete(w, req, PostStorageDeleteParams{})

	if w.Code != http.StatusConflict {
		t.Errorf("status=%d, want 409", w.Code)
	}
	if got := w.Header().Get("Retry-After"); got != "5" {
		t.Errorf("Retry-After=%q, want 5", got)
	}
}

func TestStorageWeeklyBytesWithRecordingGaps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv, db := newTestServer(t)
		srv.recorder.RegisterCamera("porch", "")
		today := time.Now().UTC().Truncate(24 * time.Hour)
		// Seven active dates, but only two within the last seven UTC dates.
		for i, daysAgo := range []int{29, 21, 17, 10, 7, 6, 0} {
			start := today.AddDate(0, 0, -daysAgo)
			seedSegment(t, db, "porch", fmt.Sprintf("porch-%d.mp4", i), start, start.Add(time.Minute), int64(i+1)*1024)
		}
		var out struct {
			Cameras []struct {
				Week  int64 `json:"last_7d_bytes"`
				Total int64 `json:"segment_bytes"`
				Days  []struct {
					Date  string `json:"date"`
					Bytes int64  `json:"bytes"`
				} `json:"per_day"`
			} `json:"cameras"`
		}
		if err := json.Unmarshal([]byte(getBody(t, srv, "/api/storage")), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Cameras) != 1 {
			t.Fatalf("got %d camera rows", len(out.Cameras))
		}
		c := out.Cameras[0]
		if c.Total != 28*1024 || c.Week != 13*1024 {
			t.Errorf("total %d, last week %d, want 28 KiB and 13 KiB", c.Total, c.Week)
		}
		if len(c.Days) != 30 {
			t.Fatalf("got %d chart dates, want 30 including the gaps", len(c.Days))
		}
		for i, day := range c.Days {
			want := today.AddDate(0, 0, i-29).Format(time.DateOnly)
			if day.Date != want {
				t.Errorf("chart date %d = %q, want %q", i, day.Date, want)
			}
		}
		if c.Days[0].Bytes != 1024 || c.Days[22].Bytes != 5*1024 || c.Days[23].Bytes != 6*1024 || c.Days[28].Bytes != 0 || c.Days[29].Bytes != 7*1024 {
			t.Errorf("wrong daily totals: %+v", c.Days)
		}
	})
}

// Files removed before a request fails are gone, so the log of deletions has
// to name them although the caller gets an error.
func TestStorageDelete_FailureAfterRemovalIsLogged(t *testing.T) {
	s, db := newTestServer(t)
	start := time.Now().UTC().AddDate(0, 0, -20)
	dir := filepath.Join(s.recorder.Path(), "cam-a", "segments")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	segment := filepath.Join(dir, "old.mp4")
	if err := os.WriteFile(segment, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	seedSegment(t, db, "cam-a", segment, start, start.Add(time.Minute), 1024)
	// A directory in the place of a clip makes the removal after it fail.
	clip := filepath.Join(s.recorder.Path(), "cam-a", "clips", "clip.mp4")
	if err := os.MkdirAll(filepath.Join(clip, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveEvent(camera.Event{ID: "e1", CameraName: "cam-a", Timestamp: start, EndTime: start.Add(time.Second), ClipPath: clip, ClipAvailable: true}); err != nil {
		t.Fatal(err)
	}

	body := strings.NewReader(`{"target":"all","camera":"cam-a","older_than_days":7}`)
	w := httptest.NewRecorder()
	s.PostStorageDelete(w, httptest.NewRequest(http.MethodPost, "/api/storage/delete", body), PostStorageDeleteParams{})

	if w.Code == http.StatusOK {
		t.Fatalf("status %d, want an error", w.Code)
	}
	if _, err := os.Stat(segment); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("segment still on disk, error %v", err)
	}
	log, err := db.StorageAudit(10)
	if err != nil || len(log) != 1 || log[0].Files != 1 {
		t.Fatalf("deletion log %+v, want one entry for one file, error %v", log, err)
	}
}
