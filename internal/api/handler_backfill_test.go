package api

import (
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/snapshot"
)

type backfillRecognizer struct{ calls int }

func (f *backfillRecognizer) MatchThreshold() float64 { return 0.55 }

func (f *backfillRecognizer) Availability() error { return nil }

func (f *backfillRecognizer) DetectAndEmbed(*image.RGBA, [4]int) []detect.FaceResult {
	f.calls++
	return []detect.FaceResult{{Embedding: []float32{1, 0}, Confidence: 0.95}}
}

func requestBackfill(s *Server) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/faces/backfill", nil))
	return w
}

func TestBackfillEventSnapshots(t *testing.T) {
	s, db := newTestServer(t)
	if got := requestBackfill(s).Code; got != http.StatusServiceUnavailable {
		t.Fatalf("disabled recognizer returned %d", got)
	}
	detector := &backfillRecognizer{}
	s.faceRecognizer = detector
	img := image.NewRGBA(image.Rect(0, 0, 112, 112))
	save := func(dir, file string) string {
		t.Helper()
		path := filepath.Join(s.snapshotPath, dir, file)
		if err := snapshot.SaveSnapshot(img, path, 85); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// The stored filename can differ from the event ID. The camera no
	// longer has to be in the current configuration.
	event := camera.Event{ID: "original", CameraName: "porch", Timestamp: time.Now().UTC(),
		SnapshotPath: save("porch", "archived.jpg"), SnapshotAvailable: true}
	if err := db.SaveEvent(event); err != nil {
		t.Fatal(err)
	}
	save("porch", "orphan.jpg")
	save("other", "original.jpg")
	if s.recorder.SaveFaceCrop(img) == "" || s.recorder.SaveObjectCrop(img, [4]int{0, 0, 112, 112}, 7) == "" {
		t.Fatal("expected saved identification crops")
	}
	for i, want := range []int{1, 0} {
		w := requestBackfill(s)
		var got struct{ Scanned, Faces, Skipped int }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("backfill returned %d: %s", w.Code, w.Body)
		}
		if detector.calls != 1 || got.Scanned != want || got.Faces != want || got.Skipped != i {
			t.Fatalf("run %d: %d inference calls, progress %+v", i+1, detector.calls, got)
		}
	}
	faces, err := db.ListUnmatchedFaces(10)
	if err != nil || len(faces) != 1 || faces[0].EventID != event.ID || faces[0].Camera != event.CameraName {
		t.Fatalf("saved faces %+v, error %v", faces, err)
	}
}

func TestBackfillUnrelatedDirectory(t *testing.T) {
	s, db := newTestServer(t)
	s.faceRecognizer = &backfillRecognizer{}
	path := filepath.Join(s.snapshotPath, "porch", "one.jpg")
	if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 112, 112)), path, 85); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveEvent(camera.Event{ID: "one", CameraName: "porch", Timestamp: time.Now(), SnapshotPath: path, SnapshotAvailable: true}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.snapshotPath, "unrelated")
	if err := os.Mkdir(dir, 0000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
	if _, err := os.ReadDir(dir); err == nil {
		t.Skip("host permits listing a mode 000 directory")
	}
	w := requestBackfill(s)
	var got struct{ Scanned, Faces int }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Scanned != 1 || got.Faces != 1 {
		t.Fatalf("backfill returned %d: %s", w.Code, w.Body)
	}
}

