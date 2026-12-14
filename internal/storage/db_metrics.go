package storage

import (
	"context"
	"database/sql"

	"github.com/rvben/vedetta/internal/camera"
)

// MetricCounts holds the retained rows visible to one metrics scrape.
type MetricCounts struct {
	Events, Segments int64
	Unanswered       map[string]int64
}

const sqlUnansweredDoorbells = `
	SELECT camera, COUNT(*) FROM events
	WHERE kind = ? AND answered_at IS NULL
	GROUP BY camera`

// ReadMetricCounts uses one snapshot so a concurrent press or retention
// batch cannot leave a scrape reporting more unanswered rings than events.
func (d *DB) ReadMetricCounts(ctx context.Context) (MetricCounts, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return MetricCounts{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var counts MetricCounts
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM events), (SELECT COUNT(*) FROM segments)`).
		Scan(&counts.Events, &counts.Segments); err != nil {
		return MetricCounts{}, err
	}
	rows, err := tx.QueryContext(ctx, sqlUnansweredDoorbells, camera.EventKindDoorbell)
	if err != nil {
		return MetricCounts{}, err
	}
	defer func() { _ = rows.Close() }()

	counts.Unanswered = make(map[string]int64)
	for rows.Next() {
		var name string
		var count int64
		if err := rows.Scan(&name, &count); err != nil {
			return MetricCounts{}, err
		}
		counts.Unanswered[name] = count
	}
	if err := rows.Err(); err != nil {
		return MetricCounts{}, err
	}
	return counts, nil
}
