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

// emergencyDeleteLocked requires segmentOpMu. Normal retention may already
// have freed enough space, so only a fresh reading can start a batch.
func (r *Recorder) emergencyDeleteLocked(ctx context.Context, cfg config.UrgentCleanupConfig, freeSpace func() (uint64, error)) (int, error) {
	if !cfg.Enabled || ctx.Err() != nil {
		return 0, nil
	}

	minRequired := r.segments.Disk().MinRequired()
	available, err := freeSpace()
	if err != nil {
		return 0, fmt.Errorf("measure free space before emergency cleanup: %w", err)
	}
	if available >= minRequired {
		return 0, nil
	}

	floor := time.Now().Add(-cfg.MinRetention)
	candidates, err := r.db.GetOldestSegmentsOlderThan(cfg.BatchSize, floor)
	if err != nil {
		return 0, err
	}
	if len(candidates) == 0 {
		slog.Warn("emergency cleanup: nothing to delete above retention floor",
			"min_retention", cfg.MinRetention,
		)
		return 0, nil
	}

	target := minRequired + minRequired/2
	deleted := 0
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
		if err := r.segments.RemoveSegment(seg.Camera, seg.Path); err != nil {
			if errors.Is(err, errVolumeUnavailable) {
				return deleted, err
			}
			slog.Error("emergency cleanup: remove failed", "path", seg.Path, "error", err)
		} else {
			deleted++
		}

		// Even a failed removal can free space if the file was unlinked
		// before its index update failed. Refresh the recording cache too.
		available, err = freeSpace()
		if err != nil {
			return deleted, fmt.Errorf("measure free space during emergency cleanup: %w", err)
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
	return deleted, nil
}
