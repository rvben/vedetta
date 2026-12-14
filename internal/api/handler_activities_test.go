package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/storage"
)

func TestListActivitiesReturnsGroupedReviewItems(t *testing.T) {
	srv, db := newTestServer(t)
	start := time.Now().Add(-time.Hour).UTC()
	seedEvent(t, db, "person", "front_door", "person", 0.92, start)
	seedEvent(t, db, "car", "front_door", "car", 0.84, start.Add(30*time.Second))
	seedEvent(t, db, "garden", "garden", "cat", 0.75, start.Add(10*time.Second))

	req := httptest.NewRequest(http.MethodGet, "/api/activities?camera=front_door&limit=1", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Items []struct {
			Camera     string    `json:"camera"`
			EventCount int       `json:"event_count"`
			State      string    `json:"state"`
			ClosesAt   time.Time `json:"closes_at"`
		} `json:"items"`
		Total   int  `json:"total"`
		HasMore bool `json:"has_more"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Total != 1 || len(body.Items) != 1 || body.Items[0].Camera != "front_door" || body.Items[0].EventCount != 2 {
		t.Fatalf("unexpected activity response: %+v", body)
	}
	if body.Items[0].State != "open" || body.Items[0].ClosesAt.IsZero() {
		t.Fatalf("missing lifecycle fields: %+v", body.Items[0])
	}
	if body.HasMore {
		t.Error("has_more = true, want false")
	}

	req = httptest.NewRequest(http.MethodGet, "/api/activities?state=finalized", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("state filter status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Total != 0 || len(body.Items) != 0 {
		t.Fatalf("finalized filter returned open activities: %+v", body)
	}
}

func TestGetActivityIncludesEvidenceAndNotFound(t *testing.T) {
	srv, db := newTestServer(t)
	start := time.Now().Add(-time.Hour).UTC()
	event := camera.Event{
		ID: "doorbell", CameraName: "front_door", Label: "person", Score: 0.9,
		Box: [4]int{10, 20, 100, 200}, Timestamp: start,
		Category: camera.CategoryAlert, Kind: camera.EventKindDoorbell,
	}
	if err := db.SaveEvent(event); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/activities/act_doorbell", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		HasDoorbell    bool                     `json:"has_doorbell"`
		MissedDoorbell bool                     `json:"missed_doorbell"`
		Grouping       storage.ActivityGrouping `json:"grouping"`
		Events         []camera.Event           `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.HasDoorbell || !body.MissedDoorbell || len(body.Events) != 1 {
		t.Fatalf("unexpected activity detail: %+v", body)
	}
	if body.Grouping.Strategy != "camera_local_quiet_period" || body.Grouping.QuietPeriodSeconds != 90 {
		t.Fatalf("unexpected grouping explanation: %+v", body.Grouping)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/activities/missing", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d", rec.Code)
	}
}

