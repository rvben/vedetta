package recording

import (
	"errors"
	"log/slog"
	"os"

	"github.com/rvben/vedetta/internal/storage"
)

// eventMediaStore is the slice of storage the reconciler needs. Injecting it as
// an interface keeps the skip-when-unchanged logic unit-testable; *storage.DB
// satisfies it in production.
type eventMediaStore interface {
	EventMediaRefs() ([]storage.EventMediaRef, error)
	UpdateEventMediaAvailability(ref storage.EventMediaRef, snapshotAvailable, clipAvailable bool) error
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
	refs, err := store.EventMediaRefs()
	if err != nil {
		slog.Error("failed to query events for media reconciliation", "error", err)
		return
	}

	for _, ref := range refs {
		snapshotAvailable := available(ref.SnapshotPath, ref.SnapshotAvailable)
		clipAvailable := available(ref.ClipPath, ref.ClipAvailable)

		if snapshotAvailable == ref.SnapshotAvailable && clipAvailable == ref.ClipAvailable {
			continue // nothing changed; avoid a needless row write
		}

		if err := store.UpdateEventMediaAvailability(ref, snapshotAvailable, clipAvailable); err != nil {
			slog.Error("failed to update media availability", "id", ref.ID, "error", err)
		}
	}
}
