package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/recording"
	"github.com/rvben/vedetta/internal/storage"
)

const gib = int64(1) << 30

// newStorageFigureServer seeds 20 GiB of segments for front_door, a 5 GiB clip
// for front_door and a 1 GiB clip for garage, which has no segments.
func newStorageFigureServer(t *testing.T) *Server {
	t.Helper()
	return storageFigureServer(t, ":memory:")
}

func storageFigureServer(t *testing.T, path string) *Server {
	t.Helper()
	db, err := storage.New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	root := t.TempDir()
	rec := recording.New(config.RecordingConfig{Path: root, RetainDays: 1}, config.EventConfig{RetainDays: 90}, nil, db, nil, "", "", nil)
	rec.RegisterCamera("front_door", "rtsp://192.0.2.10/main")
	rec.RegisterCamera("garage", "rtsp://192.0.2.11/main")

	start := time.Now().UTC().Add(-time.Hour)
	seedSegment(t, db, "front_door", filepath.Join(root, "front_door", "segments", "a.mp4"), start, start.Add(time.Minute), 20*gib)
	for cam, size := range map[string]int64{"front_door": 5 * gib, "garage": gib} {
		dir := filepath.Join(root, cam, "clips")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		clip := filepath.Join(dir, "clip.mp4")
		if err := os.WriteFile(clip, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		// A sparse file reports its full size without occupying the disk.
		if err := os.Truncate(clip, size); err != nil {
			t.Fatal(err)
		}
	}
	rec.RefreshStats()

	mgr := camera.NewManager(nil, nil, config.MotionConfig{}, nil, nil, nil, nil, "", 85, config.RecordingConfig{}, nil, nil, nil, nil)
	srv := New(config.APIConfig{Host: "127.0.0.1", Port: 0}, nil, db)
	srv.SetVersion("test")
	srv.SetSubsystems(mgr, rec, nil, nil, nil, "", nil, nil, config.WebRTCConfig{})
	return srv
}

func getBody(t *testing.T, srv *Server, path string) string {
	t.Helper()
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", path, w.Code, w.Body.String())
	}
	return w.Body.String()
}

// The dashboard, the Settings system card and the Storage page each show how
// much recordings occupy. All three must show segments plus clips.
func TestStorageUsedFigureAgreesAcrossPages(t *testing.T) {
	srv := newStorageFigureServer(t)

	var breakdown struct {
		Recording struct {
			UsedBytes int64 `json:"used_bytes"`
		} `json:"recording"`
	}
	if err := json.Unmarshal([]byte(getBody(t, srv, "/api/storage")), &breakdown); err != nil {
		t.Fatal(err)
	}
	if breakdown.Recording.UsedBytes != 26*gib {
		t.Fatalf("storage page used_bytes = %d, want %d", breakdown.Recording.UsedBytes, 26*gib)
	}
	want := formatBytes(breakdown.Recording.UsedBytes)
	if want != "26 GB" {
		t.Fatalf("formatBytes(26 GiB) = %q, want \"26 GB\"", want)
	}

	dashboard := getBody(t, srv, "/partials/dashboard-stats")
	if !strings.Contains(dashboard, `<span class="stat-value">`+want+`</span> stored`) {
		t.Errorf("dashboard does not show %q as storage used:\n%s", want, dashboard)
	}

	system := getBody(t, srv, "/partials/system")
	if !strings.Contains(system, `<span class="key">Total</span><span class="val">`+want+`</span>`) {
		t.Errorf("settings system card does not show %q as the total:\n%s", want, system)
	}
}

// Each camera row in Settings is that camera's segments plus clips, listed
// largest first, so the rows add up to the total and keep a stable order.
func TestSystemPartialStorageRowsIncludeClips(t *testing.T) {
	srv := newStorageFigureServer(t)
	system := getBody(t, srv, "/partials/system")

	front := strings.Index(system, `<span class="key">Front Door</span><span class="val">25 GB</span>`)
	garage := strings.Index(system, `<span class="key">Garage</span><span class="val">1.0 GB</span>`)
	if front < 0 || garage < 0 {
		t.Fatalf("camera rows missing or wrong (front=%d garage=%d):\n%s", front, garage, system)
	}
	if front > garage {
		t.Errorf("rows are not ordered largest first")
	}
}

func storageFailureFixture(t *testing.T) (*Server, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "storage.db")
	srv := storageFigureServer(t, path)
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return srv, conn
}

