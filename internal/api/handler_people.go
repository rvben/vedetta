package api

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/faces"
	"github.com/rvben/vedetta/internal/reid"
	"github.com/rvben/vedetta/internal/storage"
)

type faceRecognizer interface {
	DetectAndEmbed(*image.RGBA, [4]int) []detect.FaceResult
	MatchThreshold() float64
	// Availability returns why faces cannot be detected, or nil.
	Availability() error
}

func (s *Server) ListPeople(w http.ResponseWriter, r *http.Request) {
	people, err := s.db.ListPeople()
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	type personResponse struct {
		ID                      int64     `json:"id"`
		Name                    string    `json:"name"`
		Ignore                  bool      `json:"ignore"`
		FaceCount               int       `json:"face_count"`
		AppearanceCount         int       `json:"appearance_count"`
		BestFaceID              int64     `json:"best_face_id,omitempty"`
		SourceEventID           string    `json:"source_event_id,omitempty"`
		SourceSnapshotAvailable bool      `json:"source_snapshot_available"`
		CreatedAt               time.Time `json:"created_at"`
	}

	resp := make([]personResponse, 0, len(people))
	for _, p := range people {
		// Faces are loaded in full because the thumbnail is the
		// highest-confidence one; the appearance count is a COUNT so the page
		// never loads every event a person appears in just to measure it.
		faces, err := s.db.ListFacesByPerson(p.ID, 0)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		var appearanceCount int
		if p.Name != "" {
			appearanceCount, err = s.db.CountEventsFiltered(storage.EventFilters{Object: p.Name})
			if err != nil {
				s.serverError(w, r, err)
				return
			}
		}
		// A retained embedding can outlive its JPEG. Rank only readable crops.
		var bestFaceID int64
		var bestConf float64
		for _, f := range faces {
			if (bestFaceID == 0 || f.Confidence > bestConf) && s.eventMediaAvailable(f.CropPath) {
				bestConf = f.Confidence
				bestFaceID = f.ID
			}
		}
		sourceAvailable, err := s.hasSnapshot(p.SourceEventID)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		resp = append(resp, personResponse{
			SourceSnapshotAvailable: sourceAvailable,
			ID:                      p.ID,
			Name:                    p.Name,
			Ignore:                  p.Ignore,
			FaceCount:               len(faces),
			AppearanceCount:         appearanceCount,
			BestFaceID:              bestFaceID,
			SourceEventID:           p.SourceEventID,
			CreatedAt:               p.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":    resp,
		"total":    len(resp),
		"limit":    len(resp),
		"offset":   0,
		"has_more": false,
	})
}

func (s *Server) GetPerson(w http.ResponseWriter, r *http.Request, id int64) {
	person, err := s.db.GetPerson(id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if person == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "person not found"})
		return
	}
	faces, err := s.db.ListFacesByPerson(id, 20)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	type faceResponse struct {
		ID         int64     `json:"id"`
		Camera     string    `json:"camera"`
		Confidence float64   `json:"confidence"`
		Similarity *float64  `json:"similarity,omitempty"`
		CropPath   string    `json:"crop_path"`
		Timestamp  time.Time `json:"timestamp"`
	}
	faceResp := make([]faceResponse, 0, len(faces))
	for _, f := range faces {
		faceResp = append(faceResp, faceResponse{
			ID:         f.ID,
			Camera:     f.Camera,
			Confidence: f.Confidence,
			Similarity: f.Similarity,
			CropPath:   f.CropPath,
			Timestamp:  f.Timestamp,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":         person.ID,
		"name":       person.Name,
		"ignore":     person.Ignore,
		"face_count": len(faces),
		"created_at": person.CreatedAt,
		"faces":      faceResp,
	})
}

