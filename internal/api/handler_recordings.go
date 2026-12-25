package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/rvben/vedetta/internal/storage"
)

// coverage excludes projected tails and files still waiting for a keyframe.
// A previous segment from the same camera cannot vouch for a new file.
func (s *Server) coverage(segments []storage.SegmentRecord, from, to time.Time) ([]storage.SegmentRecord, error) {
	written := s.recorder.WrittenVideo()
	out := segments[:0]
	for _, seg := range segments {
		if seg.SizeBytes == 0 {
			v, ok := written[seg.Camera]
			if ok && v.Path == seg.Path {
				seg.StartTime, seg.EndTime = v.StartTime, v.EndTime
			} else {
				// Rotation can finalize a row between the index query and
				// the consumer snapshot. Resolve only that ambiguous row.
				closed, err := s.db.GetSegmentByPath(seg.Path)
				if err != nil {
					return nil, err
				}
				if closed == nil || closed.Camera != seg.Camera || closed.SizeBytes <= 0 {
					continue
				}
				seg = *closed
			}
			if !seg.EndTime.After(from) || !seg.StartTime.Before(to) {
				continue
			}
		}
		out = append(out, seg)
	}
	return out, nil
}

func (s *Server) recordingCoverage(name string, from, to time.Time) ([]storage.SegmentRecord, error) {
	segments, err := s.db.GetSegmentsOverlapping(name, from, to)
	if err != nil {
		return nil, err
	}
	return s.coverage(segments, from, to)
}

// resolveTZ maps an optional IANA timezone name to a *time.Location,
// falling back to UTC for nil, empty, or unknown names.
func resolveTZ(tz *string) *time.Location {
	if tz == nil || *tz == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(*tz)
	if err != nil {
		slog.Debug("unknown timezone, falling back to UTC", "tz", *tz)
		return time.UTC
	}
	return loc
}

// dayBoundsInTZ returns the [start, end) instants of the requested calendar
// day in the given timezone. When date is nil, the current day in that
// timezone is used. AddDate keeps the bounds correct across DST transitions
// (23/25-hour days).
func dayBoundsInTZ(date *openapi_types.Date, tz *string) (time.Time, time.Time) {
	loc := resolveTZ(tz)
	var y int
	var m time.Month
	var d int
	if date != nil {
		y, m, d = date.Date()
	} else {
		y, m, d = time.Now().In(loc).Date()
	}
	start := time.Date(y, m, d, 0, 0, 0, 0, loc)
	return start, start.AddDate(0, 0, 1)
}

func (s *Server) ListSegments(w http.ResponseWriter, r *http.Request, camera string, params ListSegmentsParams) {
	cam := s.cameras.GetCamera(camera)
	if cam == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "camera not found"})
		return
	}

	dayStart, dayEnd := dayBoundsInTZ(params.Date, params.Tz)
	segments, err := s.recordingCoverage(camera, dayStart, dayEnd)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	type segmentInfo struct {
		ID        int64     `json:"id"`
		StartTime time.Time `json:"start_time"`
		EndTime   time.Time `json:"end_time"`
		SizeBytes int64     `json:"size_bytes"`
	}

	result := make([]segmentInfo, 0, len(segments))
	for _, seg := range segments {
		result = append(result, segmentInfo{
			ID:        seg.ID,
			StartTime: seg.StartTime,
			EndTime:   seg.EndTime,
			SizeBytes: seg.SizeBytes,
		})
	}

	total := len(result)
	writeJSON(w, http.StatusOK, map[string]any{
		"items":    result,
		"total":    total,
		"limit":    total,
		"offset":   0,
		"has_more": false,
	})
}