func TestStorageRefreshFailureAndRecovery(t *testing.T) {
	srv, conn := storageFailureFixture(t)
	checkTotals := func() {
		t.Helper()
		metrics := getBody(t, srv, "/metrics")
		if !strings.Contains(metrics, "vedetta_storage_metrics_available 1\n") ||
			!strings.Contains(metrics, "vedetta_storage_bytes 21474836480\n") ||
			!strings.Contains(getBody(t, srv, "/partials/dashboard-stats"), "26 GB</span> stored") ||
			!strings.Contains(getBody(t, srv, "/api/storage"), `"used_bytes":27917287424`) {
			t.Fatal("expected 20 GiB of segments and 26 GiB including clips")
		}
	}
	checkTotals()
	// A count still succeeds while the size query fails.
	if _, err := conn.Exec("ALTER TABLE segments RENAME COLUMN size_bytes TO missing_size"); err != nil {
		t.Fatal(err)
	}
	srv.recorder.RefreshStats()
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/storage", nil))
	if w.Code != http.StatusInternalServerError {
		t.Errorf("warm storage cache masked a failed refresh with HTTP %d", w.Code)
	}
	metrics := getBody(t, srv, "/metrics")
	if strings.Contains(metrics, "vedetta_storage_bytes ") ||
		!strings.Contains(metrics, "vedetta_storage_metrics_available 0\n") ||
		!strings.Contains(metrics, "vedetta_segments 1\n") ||
		!strings.Contains(metrics, "vedetta_disk_available_bytes ") {
		t.Error("expected unavailable storage bytes with independent counts and disk metrics intact")
	}
	for path, want := range map[string][]string{
		"/api/health":               {`"used_bytes":null`, `"used":"n/a"`, `"status":"degraded"`, `"projection":null`},
		"/api/system":               {`"storage_bytes":null`, `"storage":"n/a"`},
		"/partials/dashboard-stats": {`<span class="stat-value">n/a</span> stored`},
		"/partials/system":          {`Total</span><span class="val">n/a`, `Segments</span><span class="val">n/a`},
	} {
		body := getBody(t, srv, path)
		for _, field := range want {
			if !strings.Contains(body, field) {
				t.Errorf("%s missing %s", path, field)
			}
		}
		if strings.Contains(body, "storage-bar-fill") {
			t.Errorf("%s shows incomplete camera totals", path)
		}
	}
	if _, err := conn.Exec("ALTER TABLE segments RENAME COLUMN missing_size TO size_bytes"); err != nil {
		t.Fatal(err)
	}
	srv.recorder.RefreshStats()
	checkTotals()
}

func TestStorageBreakdownRejectsPartialReads(t *testing.T) {
	for _, tc := range []struct{ name, fail, recover string }{
		{"segments", "ALTER TABLE segments RENAME COLUMN path TO missing_path", "ALTER TABLE segments RENAME COLUMN missing_path TO path"},
		{"snapshots", "ALTER TABLE events RENAME COLUMN snapshot_path TO missing_path", "ALTER TABLE events RENAME COLUMN missing_path TO snapshot_path"},
		{"overflow", `UPDATE segments SET size_bytes = 9223372036854775807;
			INSERT INTO segments (camera, path, start_time, end_time, size_bytes)
			SELECT camera, 'extra.mp4', start_time, end_time, 1 FROM segments`,
			"DELETE FROM segments WHERE path = 'extra.mp4'; UPDATE segments SET size_bytes = 21474836480"},
		// The oldest timestamp is valid, but the chart also contains a truncated date.
		{"daily", `INSERT INTO segments (camera, path, start_time, end_time, size_bytes)
			SELECT camera, 'old.mp4', datetime('now', '-40 days'), end_time, 1 FROM segments
			UNION ALL
			SELECT camera, 'bad.mp4', substr(date('now', '-12 days'), 1, 9), end_time, 1 FROM segments`,
			"DELETE FROM segments WHERE path IN ('old.mp4', 'bad.mp4')"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, conn := storageFailureFixture(t)
			if _, err := conn.Exec(tc.fail); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			srv.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/storage", nil))
			if w.Code != http.StatusInternalServerError {
				t.Errorf("partial storage response returned HTTP %d", w.Code)
			}
			if _, err := conn.Exec(tc.recover); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(getBody(t, srv, "/api/storage"), `"used_bytes":27917287424`) {
				t.Error("did not recover the complete 26 GiB immediately after the failed read")
			}
		})
	}
}

func TestStorageProjectionReadFailure(t *testing.T) {
	srv, conn := storageFailureFixture(t)
	if !strings.Contains(getBody(t, srv, "/api/health"), `"daily_ingest_bytes":21474836480`) {
		t.Fatal("expected a projection before the history read failed")
	}
	for _, query := range []string{
		"ALTER TABLE segments RENAME COLUMN start_time TO missing_time",
		"ALTER TABLE segments RENAME COLUMN missing_time TO start_time; UPDATE segments SET start_time = 'bad timestamp'",
	} {
		if _, err := conn.Exec(query); err != nil {
			t.Fatal(err)
		}
		srv.recorder.RefreshStats()
		health := getBody(t, srv, "/api/health")
		if !strings.Contains(health, `"status":"degraded"`) || !strings.Contains(health, `"projection":null`) || !strings.Contains(health, `"used_bytes":21474836480`) {
			t.Errorf("expected measured usage without a projection after %s", query)
		}
	}
}

