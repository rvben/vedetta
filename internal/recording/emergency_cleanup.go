package recording

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/rvben/vedetta/internal/config"
)

// EmergencyDelete drops the oldest eligible segments only when the recording
// disk is below its free-space minimum. It returns the number removed even if
// a later measurement fails.
func (r *Recorder) EmergencyDelete(ctx context.Context, cfg config.UrgentCleanupConfig) (int, error) {
	r.segmentOpMu.Lock()
	defer r.segmentOpMu.Unlock()
	return r.emergencyDeleteLocked(ctx, cfg, r.segments.Disk().FreshAvailable)
}

// emergencyDeleteLocked requires segmentOpMu. Normal retention or another
// program may already have freed enough space, so only a fresh reading can
// start a batch.
func (r *Recorder) emergencyDeleteLocked(ctx context.Context, cfg config.UrgentCleanupConfig, freeSpace func() (uint64, error)) (int, error) {
	if !cfg.Enabled || ctx.Err() != nil {
		return 0, nil
	}

	minRequired := r.segments.Disk().MinRequired()
	floor := time.Now().Add(-cfg.MinRetention)
	for {
		available, err := freeSpace()
		if err != nil {
			return 0, fmt.Errorf("measure free space before emergency cleanup: %w", err)
		}
		if available >= minRequired {
			return 0, nil
		}
		deleted, dropped, err := r.emergencyDeleteBatch(ctx, cfg, floor, minRequired, freeSpace)
		// Entries without a file free nothing. The next ones may have files.
		if err != nil || deleted > 0 || dropped == 0 || ctx.Err() != nil {
			return deleted, err
		}
	}
}

// emergencyDeleteBatch removes up to one batch of the oldest segments. dropped
// counts the index entries that turned out to have no file.
func (r *Recorder) emergencyDeleteBatch(ctx context.Context, cfg config.UrgentCleanupConfig, floor time.Time, minRequired uint64, freeSpace func() (uint64, error)) (deleted, dropped int, err error) {
	candidates, err := r.db.GetOldestSegmentsOlderThan(cfg.BatchSize, floor)
	if err != nil {
		return 0, 0, err
	}
	if len(candidates) == 0 {
		slog.Warn("emergency cleanup: nothing to delete above retention floor",
			"min_retention", cfg.MinRetention,
		)
		return 0, 0, nil
	}

	target := minRequired + minRequired/2
	for _, seg := range candidates {
		if ctx.Err() != nil {
			break
		}
		slog.Warn("emergency cleanup: deleting segment below retention window",
			"camera", seg.Camera,
			"path", seg.Path,
			"age", time.Since(seg.EndTime).Round(time.Minute),
			"size_mb", seg.SizeBytes/(1024*1024),
		)
		removed, err := r.segments.RemoveSegment(seg)
		switch {
		case errors.Is(err, errVolumeUnavailable):
			return deleted, dropped, err
		case err != nil:
			slog.Error("emergency cleanup: remove failed", "path", seg.Path, "error", err)
		case removed:
			deleted++
		default:
			dropped++
		}

		// Even a failed removal can free space if the file was unlinked
		// before its index update failed. Refresh the recording cache too.
		available, err := freeSpace()
		if err != nil {
			return deleted, dropped, fmt.Errorf("measure free space during emergency cleanup: %w", err)
		}
		if available >= target {
			slog.Info("emergency cleanup: disk recovered",
				"available_mb", available/(1024*1024),
				"target_mb", target/(1024*1024),
				"deleted", deleted,
			)
			break
		}
	}
	return deleted, dropped, nil
}