func (s *Server) GetCameraTimeline(w http.ResponseWriter, r *http.Request, name string, params GetCameraTimelineParams) {
	cam := s.cameras.GetCamera(name)
	if cam == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "camera not found"})
		return
	}

	dayStart, dayEnd := dayBoundsInTZ(params.Date, params.Tz)
	segments, err := s.recordingCoverage(name, dayStart, dayEnd)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	events, err := s.db.QueryEventsInRange(name, dayStart, dayEnd)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	type timelineSegment struct {
		StartTime time.Time `json:"start_time"`
		EndTime   time.Time `json:"end_time"`
	}

	type timelineEvent struct {
		ID        string    `json:"id"`
		Label     string    `json:"label"`
		Score     float32   `json:"score"`
		Timestamp time.Time `json:"timestamp"`
		EndTime   time.Time `json:"end_time,omitempty"`
	}

	type timelineActivity struct {
		Time  time.Time `json:"t"`
		Score float64   `json:"s"`
	}

	segs := make([]timelineSegment, 0, len(segments))
	for _, seg := range segments {
		segs = append(segs, timelineSegment{
			StartTime: seg.StartTime,
			EndTime:   seg.EndTime,
		})
	}

	evts := make([]timelineEvent, 0, len(events))
	for _, evt := range events {
		evts = append(evts, timelineEvent{
			ID:        evt.ID,
			Label:     evt.Label,
			Score:     evt.Score,
			Timestamp: evt.Timestamp,
			EndTime:   evt.EndTime,
		})
	}

	activity, err := s.db.GetMotionActivityInRange(name, dayStart, dayEnd)
	if err != nil {
		slog.Error("failed to get motion activity", "camera", name, "error", err)
		activity = nil
	}
	acts := make([]timelineActivity, 0, len(activity))
	for _, a := range activity {
		acts = append(acts, timelineActivity{Time: a.Bucket, Score: a.Score})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"segments": segs,
		"events":   evts,
		"activity": acts,
	})
}

func (s *Server) GetCameraPlayback(w http.ResponseWriter, r *http.Request, name string, params GetCameraPlaybackParams) {
	cam := s.cameras.GetCamera(name)
	if cam == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "camera not found"})
		return
	}

	start := params.Start

	durationSec := 600
	if params.Duration != nil && *params.Duration > 0 {
		durationSec = *params.Duration
	}
	if durationSec > 3600 {
		durationSec = 3600
	}

	end := start.Add(time.Duration(durationSec) * time.Second)
	segments, err := s.db.QuerySegments(name, start, end)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if len(segments) == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no recordings found"})
		return
	}

	var paths []string
	var uris []string
	var fileStarts []time.Time
	for _, seg := range segments {
		paths = append(paths, seg.Path)
		uris = append(uris, fmt.Sprintf("/api/cameras/%s/segments/%d", name, seg.ID))
		fileStarts = append(fileStarts, seg.StartTime)
	}

	offset := start.Sub(segments[0].StartTime)
	if offset < 0 {
		offset = 0
	}

	playlist, err := s.hlsCache.Playlist(paths, uris, fileStarts, offset)
	if errors.Is(err, os.ErrNotExist) {
		recordingUnavailable(w)
		return
	}
	if err != nil {
		slog.Error("HLS playlist generation failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "playlist generation failed"})
		return
	}

	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-cache")
	if _, err := w.Write([]byte(playlist)); err != nil {
		slog.Error("HLS playlist write failed", "error", err)
	}
}

func (s *Server) GetSegment(w http.ResponseWriter, r *http.Request, name string, id int64) {
	seg, err := s.db.GetSegmentByID(id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if seg == nil || seg.Camera != name {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "segment not found"})
		return
	}

	file, err := s.recorder.OpenSegment(seg.Path)
	if err != nil {
		recordingUnavailable(w)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		recordingUnavailable(w)
		return
	}
	w.Header().Set("Cache-Control", "private")
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}

func recordingUnavailable(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "recording unavailable"})
}

func (s *Server) GetSegmentInit(w http.ResponseWriter, r *http.Request, name string, id int64, params GetSegmentInitParams) {
	s.serveHLS(w, r, name, id, params.V, nil)
}

func (s *Server) GetSegmentHLS(w http.ResponseWriter, r *http.Request, name string, id int64, segNum int, params GetSegmentHLSParams) {
	s.serveHLS(w, r, name, id, params.V, &segNum)
}

// Resolve the recording on every request. Another viewer can seek or load a
// different playlist without changing what this URL returns.
func (s *Server) serveHLS(w http.ResponseWriter, r *http.Request, name string, id int64, version *string, first *int) {
	seg, err := s.db.GetSegmentByID(id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if seg == nil || seg.Camera != name {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "segment not found"})
		return
	}

	var data []byte
	if first == nil {
		data, err = s.hlsCache.ReadInit(seg.Path, version)
	} else {
		data, err = s.hlsCache.ReadSegment(seg.Path, *first, version)
	}
	if errors.Is(err, os.ErrNotExist) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "recording version or fragment not found"})
		return
	}
	if err != nil {
		s.serverErrorMsg(w, r, err, "cannot read recording")
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	if version != nil {
		w.Header().Set("Cache-Control", "private, max-age=86400")
	}
	if _, err := w.Write(data); err != nil {
		slog.Error("HLS write failed", "error", err)
	}
}