func TestBackfillRelativeSnapshotDirectory(t *testing.T) {
	s, db := newTestServer(t)
	detector := &backfillRecognizer{}
	s.faceRecognizer = detector
	dir := s.snapshotPath
	t.Chdir(filepath.Dir(dir))
	s.snapshotPath = filepath.Base(dir)
	for _, root := range []string{dir, s.snapshotPath, "reserve"} {
		id := filepath.Base(root)
		if filepath.IsAbs(root) {
			id = "absolute"
		}
		path := filepath.Join(root, "porch", id+".jpg")
		if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 112, 112)), path, 85); err != nil {
			t.Fatal(err)
		}
		if err := db.SaveEvent(camera.Event{ID: id, CameraName: "porch", Timestamp: time.Now(), SnapshotPath: path, SnapshotAvailable: true}); err != nil {
			t.Fatal(err)
		}
	}
	w := requestBackfill(s)
	if w.Code != http.StatusOK || detector.calls != 2 {
		t.Fatalf("expected two primary snapshots, got %d calls and HTTP %d: %s", detector.calls, w.Code, w.Body)
	}
}

func TestBackfillUnavailableFaceIndex(t *testing.T) {
	s, db := newTestServer(t)
	detector := &backfillRecognizer{}
	s.faceRecognizer = detector
	if err := os.Mkdir(s.snapshotPath, 0755); err != nil {
		t.Fatal(err)
	}
	dropTable(t, db, "faces")
	w := requestBackfill(s)
	if w.Code != http.StatusInternalServerError || detector.calls != 0 {
		t.Fatalf("unreadable face index returned %d: %s", w.Code, w.Body)
	}
}

func TestBackfillCameraDirectoryCase(t *testing.T) {
	s, db := newTestServer(t)
	detector := &backfillRecognizer{}
	s.faceRecognizer = detector
	dir := filepath.Join(s.snapshotPath, "Garage")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.snapshotPath, "garage", "one.jpg")
	if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 112, 112)), path, 85); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveEvent(camera.Event{ID: "one", CameraName: "garage", Timestamp: time.Now(), SnapshotPath: path, SnapshotAvailable: true}); err != nil {
		t.Fatal(err)
	}
	w := requestBackfill(s)
	if w.Code != http.StatusOK || detector.calls != 1 {
		t.Fatalf("camera snapshot skipped, got %d calls and HTTP %d: %s", detector.calls, w.Code, w.Body)
	}
}

type twoFaceRecognizer struct{ backfillRecognizer }

func (f *twoFaceRecognizer) DetectAndEmbed(*image.RGBA, [4]int) []detect.FaceResult {
	f.calls++
	return []detect.FaceResult{
		{Embedding: []float32{1, 0}, Confidence: 0.95},
		{Embedding: []float32{0, 1}, Confidence: 0.75},
	}
}

