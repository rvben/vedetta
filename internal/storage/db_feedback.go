package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/rvben/vedetta/internal/camera"
)

// SetFalsePositive changes review priority without rewriting detector evidence.
// The evidence link is checked inside the same transaction as the correction.
func (d *DB) SetFalsePositive(activityID, eventID, actor string, marked bool, ref *camera.Reference) (*Activity, error) {
	tx, err := d.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var linked int
	err = tx.QueryRow(`SELECT 1 FROM activity_events ae JOIN events e ON e.id=ae.event_id
		WHERE ae.activity_id=? AND ae.event_id=? AND e.kind='object'`, activityID, eventID).Scan(&linked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrActivityEvidenceMissing
	}
	if err != nil {
		return nil, err
	}
	if marked {
		var data []byte
		if ref != nil {
			data, err = json.Marshal(ref)
			if err != nil {
				return nil, err
			}
		}
		_, err = tx.Exec(`INSERT INTO detection_feedback(event_id,actor,created_at,reference) VALUES (?,?,?,?)
			ON CONFLICT(event_id) DO UPDATE SET reference=excluded.reference
			WHERE detection_feedback.reference IS NULL`, eventID, actor, utc(time.Now()), data)
	} else {
		_, err = tx.Exec("DELETE FROM detection_feedback WHERE event_id=?", eventID)
	}
	if err != nil {
		return nil, err
	}
	id, err := reconcileActivityTx(tx, activityID)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetActivityByID(id)
}

func (d *DB) FalsePositives(name string) ([]camera.Reference, error) {
	rows, err := d.db.Query(`SELECT f.event_id,f.reference FROM detection_feedback f JOIN events e ON f.event_id=e.id
		WHERE e.camera=? AND f.reference IS NOT NULL`, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var refs []camera.Reference
	for rows.Next() {
		var data []byte
		var ref camera.Reference
		if err := rows.Scan(&ref.EventID, &data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &ref); err != nil {
			slog.Warn("invalid detection feedback", "camera", name, "error", err)
			continue
		}
		refs = append(refs, ref)
	}
	return refs, rows.Err()
}