func (s *Server) GetRecordingsCalendar(w http.ResponseWriter, r *http.Request, params GetRecordingsCalendarParams) {
	var cameraFilter string
	if params.Camera != nil {
		cameraFilter = *params.Camera
	}

	loc := resolveTZ(params.Tz)
	now := time.Now().In(loc)
	year, month := now.Year(), int(now.Month())
	if params.Month != nil {
		if parsed, err := time.Parse("2006-01", *params.Month); err == nil {
			year = parsed.Year()
			month = int(parsed.Month())
		}
	}

	days, err := s.db.GetRecordingDays(cameraFilter, year, month, loc)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if days == nil {
		days = []int{}
	}

	writeJSON(w, http.StatusOK, map[string]any{"days": days})
}

func (s *Server) GetRecordingsSummary(w http.ResponseWriter, r *http.Request, params GetRecordingsSummaryParams) {
	dayStart, dayEnd := dayBoundsInTZ(params.Date, params.Tz)

	// Get all segments overlapping the day across all cameras.
	segments, err := s.recordingCoverage("", dayStart, dayEnd)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	type segmentInfo struct {
		StartTime time.Time `json:"start_time"`
		EndTime   time.Time `json:"end_time"`
		SizeBytes int64     `json:"size_bytes"`
	}

	type cameraSummary struct {
		Continuous bool          `json:"continuous"`
		Name       string        `json:"name"`
		Segments   []segmentInfo `json:"segments"`
		TotalBytes int64         `json:"total_bytes"`
	}

	// Group by camera, preserving config order.
	cameraOrder := s.cameras.ListCameras()
	grouped := make(map[string]*cameraSummary, len(cameraOrder))
	for _, name := range cameraOrder {
		grouped[name] = &cameraSummary{Name: name, Segments: []segmentInfo{}}
	}

	var totalBytes int64
	for _, seg := range segments {
		cs, ok := grouped[seg.Camera]
		if !ok {
			cs = &cameraSummary{Name: seg.Camera, Segments: []segmentInfo{}}
			grouped[seg.Camera] = cs
			cameraOrder = append(cameraOrder, seg.Camera)
		}
		cs.Segments = append(cs.Segments, segmentInfo{
			StartTime: seg.StartTime,
			EndTime:   seg.EndTime,
			SizeBytes: seg.SizeBytes,
		})
		cs.TotalBytes += seg.SizeBytes
		totalBytes += seg.SizeBytes
	}

	// Build ordered result, skip cameras with no data.
	result := make([]cameraSummary, 0, len(cameraOrder))
	for _, name := range cameraOrder {
		cs := grouped[name]
		if len(cs.Segments) > 0 {
			cs.Continuous = s.continuousCamera(name)
			result = append(result, *cs)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"cameras":     result,
		"total_bytes": totalBytes,
	})
}

func (s *Server) ExportRecording(w http.ResponseWriter, r *http.Request, camera string, params ExportRecordingParams) {
	start := params.Start
	end := params.End

	if !end.After(start) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "end must be after start"})
		return
	}

	if end.Sub(start) > 24*time.Hour {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "export range limited to 24 hours"})
		return
	}

	exportCtx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()

	result, err := s.recorder.PrepareExport(exportCtx, camera, start, end)
	if err != nil {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			slog.Error("recording export timed out",
				"camera", camera,
				"start", start.Format(time.RFC3339),
				"end", end.Format(time.RFC3339),
			)
			writeJSON(w, http.StatusGatewayTimeout, map[string]string{"error": "export timed out"})
		case errors.Is(err, context.Canceled):
			slog.Info("recording export cancelled by client", "camera", camera)
		default:
			slog.Error("recording export failed",
				"camera", camera,
				"start", start.Format(time.RFC3339),
				"end", end.Format(time.RFC3339),
				"error", err,
			)
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no export available for the requested interval"})
		}
		return
	}
	defer result.Close()

	filename := fmt.Sprintf("%s_%s_%s.mp4",
		camera,
		start.Format("2006-01-02_15-04-05"),
		end.Format("15-04-05"),
	)

	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("Cache-Control", "private")

	// ServeContent handles Content-Type, Content-Length, Range requests,
	// and uses sendfile(2) for zero-copy streaming when possible.
	http.ServeContent(w, r, filename, time.Now(), result.File)
}