func (s *Server) UpdatePerson(w http.ResponseWriter, r *http.Request, id int64) {
	var req struct {
		Name   *string `json:"name"`
		Ignore *bool   `json:"ignore"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	person, err := s.db.GetPerson(id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if person == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "person not found"})
		return
	}
	if req.Name != nil {
		name, err := normalizeOptionalDisplayName(*req.Name)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := s.db.FaceTransaction(r.Context(), func(store storage.FaceStore) error {
			return faces.Rename(store, id, name)
		}); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if req.Ignore != nil {
		if err := s.db.SetPersonIgnore(id, *req.Ignore); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (s *Server) DeletePerson(w http.ResponseWriter, r *http.Request, id int64) {
	if err := s.db.DeletePerson(id); err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) MergePeople(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetID int64 `json:"target_id"`
		SourceID int64 `json:"source_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.TargetID == 0 || req.SourceID == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "target_id and source_id are required"})
		return
	}
	if req.TargetID == req.SourceID {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot merge a person with themselves"})
		return
	}

	err := s.db.FaceTransaction(r.Context(), func(store storage.FaceStore) error {
		return faces.Merge(store, req.TargetID, req.SourceID)
	})
	if errors.Is(err, faces.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "person not found"})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "merged"})
}

func (s *Server) hasSnapshot(id string) (bool, error) {
	if id == "" {
		return false, nil
	}
	ev, err := s.db.GetEventByID(id)
	if err != nil {
		return false, err
	}
	return ev != nil && ev.SnapshotAvailable && s.eventMediaAvailable(ev.SnapshotPath), nil
}

func (s *Server) writeFaceList(w http.ResponseWriter, r *http.Request, faces []storage.Face, limit int) {
	type item struct {
		storage.Face
		CropAvailable     bool `json:"crop_available"`
		SnapshotAvailable bool `json:"snapshot_available"`
	}
	items := make([]item, 0, len(faces))
	for _, f := range faces {
		available, err := s.hasSnapshot(f.EventID)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		items = append(items, item{Face: f, CropAvailable: s.eventMediaAvailable(f.CropPath), SnapshotAvailable: available})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items), "limit": limit, "offset": 0, "has_more": false})
}

func (s *Server) ListPersonFaces(w http.ResponseWriter, r *http.Request, id int64, params ListPersonFacesParams) {
	limit := 50
	if params.Limit != nil && *params.Limit > 0 {
		limit = *params.Limit
	}
	faces, err := s.db.ListFacesByPerson(id, limit)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.writeFaceList(w, r, faces, limit)
}

func (s *Server) ListPersonEvents(w http.ResponseWriter, r *http.Request, id int64) {
	person, err := s.db.GetPerson(id)
	if err != nil || person == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "person not found"})
		return
	}
	if person.Name == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"items":    []camera.Event{},
			"total":    0,
			"limit":    20,
			"offset":   0,
			"has_more": false,
		})
		return
	}
	events, err := s.db.QueryEventsFiltered(storage.EventFilters{Object: person.Name}, 20, 0)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if events == nil {
		events = []camera.Event{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":    events,
		"total":    len(events),
		"limit":    20,
		"offset":   0,
		"has_more": false,
	})
}

func (s *Server) ListUnmatchedFaces(w http.ResponseWriter, r *http.Request, params ListUnmatchedFacesParams) {
	limit := 50
	if params.Limit != nil && *params.Limit > 0 {
		limit = *params.Limit
	}
	faces, err := s.db.ListUnmatchedFaces(limit)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.writeFaceList(w, r, faces, limit)
}

