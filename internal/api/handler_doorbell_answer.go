package api

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/rvben/vedetta/internal/camera"
)

// AnswerDoorbell returns the first saved answer, including on a retry
// or when two viewers open the same ring together.
func (s *Server) AnswerDoorbell(w http.ResponseWriter, r *http.Request, name string, eventID string) {
	answeredBy := ""
	if p := principalFromContext(r.Context()); p != nil {
		answeredBy = p.Username
	}
	answeredAt := time.Now().UTC()
	first, err := s.db.UpdateEventAnswered(eventID, name, answeredAt, answeredBy)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if first {
		s.broadcastSSE("doorbell_answered", map[string]string{
			"event_id":    eventID,
			"camera":      name,
			"answered_by": answeredBy,
		})
		if s.doorbellMetrics != nil {
			s.doorbellMetrics.recordAnswer(name)
		}
		slog.Info("doorbell answered", "camera", name, "event", eventID, "by", answeredBy)
	} else {
		ev, err := s.db.GetEventByID(eventID)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if ev == nil || ev.Kind != camera.EventKindDoorbell || ev.CameraName != name || ev.AnsweredAt.IsZero() {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "ring not found"})
			return
		}
		answeredAt, answeredBy = ev.AnsweredAt, ev.AnsweredBy
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"event_id":    eventID,
		"answered_at": answeredAt.UTC().Format(time.RFC3339),
		"answered_by": answeredBy,
	})
}