func TestBackfillRetryAfterFaceWriteFailure(t *testing.T) {
	s, db := newTestServer(t)
	detector := &twoFaceRecognizer{}
	s.faceRecognizer = detector
	path := filepath.Join(s.snapshotPath, "porch", "pair.jpg")
	if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 112, 112)), path, 85); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveEvent(camera.Event{ID: "pair", CameraName: "porch", Timestamp: time.Now(), SnapshotPath: path, SnapshotAvailable: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Raw().Exec(`CREATE TRIGGER reject_second BEFORE INSERT ON faces
		WHEN NEW.confidence < 0.8 BEGIN SELECT RAISE(ABORT, 'second face failed'); END`); err != nil {
		t.Fatal(err)
	}
	w := requestBackfill(s)
	var failed struct{ Error string }
	if json.Unmarshal(w.Body.Bytes(), &failed) != nil || failed.Error == "" {
		t.Errorf("write failure reported success: %s", w.Body)
	}
	if faces, err := db.ListUnmatchedFaces(10); err != nil || len(faces) != 0 {
		t.Errorf("partial event left %d faces, error %v", len(faces), err)
	}
	if _, err := db.Raw().Exec("DROP TRIGGER reject_second"); err != nil {
		t.Fatal(err)
	}
	w = requestBackfill(s)
	var got struct{ Faces, Scanned int }
	if json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Faces != 2 || got.Scanned != 1 || detector.calls != 2 {
		t.Errorf("retry made %d total calls: %s", detector.calls, w.Body)
	}
	if faces, err := db.ListUnmatchedFaces(10); err != nil || len(faces) != 2 {
		t.Errorf("retry left %d faces, error %v", len(faces), err)
	}
}

func TestBackfillUnreadableImage(t *testing.T) {
	s, db := newTestServer(t)
	s.faceRecognizer = &backfillRecognizer{}
	for _, id := range []string{"broken", "expired", "valid"} {
		path := filepath.Join(s.snapshotPath, "porch", id+".jpg")
		if id == "valid" {
			if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 112, 112)), path, 85); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.SaveEvent(camera.Event{ID: id, CameraName: "porch", Timestamp: time.Now(), SnapshotPath: path, SnapshotAvailable: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(s.snapshotPath, "porch", "broken.jpg"), []byte("truncated"), 0600); err != nil {
		t.Fatal(err)
	}
	w := requestBackfill(s)
	var got struct {
		Scanned, Faces, Unreadable int
		Done                       bool
	}
	if json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.Done || got.Scanned != 1 || got.Faces != 1 || got.Unreadable != 1 {
		t.Fatalf("want one unreadable and one scanned snapshot: %s", w.Body)
	}
}

func TestBackfillProgressAfterFailure(t *testing.T) {
	s, db := newTestServer(t)
	s.faceRecognizer = &backfillRecognizer{}
	for i := range 21 {
		id := fmt.Sprintf("event-%02d", i)
		path := filepath.Join(s.snapshotPath, "porch", id+".jpg")
		if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 112, 112)), path, 85); err != nil {
			t.Fatal(err)
		}
		if err := db.SaveEvent(camera.Event{ID: id, CameraName: "porch", Timestamp: time.Now(), SnapshotPath: path, SnapshotAvailable: true}); err != nil {
			t.Fatal(err)
		}
	}
	// All faces match. Reject a centroid update after the first progress line.
	if _, err := db.Raw().Exec(`CREATE TRIGGER reject_update BEFORE UPDATE OF centroid ON people
		WHEN (SELECT COUNT(*) FROM faces) = 21 BEGIN SELECT RAISE(ABORT, 'update failed'); END`); err != nil {
		t.Fatal(err)
	}
	type report struct {
		Done                             *bool
		Scanned, Faces, Skipped, Matched int
		Error                            string
	}
	w := requestBackfill(s)
	decoder := json.NewDecoder(w.Body)
	for _, failed := range []bool{false, true} {
		var line report
		if err := decoder.Decode(&line); err != nil || line.Done == nil || *line.Done ||
			line.Scanned != 20 || line.Faces != 20 || line.Matched != 18 || (line.Error != "") != failed {
			t.Fatalf("want 20 committed snapshots, failure %t, got %+v, error %v", failed, line, err)
		}
	}
	if err := decoder.Decode(new(report)); err != io.EOF {
		t.Fatalf("expected stream to end after error, got %v", err)
	}
	if _, err := db.Raw().Exec("DROP TRIGGER reject_update"); err != nil {
		t.Fatal(err)
	}
	w = requestBackfill(s)
	var retry report
	if err := json.Unmarshal(w.Body.Bytes(), &retry); err != nil || retry.Done == nil || !*retry.Done ||
		retry.Skipped != 20 || retry.Scanned != 1 || retry.Faces != 1 || retry.Matched != 1 || retry.Error != "" {
		t.Fatalf("retry should complete only the failed event: %s", w.Body)
	}
}

type expiringRecognizer struct {
	backfillRecognizer
	expire func()
}

func (f *expiringRecognizer) DetectAndEmbed(frame *image.RGBA, box [4]int) []detect.FaceResult {
	if f.calls == 0 {
		f.expire()
	}
	return f.backfillRecognizer.DetectAndEmbed(frame, box)
}

