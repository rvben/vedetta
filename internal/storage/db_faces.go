package storage

import (
	"context"
	"database/sql"
	"time"
)

// Person represents a known or unknown person in the face recognition system.
type Person struct {
	ID            int64     `json:"id"`
	Name          string    `json:"name"`
	Ignore        bool      `json:"ignore"`
	Centroid      []byte    `json:"-"`
	SourceEventID string    `json:"source_event_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

// Face represents a detected face with its embedding and metadata.
type Face struct {
	ID         int64     `json:"id"`
	EventID    string    `json:"event_id"`
	Camera     string    `json:"camera"`
	PersonID   *int64    `json:"person_id"`
	Embedding  []byte    `json:"-"`
	CropPath   string    `json:"crop_path,omitempty"`
	Confidence float64   `json:"confidence"`
	Similarity *float64  `json:"similarity"`
	Timestamp  time.Time `json:"timestamp"`
	CreatedAt  time.Time `json:"created_at"`
}

// FaceStore runs face queries on a connection pool or a single transaction.
type FaceStore struct {
	db sqlExecutor
}

// FaceTransaction commits everything apply does to faces and people together,
// or none of it when apply returns an error.
func (d *DB) FaceTransaction(ctx context.Context, apply func(FaceStore) error) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Reserve SQLite's writer before reading people. A concurrent commit
	// otherwise prevents upgrading the read transaction (SQLITE_BUSY_SNAPSHOT).
	if _, err := tx.ExecContext(ctx, "UPDATE faces SET id = id WHERE 0"); err != nil {
		return err
	}
	if err := apply(FaceStore{tx}); err != nil {
		return err
	}
	return tx.Commit()
}

// BackfillSnapshot commits the faces and identity changes for one snapshot
// together. Any saved face marks its whole event as processed on the next scan.
func (d *DB) BackfillSnapshot(ctx context.Context, snap FaceBackfillSnapshot, apply func(FaceStore) error) error {
	return d.FaceTransaction(ctx, func(store FaceStore) error {
		// Retention can remove an event while the detector is running.
		var current bool
		if err := store.db.QueryRow(`SELECT EXISTS(
			SELECT 1 FROM events WHERE id = ? AND camera = ? AND snapshot_path = ?
		)`, snap.EventID, snap.Camera, snap.Path).Scan(&current); err != nil {
			return err
		}
		if !current {
			return nil
		}
		return apply(store)
	})
}

// SavePerson creates a new person record and returns the assigned ID.
func (d *DB) SavePerson(name string, ignore bool, centroid []byte) (int64, error) {
	return d.SavePersonWithEvent(name, ignore, centroid, "")
}

func (d *DB) SavePersonWithEvent(name string, ignore bool, centroid []byte, sourceEventID string) (int64, error) {
	return FaceStore{d.db}.SavePersonWithEvent(name, ignore, centroid, sourceEventID)
}

func (d FaceStore) SavePersonWithEvent(name string, ignore bool, centroid []byte, sourceEventID string) (int64, error) {
	result, err := d.db.Exec(
		"INSERT INTO people (name, ignore, centroid, source_event_id) VALUES (?, ?, ?, ?)",
		name, ignore, centroid, nullString(sourceEventID),
	)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// GetPerson returns a person by ID, or nil if not found.
func (d *DB) GetPerson(id int64) (*Person, error) {
	return FaceStore{d.db}.GetPerson(id)
}

func (d FaceStore) GetPerson(id int64) (*Person, error) {
	row := d.db.QueryRow(
		"SELECT id, name, ignore, centroid, source_event_id, created_at FROM people WHERE id = ?", id)

	var p Person
	var name, sourceEventID sql.NullString
	var centroid []byte
	err := row.Scan(&p.ID, &name, &p.Ignore, &centroid, &sourceEventID, &p.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.Name = name.String
	p.Centroid = centroid
	p.SourceEventID = sourceEventID.String
	return &p, nil
}

// ListPeople returns all people ordered by name.
func (d *DB) ListPeople() ([]Person, error) {
	return FaceStore{d.db}.ListPeople()
}

func (d FaceStore) ListPeople() ([]Person, error) {
	rows, err := d.db.Query(
		"SELECT id, name, ignore, centroid, source_event_id, created_at FROM people ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var people []Person
	for rows.Next() {
		var p Person
		var name, sourceEventID sql.NullString
		var centroid []byte
		if err := rows.Scan(&p.ID, &name, &p.Ignore, &centroid, &sourceEventID, &p.CreatedAt); err != nil {
			return nil, err
		}
		p.Name = name.String
		p.Centroid = centroid
		p.SourceEventID = sourceEventID.String
		people = append(people, p)
	}
	return people, rows.Err()
}

// UpdatePersonCentroid updates the centroid embedding for a person.
func (d *DB) UpdatePersonCentroid(id int64, centroid []byte) error {
	return FaceStore{d.db}.UpdatePersonCentroid(id, centroid)
}

func (d FaceStore) UpdatePersonCentroid(id int64, centroid []byte) error {
	_, err := d.db.Exec("UPDATE people SET centroid = ? WHERE id = ?", centroid, id)
	return err
}

// UpdatePersonName updates the name for a person.
func (d *DB) UpdatePersonName(id int64, name string) error {
	return FaceStore{d.db}.UpdatePersonName(id, name)
}

func (d FaceStore) UpdatePersonName(id int64, name string) error {
	_, err := d.db.Exec("UPDATE people SET name = ? WHERE id = ?", name, id)
	return err
}

// RenamePersonEvents gives the events of the person that carry the name from,
// which is empty for someone without a name, the name to. Those are the events
// that show a face of them, and the one they were added from: that can lack a
// face. An event can show several people: one that is named after someone else,
// or is marked as ignored, keeps its label.
func (d FaceStore) RenamePersonEvents(personID int64, from, to string) error {
	_, err := d.db.Exec(`
		UPDATE events SET sub_label = ?
		WHERE COALESCE(sub_label, '') = ?
			AND (id IN (SELECT event_id FROM faces WHERE person_id = ? AND event_id IS NOT NULL)
				OR id = (SELECT source_event_id FROM people WHERE id = ?))`,
		to, from, personID, personID)
	return err
}

// SaveFace inserts a face record and returns the assigned ID.
func (d *DB) SaveFace(face Face) (int64, error) {
	return FaceStore{d.db}.SaveFace(face)
}

func (d FaceStore) SaveFace(face Face) (int64, error) {
	result, err := d.db.Exec(`
		INSERT INTO faces (event_id, camera, person_id, embedding, crop_path, confidence, similarity, timestamp)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		nullString(face.EventID), face.Camera, face.PersonID,
		face.Embedding, nullString(face.CropPath),
		face.Confidence, face.Similarity, utc(face.Timestamp),
	)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// GetFace returns a face by ID, or nil if not found.
