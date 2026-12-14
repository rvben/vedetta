package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/storage"
)

const maxActivityPageSize = 200

func (s *Server) ListActivities(w http.ResponseWriter, r *http.Request, params ListActivitiesParams) {
	filters := storage.ActivityFilters{}
	if params.Camera != nil {
		filters.Camera = *params.Camera
	}
	if params.Label != nil {
		filters.Label = *params.Label
	}
	if params.Zone != nil {
		filters.Zone = *params.Zone
	}
	if params.Object != nil {
		filters.Object = *params.Object
	}
	if params.Category != nil {
		filters.Category = string(*params.Category)
	}
	if params.Kind != nil {
		filters.Kind = *params.Kind
	}
	if params.State != nil {
		filters.State = storage.ActivityState(*params.State)
	}
	if params.Q != nil {
		filters.Search = *params.Q
	}
	if params.After != nil {
		filters.After = *params.After
	}
	if params.Before != nil {
		filters.Before = *params.Before
	}

	limit := 50
	if params.Limit != nil && *params.Limit > 0 {
		limit = min(*params.Limit, maxActivityPageSize)
	}
	offset := 0
	if params.Offset != nil && *params.Offset >= 0 {
		offset = *params.Offset
	}

	activities, err := s.db.QueryActivitiesFiltered(filters, limit, offset)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if activities == nil {
		activities = []storage.Activity{}
	}
	s.filterActivities(activities)
	total, err := s.db.CountActivitiesFiltered(filters)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"items":    activities,
		"total":    total,
		"limit":    limit,
		"offset":   offset,
		"has_more": offset+len(activities) < total,
	})
}

func (s *Server) GetActivityCounts(w http.ResponseWriter, r *http.Request) {
	total, err := s.db.CountActivitiesFiltered(storage.ActivityFilters{})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	now := time.Now()
	today, err := s.db.CountActivitiesFiltered(storage.ActivityFilters{
		After: time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()),
	})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	open, err := s.db.CountActivitiesFiltered(storage.ActivityFilters{State: storage.ActivityStateOpen})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	finalized, err := s.db.CountActivitiesFiltered(storage.ActivityFilters{State: storage.ActivityStateFinalized})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{
		"total": total, "today": today, "open": open, "finalized": finalized,
	})
}

func (s *Server) GetActivity(w http.ResponseWriter, r *http.Request, id string) {
	activity, err := s.db.GetActivityByID(id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if activity == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "activity not found"})
		return
	}
	s.filterActivity(activity)
	writeJSON(w, http.StatusOK, activity)
}

func (s *Server) ExcludeActivityEvidence(w http.ResponseWriter, r *http.Request, id string, eventID string) {
	var request ActivityEvidenceCorrectionRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid correction request"})
		return
	}
	reason := ""
	if request.Reason != nil {
		reason = *request.Reason
	}
	if utf8.RuneCountInString(reason) > 240 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "reason must be 240 characters or fewer"})
		return
	}

	activity, err := s.db.ExcludeActivityEvidence(id, eventID, reason, storageActor(r))
	if errors.Is(err, storage.ErrActivityNeedsEvidence) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	if errors.Is(err, storage.ErrActivityNotFound) || errors.Is(err, storage.ErrActivityEvidenceMissing) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.filterActivity(activity)
	s.BroadcastActivitySSE("activity_updated", *activity)
	writeJSON(w, http.StatusOK, activity)
}

func (s *Server) RestoreActivityEvidence(w http.ResponseWriter, r *http.Request, id string, eventID string) {
	activity, err := s.db.RestoreActivityEvidence(id, eventID, storageActor(r))
	if errors.Is(err, storage.ErrActivityNotFound) || errors.Is(err, storage.ErrActivityEvidenceMissing) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.filterActivity(activity)
	s.BroadcastActivitySSE("activity_updated", *activity)
	writeJSON(w, http.StatusOK, activity)
}

func (s *Server) filterActivities(activities []storage.Activity) {
	if s.recorder != nil && len(activities) > 0 {
		if filter, _ := s.recorder.EventMediaFilter(); filter != nil {
			for i := range activities {
				filter(&activities[i].PrimaryEvent)
			}
		}
	}
}

func (s *Server) filterActivity(activity *storage.Activity) {
	if s.recorder == nil {
		return
	}
	filter, _ := s.recorder.EventMediaFilter()
	if filter == nil {
		return
	}
	filter(&activity.PrimaryEvent)
	for i := range activity.Events {
		filter(&activity.Events[i])
	}
	for i := range activity.ExcludedEvidence {
		filter(&activity.ExcludedEvidence[i].Event)
	}
}

func (s *Server) MarkFalsePositive(w http.ResponseWriter, r *http.Request, id, eventID string) {
	s.setFalsePositive(w, r, id, eventID, true)
}

func (s *Server) UndoFalsePositive(w http.ResponseWriter, r *http.Request, id, eventID string) {
	s.setFalsePositive(w, r, id, eventID, false)
}

func (s *Server) setFalsePositive(w http.ResponseWriter, r *http.Request, id, eventID string, marked bool) {
	event, err := s.db.GetEventByID(eventID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if event == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "event not found"})
		return
	}
	if event.Kind != camera.EventKindObject {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "only object detections can be marked"})
		return
	}
	var ref *camera.Reference
	if marked && event.SnapshotAvailable {
		img, err := s.loadSnapshotImage(event.SnapshotPath)
		if err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "snapshot unavailable"})
			return
		}
		sample := camera.SnapshotReference(*event, img)
		if len(sample.Pixels) > 0 {
			ref = &sample
		}
	}
	activity, err := s.db.SetFalsePositive(id, eventID, storageActor(r), marked, ref)
	if errors.Is(err, storage.ErrActivityEvidenceMissing) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if s.cameras != nil {
		s.cameras.RefreshFeedback(event.CameraName)
	}
	if marked && ref == nil {
		w.Header().Set("X-Feedback-Scope", "event")
	}
	s.filterActivity(activity)
	s.BroadcastActivitySSE("activity_updated", *activity)
	writeJSON(w, http.StatusOK, activity)
}
