package recording

import (
	"errors"
	"iter"
	"log/slog"
	"os"

	"github.com/rvben/vedetta/internal/storage"
)

// eventMediaStore is the slice of storage the reconciler needs. Injecting it as
// an interface keeps the skip-when-unchanged logic unit-testable; *storage.DB
// satisfies it in production.
type eventMediaStore interface {
	EventMediaBatches() iter.Seq2[[]storage.EventMediaRef, error]
	UpdateEventMediaAvailability(changes []storage.EventMediaRef) error
}

// A failed drive check says nothing about whether an individual file
// still exists. Keep its last observation until the next successful pass.
func reconcileEventMediaAvailability(store eventMediaStore, stat func(string) (os.FileInfo, error)) {
	available := func(path string, previous bool) bool {
		if path == "" {
			return false
		}
		fi, err := stat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return false
			}
			return previous
		}
		return fi.Mode().IsRegular() && fi.Size() > 0
	}
	for refs, err := range store.EventMediaBatches() {
		if err != nil {
			slog.Error("failed to query events for media reconciliation", "error", err)
			return
		}
		changes := refs[:0]
		for _, ref := range refs {
			snapshotAvailable := available(ref.SnapshotPath, ref.SnapshotAvailable)
			clipAvailable := available(ref.ClipPath, ref.ClipAvailable)
			if snapshotAvailable == ref.SnapshotAvailable && clipAvailable == ref.ClipAvailable {
				continue
			}
			ref.SnapshotAvailable = snapshotAvailable
			ref.ClipAvailable = clipAvailable
			changes = append(changes, ref)
		}
		if len(changes) > 0 {
			if err := store.UpdateEventMediaAvailability(changes); err != nil {
				slog.Error("failed to update media availability", "error", err)
			}
		}
	}
}