func (s *Server) AssignFace(w http.ResponseWriter, r *http.Request, id int64) {
	faceID := id
	var req struct {
		PersonID int64  `json:"person_id"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}

	name, err := normalizeOptionalDisplayName(req.Name)
	if req.PersonID == 0 && err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if name == "" {
		name = "Unknown"
	}

	personID := req.PersonID
	var face *storage.Face
	err = s.db.FaceTransaction(r.Context(), func(store storage.FaceStore) error {
		if personID == 0 {
			var err error
			if personID, err = store.SavePersonWithEvent(name, false, nil, ""); err != nil {
				return err
			}
		}
		if err := faces.Assign(store, faceID, personID); err != nil {
			return err
		}
		var err error
		face, err = store.GetFace(faceID)
		return err
	})
	if errors.Is(err, faces.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "face or person not found"})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	// Name the event of the face after the person.
	if person, _ := s.db.GetPerson(personID); person != nil && person.Name != "" && face.EventID != "" {
		_ = s.db.UpdateEventSubLabel(face.EventID, person.Name)
	}

	writeJSON(w, http.StatusOK, map[string]any{"status": "assigned", "person_id": personID})
}

func (s *Server) IgnoreFace(w http.ResponseWriter, r *http.Request, id int64) {
	if err := s.db.DeleteFace(id); err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ignored"})
}

func (s *Server) GetFaceCrop(w http.ResponseWriter, r *http.Request, id int64) {
	cropPath, err := s.db.GetFaceCropPath(id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if cropPath == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no crop available"})
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	s.serveEventMedia(w, r, cropPath)
}

// The snapshot tree also contains recognition crops and orphaned JPEGs.
// Only the event index can identify the camera and event for each file.
func (s *Server) backfillSnapshots(ctx context.Context) ([]storage.FaceBackfillSnapshot, int, error) {
	root, err := s.recorder.OpenSnapshotDirectory()
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	base, err := filepath.Abs(s.snapshotPath)
	if err != nil {
		return nil, 0, err
	}
	var snapshots []storage.FaceBackfillSnapshot
	dirs := make(map[string]bool)
	skipped, err := s.db.WalkFaceBackfillSnapshots(ctx, func(snap storage.FaceBackfillSnapshot) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !fs.ValidPath(snap.Camera) || snap.Camera == "." || filepath.Base(snap.Camera) != snap.Camera || !strings.HasSuffix(snap.Path, ".jpg") {
			return nil
		}
		path, err := filepath.Abs(snap.Path)
		if err != nil {
			return err
		}
		name := filepath.Join(snap.Camera, filepath.Base(path))
		if path != filepath.Join(base, name) {
			return nil
		}
		// Check only directories with pending work. Let the filesystem
		// resolve camera name case and exclude symlinked directories.
		if _, checked := dirs[snap.Camera]; !checked {
			info, err := root.Lstat(snap.Camera)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			dirs[snap.Camera] = err == nil && info.IsDir()
		}
		if !dirs[snap.Camera] {
			return nil
		}
		info, err := root.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			snapshots = append(snapshots, snap)
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return snapshots, skipped, nil
}

type backfillProgress struct {
	Scanned    int    `json:"scanned"`
	Faces      int    `json:"faces"`
	Matched    int    `json:"matched"`
	NewPeople  int    `json:"new_people"`
	Skipped    int    `json:"skipped"`
	Unreadable int    `json:"unreadable"`
	Done       bool   `json:"done"`
	Error      string `json:"error,omitempty"`
}

func (s *Server) BackfillFaces(w http.ResponseWriter, r *http.Request) {
	if s.faceRecognizer == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "face recognition not available"})
		return
	}
	if err := s.faceRecognizer.Availability(); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if s.snapshotPath == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no snapshot path configured"})
		return
	}
	if !s.beginFaceBackfill() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "face backfill already running"})
		return
	}
	defer s.endFaceBackfill()

	snapshots, skipped, err := s.backfillSnapshots(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	encoder := json.NewEncoder(w)
	progress := backfillProgress{Skipped: skipped}
	send := func() bool {
		if err := encoder.Encode(progress); err != nil {
			return false
		}
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		return true
	}

	for _, snap := range snapshots {
		if r.Context().Err() != nil {
			return
		}

		rgba, err := s.loadSnapshotImage(snap.Path)
		if err != nil {
			progress.Unreadable++
			continue
		}
		bounds := rgba.Bounds()
		fullBox := [4]int{bounds.Min.X, bounds.Min.Y, bounds.Max.X, bounds.Max.Y}

		results := s.faceRecognizer.DetectAndEmbed(rgba, fullBox)
		if len(results) > 0 {
			next := progress
			err := s.db.BackfillSnapshot(r.Context(), snap, func(store storage.FaceStore) error {
				return next.saveFaces(store, snap, results, s.faceRecognizer.MatchThreshold())
			})
			if err != nil {
				slog.Error("face backfill failed", "event", snap.EventID, "error", err)
				progress.Error = "Could not save face results. Try again."
				send()
				return
			}
			progress = next
		}
		progress.Scanned++
		if progress.Scanned%20 == 0 && !send() {
			return
		}
	}

	progress.Done = true
	send()
}

func (p *backfillProgress) saveFaces(store storage.FaceStore, snap storage.FaceBackfillSnapshot, results []detect.FaceResult, threshold float64) error {
	for _, result := range results {
		personID, similarity, err := matchFaceToPerson(store, result.Embedding, threshold)
		if err != nil {
			return err
		}
		face := storage.Face{
			EventID: snap.EventID, Camera: snap.Camera,
			Embedding: detect.Float32ToBytes(result.Embedding),
			CropPath:  result.CropPath, Confidence: float64(result.Confidence),
			Timestamp: time.Now(),
		}
		if personID > 0 {
			face.PersonID = &personID
			face.Similarity = &similarity
		}

		faceID, err := store.SaveFace(face)
		if err != nil {
			return err
		}
		p.Faces++
		if personID > 0 {
			if err := updatePersonCentroid(store, personID, result.Embedding); err != nil {
				return err
			}
			p.Matched++
		} else {
			created, err := clusterUnmatchedFace(store, faceID, result.Embedding)
			if err != nil {
				return err
			}
			if created {
				p.NewPeople++
			}
		}
	}
	return nil
}

// matchFaceToPerson finds the best matching person for a face embedding.
func matchFaceToPerson(store storage.FaceStore, embedding []float32, threshold float64) (int64, float64, error) {
	people, err := store.ListPeople()
	if err != nil {
		return 0, 0, err
	}

	candidates := make([]reid.Candidate, len(people))
	for i, p := range people {
		candidates[i] = reid.Candidate{
			ID:       p.ID,
			Centroid: detect.BytesToFloat32(p.Centroid),
			Ignore:   p.Ignore,
		}
	}
	id, similarity := reid.BestMatch(embedding, candidates, threshold)
	return id, similarity, nil
}

func clusterUnmatchedFace(store storage.FaceStore, newFaceID int64, embedding []float32) (bool, error) {
	unmatched, err := store.ListUnmatchedFaces(200)
	if err != nil || len(unmatched) == 0 {
		return false, err
	}

	candidates := make([]reid.Candidate, 0, len(unmatched)-1)
	for i := range unmatched {
		if unmatched[i].ID == newFaceID {
			continue
		}
		other := detect.BytesToFloat32(unmatched[i].Embedding)
		if len(other) == 0 {
			continue
		}
		candidates = append(candidates, reid.Candidate{ID: unmatched[i].ID, Centroid: other})
	}

	bestID, bestSim := reid.BestMatch(embedding, candidates, reid.FaceClusterThreshold)
	if bestID == 0 {
		return false, nil
	}
	var bestFace *storage.Face
	for i := range unmatched {
		if unmatched[i].ID == bestID {
			bestFace = &unmatched[i]
			break
		}
	}
	if bestFace == nil {
		return false, nil
	}

	centroid := reid.AverageNormalized(embedding, detect.BytesToFloat32(bestFace.Embedding))
	personID, err := store.SavePersonWithEvent("", false, detect.Float32ToBytes(centroid), "")
	if err != nil {
		return false, err
	}
	if err := store.UpdateFacePerson(bestFace.ID, personID, bestSim); err != nil {
		return false, err
	}
	if err := store.UpdateFacePerson(newFaceID, personID, 1.0); err != nil {
		return false, err
	}
	return true, nil
}
