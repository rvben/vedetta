package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"iter"
	"math"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// EventMediaRef is the minimal projection of an event needed to reconcile its
// recorded media against the filesystem. It deliberately omits the heavy event
// fields so reconciliation does not hydrate full event rows.
type EventMediaRef struct {
	ID                string
	SnapshotPath      string
	SnapshotAvailable bool
	ClipPath          string
	ClipAvailable     bool
}

const eventMediaBatchSize = 256

// EventMediaBatches scans only up to the last row present at the start.
// Each cursor closes before the caller checks files or writes changes.
// The batch buffer can be modified and is reused on the next iteration.
func (d *DB) EventMediaBatches() iter.Seq2[[]EventMediaRef, error] {
	return func(yield func([]EventMediaRef, error) bool) {
		var end sql.NullInt64
		if err := d.db.QueryRow("SELECT MAX(rowid) FROM events").Scan(&end); err != nil {
			yield(nil, err)
			return
		}
		if !end.Valid {
			return
		}
		batch := make([]EventMediaRef, 0, eventMediaBatchSize)
		first := int64(math.MinInt64)
		for {
			refs, last, err := d.eventMediaPage(batch[:0], first, end.Int64)
			if err != nil {
				yield(nil, err)
				return
			}
			if len(refs) == 0 || !yield(refs, nil) || len(refs) < eventMediaBatchSize || last == end.Int64 {
				return
			}
			first = last + 1
		}
	}
}

func (d *DB) eventMediaPage(refs []EventMediaRef, first, end int64) ([]EventMediaRef, int64, error) {
	rows, err := d.db.Query(`
		SELECT rowid, id, snapshot_path, snapshot_available, clip_path, clip_available
		FROM events
		WHERE rowid BETWEEN ? AND ? AND (snapshot_path != '' OR clip_path != '')
		ORDER BY rowid LIMIT ?`, first, end, eventMediaBatchSize)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var last int64
	var ref EventMediaRef
	var snapPath, clipPath sql.NullString
	for rows.Next() {
		if err := rows.Scan(&last, &ref.ID, &snapPath, &ref.SnapshotAvailable, &clipPath, &ref.ClipAvailable); err != nil {
			return nil, 0, err
		}
		ref.SnapshotPath = snapPath.String
		ref.ClipPath = clipPath.String
		refs = append(refs, ref)
	}
	return refs, last, rows.Err()
}

// UpdateEventMediaAvailability commits changed flags for a single page.
// A replacement at a different path invalidates the observation.
func (d *DB) UpdateEventMediaAvailability(changes []EventMediaRef) error {
	stmt, err := d.db.Prepare(`
		UPDATE events SET snapshot_available = ?, clip_available = ?
		WHERE id = ? AND COALESCE(snapshot_path, '') = ? AND COALESCE(clip_path, '') = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	batch := tx.Stmt(stmt)
	for i, ref := range changes {
		if err := updateMediaFlags(batch, ref); err != nil {
			if !isConstraintError(err) {
				return err
			}
			_ = tx.Rollback()
			return errors.Join(err, retryMediaFlags(stmt, changes, i))
		}
	}
	return tx.Commit()
}

// A constraint may abort the whole transaction. Retry the other rows
// independently, stopping on database failures such as a full disk.
func retryMediaFlags(stmt *sql.Stmt, changes []EventMediaRef, rejected int) error {
	var failures []error
	for i, ref := range changes {
		if i == rejected {
			continue
		}
		if err := updateMediaFlags(stmt, ref); err != nil {
			failures = append(failures, err)
			if !isConstraintError(err) {
				break
			}
		}
	}
	return errors.Join(failures...)
}

func isConstraintError(err error) bool {
	e, ok := errors.AsType[*sqlite.Error](err)
	return ok && e.Code()&0xff == sqlite3.SQLITE_CONSTRAINT
}

func updateMediaFlags(stmt *sql.Stmt, ref EventMediaRef) error {
	if _, err := stmt.Exec(ref.SnapshotAvailable, ref.ClipAvailable, ref.ID, ref.SnapshotPath, ref.ClipPath); err != nil {
		return fmt.Errorf("event %q: %w", ref.ID, err)
	}
	return nil
}