func TestBackfillEventExpiresDuringInference(t *testing.T) {
	s, db := newTestServer(t)
	now := time.Now().UTC()
	s.faceRecognizer = &expiringRecognizer{expire: func() {
		if err := db.DeleteEventsOlderThan(now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}}
	for i, id := range []string{"expired", "valid"} {
		path := filepath.Join(s.snapshotPath, "porch", id+".jpg")
		if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 112, 112)), path, 85); err != nil {
			t.Fatal(err)
		}
		ts := []time.Time{now.Add(-24 * time.Hour), now}[i]
		if err := db.SaveEvent(camera.Event{ID: id, CameraName: "porch", Timestamp: ts, SnapshotPath: path, SnapshotAvailable: true}); err != nil {
			t.Fatal(err)
		}
	}
	w := requestBackfill(s)
	faces, err := db.ListUnmatchedFaces(10)
	if err != nil || len(faces) != 1 || faces[0].EventID != "valid" {
		t.Fatalf("expected only the surviving event, got %d faces, error %v: %s", len(faces), err, w.Body)
	}
}

type heapProbeRecognizer struct {
	backfillRecognizer
	heap int64
}

func (f *heapProbeRecognizer) DetectAndEmbed(*image.RGBA, [4]int) []detect.FaceResult {
	f.heap = backfillHeap()
	return nil
}

func backfillHeap() int64 {
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return int64(stats.HeapAlloc)
}

// Measure the live Go heap when inference starts, including the candidate
// list retained after filtering. Exclude the database and fixture setup.
func BenchmarkBackfillExpiredHistory(b *testing.B) {
	for _, expired := range []int{0, 10000} {
		b.Run(fmt.Sprintf("expired_%d", expired), func(b *testing.B) {
			s, db := newTestServer(b)
			probe := &heapProbeRecognizer{}
			s.faceRecognizer = probe
			path := filepath.Join(s.snapshotPath, "porch", "only.jpg")
			if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 112, 112)), path, 85); err != nil {
				b.Fatal(err)
			}
			now := time.Now()
			if err := db.SaveEvent(camera.Event{ID: "only", CameraName: "porch", Timestamp: now, SnapshotPath: path, SnapshotAvailable: true}); err != nil {
				b.Fatal(err)
			}
			tx, err := db.Raw().Begin()
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			insert, err := tx.Prepare("INSERT INTO events (id,camera,label,score,timestamp,snapshot_path,snapshot_available) VALUES (?, 'old', 'person', 0.9, ?, ?, 0)")
			if err != nil {
				b.Fatal(err)
			}
			defer insert.Close()
			for i := range expired {
				id := fmt.Sprintf("expired-%06d", i)
				if _, err := insert.Exec(id, now, filepath.Join(s.snapshotPath, "old", id+".jpg")); err != nil {
					b.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			var live int64
			b.ReportAllocs()
			for b.Loop() {
				before := backfillHeap()
				w := requestBackfill(s)
				var result struct{ Scanned int }
				if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Scanned != 1 {
					b.Fatalf("expected one snapshot: %s", w.Body)
				}
				live += probe.heap - before
			}
			delta := float64(live) / float64(b.N)
			b.ReportMetric(delta, "heap-delta-B/op")
			if delta > 1<<20 {
				b.Fatalf("one surviving snapshot retained %.0f bytes during inference", delta)
			}
		})
	}
}

type unavailableRecognizer struct {
	backfillRecognizer
	reason error
}

func (f *unavailableRecognizer) Availability() error { return f.reason }

// A scan that finds no faces because the models are missing must not look like
// a scan of snapshots without faces.
func TestBackfillReportsWhyFacesCannotBeDetected(t *testing.T) {
	s, _ := newTestServer(t)
	for _, reason := range []error{detect.ErrFaceRecognitionOff, detect.ErrFaceModelsLoading, detect.ErrFaceModelsFailed} {
		s.faceRecognizer = &unavailableRecognizer{reason: reason}
		w := requestBackfill(s)
		var body map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusServiceUnavailable || body["error"] != reason.Error() {
			t.Errorf("got HTTP %d %q, want 503 %q", w.Code, body["error"], reason)
		}
	}
}