func TestActivityEvidenceCorrectionAPIExcludesAndRestores(t *testing.T) {
	srv, db := newTestServer(t)
	start := time.Now().Add(-time.Hour).UTC()
	seedEvent(t, db, "person", "front_door", "person", 0.92, start)
	seedEvent(t, db, "car", "front_door", "car", 0.84, start.Add(30*time.Second))

	req := httptest.NewRequest(http.MethodPost,
		"/api/activities/act_person/evidence/car/exclude",
		strings.NewReader(`{"reason":"Wrong incident"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("exclude status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var corrected storage.Activity
	if err := json.Unmarshal(rec.Body.Bytes(), &corrected); err != nil {
		t.Fatal(err)
	}
	if corrected.EventCount != 1 || len(corrected.ExcludedEvidence) != 1 {
		t.Fatalf("corrected activity = %+v", corrected)
	}
	if correction := corrected.ExcludedEvidence[0]; correction.Event.ID != "car" || correction.Reason != "Wrong incident" || correction.Actor != "local" {
		t.Fatalf("correction = %+v", correction)
	}

	req = httptest.NewRequest(http.MethodPost,
		"/api/activities/act_person/evidence/car/restore", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var restored storage.Activity
	if err := json.Unmarshal(rec.Body.Bytes(), &restored); err != nil {
		t.Fatal(err)
	}
	if restored.EventCount != 2 || len(restored.ExcludedEvidence) != 0 {
		t.Fatalf("restored activity = %+v", restored)
	}
}

func TestActivityEvidenceCorrectionAPIProtectsSoleEvidence(t *testing.T) {
	srv, db := newTestServer(t)
	seedEvent(t, db, "only", "front_door", "person", 0.92, time.Now().Add(-time.Hour).UTC())

	req := httptest.NewRequest(http.MethodPost,
		"/api/activities/act_only/evidence/only/exclude", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestGetActivityCounts(t *testing.T) {
	srv, db := newTestServer(t)
	seedEvent(t, db, "today", "front", "person", 0.9, time.Now().Add(-time.Minute))
	seedEvent(t, db, "old", "front", "person", 0.9, time.Now().Add(-48*time.Hour))

	req := httptest.NewRequest(http.MethodGet, "/api/activities/counts", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Total     int `json:"total"`
		Today     int `json:"today"`
		Open      int `json:"open"`
		Finalized int `json:"finalized"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Total != 2 || body.Today != 1 || body.Open != 2 || body.Finalized != 0 {
		t.Fatalf("counts = %+v, want total=2 today=1 open=2 finalized=0", body)
	}
}

func TestActivityPartialsExposeIncidentAndEvidence(t *testing.T) {
	srv, db := newTestServer(t)
	start := time.Now().Add(-time.Hour).UTC()
	for _, event := range []camera.Event{
		{ID: "person", CameraName: "front_door", Label: "person", SubLabel: "Alex", Score: 0.92, Box: [4]int{10, 20, 100, 200}, Timestamp: start},
		{ID: "car", CameraName: "front_door", Label: "car", Score: 0.84, Box: [4]int{10, 20, 100, 200}, Timestamp: start.Add(30 * time.Second)},
	} {
		if err := db.SaveEvent(event); err != nil {
			t.Fatal(err)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/partials/activities-gallery", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("gallery status = %d, body = %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"activity-card", "Alex", "2 events", "/activity.html?id=act_person", "data-event-time=", "Collecting evidence"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("activity gallery missing %q: %s", want, rec.Body.String())
		}
	}

	req = httptest.NewRequest(http.MethodGet, "/partials/activity/act_person?camera=front_door&q=Alex", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail status = %d, body = %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{
		"activity-review-layout",
		"Activity summary",
		"Evidence",
		"Why these belong together",
		"no more than 90 seconds apart",
		"Exclude Person evidence from this activity",
		"/event.html?id=person&amp;activity=act_person&amp;camera=front_door&amp;q=Alex",
		"/event.html?id=car&amp;activity=act_person&amp;camera=front_door&amp;q=Alex",
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("activity detail missing %q: %s", want, rec.Body.String())
		}
	}

	if _, err := db.ExcludeActivityEvidence("act_person", "car", "Wrong incident", "alex"); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/partials/activity/act_person", nil)
	rec = httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	for _, want := range []string{"Excluded evidence", "Wrong incident · by alex", "Restore Car evidence to this activity"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("corrected activity detail missing %q: %s", want, rec.Body.String())
		}
	}
}

// The detail pages build their breadcrumb and tab title in the browser, so the
// partials carry the camera's display name and a machine-readable time for the
// browser to localize; a raw camera key or a pre-formatted UTC string would be
// shown to the viewer as is.
func TestDetailPartialsCarryDisplayNameAndLocalizableTimes(t *testing.T) {
	srv, db := newTestServer(t)
	at := time.Date(2026, 11, 24, 19, 28, 16, 0, time.UTC)
	if err := db.SaveEvent(camera.Event{
		ID: "person", CameraName: "front_door", Label: "person", Score: 0.92,
		Box: [4]int{10, 20, 100, 200}, Timestamp: at,
	}); err != nil {
		t.Fatal(err)
	}

	fetch := func(path string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body = %s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	activity := fetch("/partials/activity/act_person")
	for _, want := range []string{
		`data-activity-camera-name="Front Door"`,
		// An evidence row sits under the activity's own date, so it is marked
		// for clock-only display.
		`<time class="time-clock" datetime="2026-11-24T19:28:16Z">19:28:16 UTC</time>`,
	} {
		if !strings.Contains(activity, want) {
			t.Errorf("activity detail missing %q: %s", want, activity)
		}
	}

	event := fetch("/partials/event/person")
	for _, want := range []string{
		`data-event-camera-name="Front Door"`,
		`data-event-time="2026-11-24T19:28:16Z"`,
		`<span class="key">Camera</span><span class="val">Front Door</span>`,
		`<span class="key">Label</span><span class="val">Person</span>`,
	} {
		if !strings.Contains(event, want) {
			t.Errorf("event detail missing %q: %s", want, event)
		}
	}
}

func TestBroadcastActivitySSE(t *testing.T) {
	srv, _ := newTestServer(t)
	client := make(chan []byte, 1)
	srv.sseMu.Lock()
	srv.sseClients[client] = struct{}{}
	srv.sseMu.Unlock()
	srv.BroadcastActivitySSE("activity_finalized", storage.Activity{
		ID: "act_1", State: storage.ActivityStateFinalized,
	})
	select {
	case message := <-client:
		body := string(message)
		if !strings.Contains(body, "event: activity_finalized") || !strings.Contains(body, `"id":"act_1"`) {
			t.Fatalf("SSE message = %q", body)
		}
	case <-time.After(time.Second):
		t.Fatal("activity SSE was not broadcast")
	}
}

func TestActivityFalsePositive(t *testing.T) {
	srv, db := newTestServer(t)
	saveSnapshotEvent(t, db, "wrong", 320, 180)
	call := func(method, activity string, code int) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/activities/"+activity+"/evidence/wrong/false-positive", nil)
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, req)
		if rec.Code != code {
			t.Fatalf("%s got %d: %.150s", method, rec.Code, rec.Body.String())
		}
	}
	call(http.MethodPut, "act_other", 404)
	call(http.MethodPut, "act_wrong", 200)
	call(http.MethodPut, "act_wrong", 200)
	check := func(want string, marked bool) {
		t.Helper()
		a, err := db.GetActivityByID("act_wrong")
		if err != nil || a.Category != want || len(a.Events) != 1 {
			t.Fatalf("wrong priority or lost evidence: %+v %v", a, err)
		}
		n, err := db.CountActivitiesFiltered(storage.ActivityFilters{Category: camera.CategoryAlert})
		if err != nil || (n == 0) != marked {
			t.Fatalf("alert results=%d err=%v", n, err)
		}
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/partials/activity/act_wrong", nil))
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "Undo false positive") != marked {
			t.Fatalf("feedback state missing, status %d", rec.Code)
		}
	}
	check(camera.CategoryDetection, true)
	call(http.MethodDelete, "act_wrong", 200)
	check(camera.CategoryAlert, false)
}

func TestFeedbackGainsReferenceWhenSnapshotArrives(t *testing.T) {
	_, db := newTestServer(t)
	seedEvent(t, db, "later", "garage", "person", .8, time.Now())
	if _, err := db.SetFalsePositive("act_later", "later", "local", true, nil); err != nil {
		t.Fatal(err)
	}
	ref := &camera.Reference{Label: "person", Width: 320, Height: 240, Box: [4]int{10, 20, 100, 200}, Pixels: make([]byte, 192)}
	if _, err := db.SetFalsePositive("act_later", "later", "local", true, ref); err != nil {
		t.Fatal(err)
	}
	refs, err := db.FalsePositives("garage")
	if err != nil || len(refs) != 1 || refs[0].EventID != "later" {
		t.Fatalf("expected one visual reference, got %d: %v", len(refs), err)
	}
	if err := db.DeleteEvent("later"); err != nil {
		t.Fatal(err)
	}
	if refs, err := db.FalsePositives("garage"); err != nil || len(refs) != 0 {
		t.Fatal("feedback survived event deletion")
	}
}