func TestStorageEmptyAfterFirstRefresh(t *testing.T) {
	srv, _ := newTestServer(t)
	if !strings.Contains(getBody(t, srv, "/api/system"), `"storage_bytes":null`) ||
		!strings.Contains(getBody(t, srv, "/api/health"), `"disk_available":"n/a"`) ||
		strings.Contains(getBody(t, srv, "/metrics"), "vedetta_disk_available_bytes ") {
		t.Error("startup reported a measurement")
	}
	srv.recorder.RefreshStats()
	metrics := getBody(t, srv, "/metrics")
	if !strings.Contains(metrics, "vedetta_storage_metrics_available 1\n") ||
		!strings.Contains(metrics, "vedetta_storage_bytes 0\n") ||
		!strings.Contains(getBody(t, srv, "/api/system"), `"storage_bytes":0`) {
		t.Error("expected measured zero usage")
	}
}

func TestStorageVolumeLossAndRecovery(t *testing.T) {
	srv := newStorageFigureServer(t)
	root := srv.recorder.Path()
	if !strings.Contains(getBody(t, srv, "/api/storage"), `"used_bytes":27917287424`) {
		t.Fatal("expected 26 GiB before disconnect")
	}
	offline := filepath.Join(t.TempDir(), "offline")
	if err := os.Rename(root, offline); err != nil {
		t.Fatal(err)
	}
	// The empty mount point has measurable free space on the wrong disk.
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, refresh := range []bool{false, true} {
		if refresh {
			srv.recorder.RefreshStats()
		}
		w := httptest.NewRecorder()
		srv.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/storage", nil))
		if w.Code != http.StatusInternalServerError {
			t.Errorf("empty mount returned HTTP %d (refresh %v)", w.Code, refresh)
		}
	}
	health := getBody(t, srv, "/api/health")
	for _, want := range []string{`"disk_available":"n/a"`, `"disk_low":null`, `"status":"degraded"`, `"projection":null`, `"used_bytes":21474836480`} {
		if !strings.Contains(health, want) {
			t.Errorf("health missing %s", want)
		}
	}
	metrics := getBody(t, srv, "/metrics")
	if strings.Contains(metrics, "vedetta_disk_available_bytes ") || strings.Contains(metrics, "vedetta_disk_low ") ||
		!strings.Contains(metrics, "vedetta_storage_bytes 21474836480\n") {
		t.Error("expected segment measurements without disk metrics")
	}
	if !strings.Contains(getBody(t, srv, "/partials/dashboard-stats"), "n/a</span> stored") ||
		!strings.Contains(getBody(t, srv, "/partials/system"), "Segments</span><span class=\"val\">1") {
		t.Error("expected unavailable combined total and a measured segment count")
	}
	if err := os.Truncate(filepath.Join(offline, "garage", "clips", "clip.mp4"), 2*gib); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(offline, root); err != nil {
		t.Fatal(err)
	}
	srv.recorder.RefreshStats()
	if !strings.Contains(getBody(t, srv, "/api/storage"), `"used_bytes":28991029248`) ||
		!strings.Contains(getBody(t, srv, "/partials/dashboard-stats"), "27 GB</span> stored") ||
		!strings.Contains(getBody(t, srv, "/metrics"), "vedetta_disk_available_bytes ") {
		t.Error("expected fresh 27 GiB and disk metrics after reconnect")
	}
}

func TestStorageUncreatedSnapshotDirectory(t *testing.T) {
	srv, _ := newTestServer(t)
	var out struct {
		Snapshots struct {
			DiskAvailable json.RawMessage `json:"disk_available"`
		} `json:"snapshots"`
	}
	if err := json.Unmarshal([]byte(getBody(t, srv, "/api/storage")), &out); err != nil {
		t.Fatal(err)
	}
	if string(out.Snapshots.DiskAvailable) != "null" {
		t.Errorf("uncreated snapshot directory free space = %s, want null", out.Snapshots.DiskAvailable)
	}
}

func TestStorageUnavailableClipUsage(t *testing.T) {
	srv, db := newTestServer(t)
	srv.recorder.RegisterCamera("porch", "")
	root := srv.recorder.Path()
	if err := os.WriteFile(filepath.Join(root, "porch"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	seedSegment(t, db, "porch", filepath.Join(root, "porch", "a.mp4"), now.Add(-time.Hour), now, 1024)
	srv.recorder.RefreshStats()
	health := getBody(t, srv, "/api/health")
	for _, want := range []string{`"clip_bytes":null`, `"status":"degraded"`, `"used_bytes":1024`, `"projection":{`} {
		if !strings.Contains(health, want) {
			t.Errorf("health missing %s during clip failure", want)
		}
	}
	if err := os.Remove(filepath.Join(root, "porch")); err != nil {
		t.Fatal(err)
	}
	srv.recorder.RefreshStats()
	if !strings.Contains(getBody(t, srv, "/api/health"), `"clip_bytes":0`) {
		t.Error("missing measured zero after recovery")
	}
}