func (d FaceStore) GetFace(id int64) (*Face, error) {
	rows, err := d.db.Query(`
		SELECT id, event_id, camera, person_id, embedding, crop_path, confidence, similarity, timestamp, created_at
		FROM faces WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	faces, err := scanFaces(rows)
	if err != nil || len(faces) == 0 {
		return nil, err
	}
	return &faces[0], nil
}

// ListFacesByPerson returns all faces assigned to a given person, ordered by timestamp descending.
func (d *DB) ListFacesByPerson(personID int64, limit int) ([]Face, error) {
	return FaceStore{d.db}.ListFacesByPerson(personID, limit)
}

func (d FaceStore) ListFacesByPerson(personID int64, limit int) ([]Face, error) {
	query := `
		SELECT id, event_id, camera, person_id, embedding, crop_path, confidence, similarity, timestamp, created_at
		FROM faces WHERE person_id = ?
		ORDER BY timestamp DESC`
	args := []any{personID}

	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := d.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	return scanFaces(rows)
}

// ListUnmatchedFaces returns faces without a person assignment.
func (d *DB) ListUnmatchedFaces(limit int) ([]Face, error) {
	return FaceStore{d.db}.ListUnmatchedFaces(limit)
}

func (d FaceStore) ListUnmatchedFaces(limit int) ([]Face, error) {
	query := `
		SELECT id, event_id, camera, person_id, embedding, crop_path, confidence, similarity, timestamp, created_at
		FROM faces WHERE person_id IS NULL
		ORDER BY timestamp DESC`
	args := []any{}

	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := d.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	return scanFaces(rows)
}

// ListFacesWithOtherEmbeddingSize returns the faces whose embedding does not
// take up size bytes, which means that another model made it.
func (d *DB) ListFacesWithOtherEmbeddingSize(size int) ([]Face, error) {
	rows, err := d.db.Query(`
		SELECT id, event_id, camera, person_id, embedding, crop_path, confidence, similarity, timestamp, created_at
		FROM faces WHERE length(embedding) != ?
		ORDER BY id`, size)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	return scanFaces(rows)
}

// UpdateFaceEmbedding replaces the embedding of a face.
func (d *DB) UpdateFaceEmbedding(id int64, embedding []byte) error {
	_, err := d.db.Exec("UPDATE faces SET embedding = ? WHERE id = ?", embedding, id)
	return err
}

// UpdateFacePerson assigns a face to a person with the given similarity score.
func (d *DB) UpdateFacePerson(faceID, personID int64, similarity float64) error {
	return FaceStore{d.db}.UpdateFacePerson(faceID, personID, similarity)
}

func (d FaceStore) UpdateFacePerson(faceID, personID int64, similarity float64) error {
	_, err := d.db.Exec(
		"UPDATE faces SET person_id = ?, similarity = ? WHERE id = ?",
		personID, similarity, faceID,
	)
	return err
}

// DeletePerson removes a person record by ID.
func (d *DB) DeletePerson(id int64) error {
	_, err := d.db.Exec("DELETE FROM people WHERE id = ?", id)
	return err
}

// SetPersonIgnore updates the ignore flag for a person.
func (d *DB) SetPersonIgnore(id int64, ignore bool) error {
	_, err := d.db.Exec("UPDATE people SET ignore = ? WHERE id = ?", ignore, id)
	return err
}

// MergePeople assigns all faces of person sourceID to targetID and deletes the
// source person. Run it in a FaceTransaction.
func (d FaceStore) MergePeople(targetID, sourceID int64) error {
	if _, err := d.db.Exec("UPDATE faces SET person_id = ? WHERE person_id = ?", targetID, sourceID); err != nil {
		return err
	}
	_, err := d.db.Exec("DELETE FROM people WHERE id = ?", sourceID)
	return err
}

// DeleteFace removes a face record by ID.
func (d *DB) DeleteFace(id int64) error {
	_, err := d.db.Exec("DELETE FROM faces WHERE id = ?", id)
	return err
}

// GetFaceCropPath returns the crop_path for a face by ID.
func (d *DB) GetFaceCropPath(id int64) (string, error) {
	var path sql.NullString
	err := d.db.QueryRow("SELECT crop_path FROM faces WHERE id = ?", id).Scan(&path)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return path.String, nil
}

type FaceBackfillSnapshot struct {
	EventID string
	Camera  string
	Path    string
}

// WalkFaceBackfillSnapshots visits pending snapshots in camera order and
// counts events with saved faces. The visitor can discard expired references
// immediately. Run inference and writes only after the cursor closes.
func (d *DB) WalkFaceBackfillSnapshots(ctx context.Context, visit func(FaceBackfillSnapshot) error) (int, error) {
	rows, err := d.db.QueryContext(ctx, `
		SELECT id, camera, snapshot_path,
		       id IN (SELECT event_id FROM faces WHERE event_id IS NOT NULL)
		FROM events
		WHERE snapshot_path != ''
		ORDER BY camera, snapshot_path`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var skipped int
	for rows.Next() {
		var snap FaceBackfillSnapshot
		var processed bool
		if err := rows.Scan(&snap.EventID, &snap.Camera, &snap.Path, &processed); err != nil {
			return 0, err
		}
		if processed {
			skipped++
			continue
		}
		if err := visit(snap); err != nil {
			return 0, err
		}
	}
	return skipped, rows.Err()
}

// FaceEventIDs returns the distinct event IDs that already have face records.
func (d *DB) FaceEventIDs() ([]string, error) {
	rows, err := d.db.Query("SELECT DISTINCT event_id FROM faces WHERE event_id IS NOT NULL AND event_id != ''")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
