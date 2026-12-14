package recording

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/rvben/vedetta/internal/storage"
)

// StartRetentionCleanup runs a background goroutine that periodically
// removes recordings older than the configured retention period.
// When disk space is critically low, cleanup runs every 30 seconds
// instead of every hour to recover space as quickly as possible.
// If normal age-based cleanup is still not enough to free space,
// EmergencyDelete is invoked: it drops the oldest segments regardless
// of retain_days, preserving only the last UrgentCleanup.MinRetention
// of recordings. This prevents the recorder from silently pausing when
// disk fills completely.
func (r *Recorder) StartRetentionCleanup(ctx context.Context) {
	go func() {
		r.runCleanup()

		normalTicker := time.NewTicker(1 * time.Hour)
		urgentTicker := time.NewTicker(30 * time.Second)
		defer normalTicker.Stop()
		defer urgentTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-normalTicker.C:
				r.runCleanup()
			case <-urgentTicker.C:
				threshold := r.segments.Disk().MinRequired()
				avail := r.segments.DiskAvailable()
				if avail >= threshold {
					continue
				}
				slog.Warn("urgent retention cleanup triggered by low disk space",
					"available_mb", avail/(1024*1024),
					"threshold_mb", threshold/(1024*1024),
				)
				r.runUrgentCleanup(ctx)
			}
		}
	}()
}

// runCleanup acquires segmentOpMu and runs one retention pass.
// The periodic loop calls this. Callers that already hold
// segmentOpMu must call runCleanupLocked directly instead.
func (r *Recorder) runCleanup() {
	r.segmentOpMu.Lock()
	defer r.segmentOpMu.Unlock()
	r.runCleanupLocked()
}

// runUrgentCleanup serializes normal retention and emergency cleanup with
// other retention, manual deletion and recompression passes.
func (r *Recorder) runUrgentCleanup(ctx context.Context) {
	r.segmentOpMu.Lock()
	defer r.segmentOpMu.Unlock()

	r.runCleanupLocked()

	n, err := r.emergencyDeleteLocked(ctx, r.config.UrgentCleanup, r.segments.Disk().FreshAvailable)
	if err != nil {
		slog.Error("emergency cleanup failed", "segments_deleted", n, "error", err)
		return
	}
	if n > 0 {
		slog.Warn("emergency cleanup dropped segments below retain_days",
			"segments_deleted", n,
			"min_retention", r.config.UrgentCleanup.MinRetention,
		)
	}
}

// runCleanupLocked is the actual retention body. Caller MUST hold
// r.segmentOpMu.
func (r *Recorder) runCleanupLocked() {
	slog.Debug("running retention cleanup")

	now := time.Now()

	// A retain value of 0 (or negative) means "keep forever". Age-based cleanup
	// runs only when its retain window is positive; otherwise computing
	// now.Add(-0) == now would expire and delete every record.
	r.cleanSegments()
	root, err := r.segments.openVolume()
	if err != nil {
		slog.Warn("recording drive unavailable during event cleanup", "error", err)
	} else {
		defer root.Close()
	}
	var eventCutoff time.Time
	if r.config.EventRetain > 0 {
		eventCutoff = now.Add(-time.Duration(r.config.EventRetain) * 24 * time.Hour)
	}
	snapshots, err := r.snapshotRoots()
	if err != nil {
		slog.Warn("snapshot drive unavailable during event cleanup", "error", err)
	}
	defer snapshots.close()
	nested, err := snapshots.pinNested(root, r.snapshotPath)
	if err != nil {
		slog.Warn("nested snapshot directory unavailable during cleanup", "error", err)
	}
	if root != nil {
		cleanMediaDir(root, eventCutoff, false, nil, nil)
	}
	if r.snapshotIndexErr == nil {
		r.cleanSnapshotDir(snapshots, r.snapshotPath, eventCutoff)
		if r.independentReserve() {
			r.cleanSnapshotDir(snapshots, r.snapshotFallbackPath, eventCutoff)
		}
	}
	if r.eventConfig.RetainDays > 0 {
		eventMetadataCutoff := now.Add(-time.Duration(r.eventConfig.RetainDays) * 24 * time.Hour)
		r.cleanEventMetadata(eventMetadataCutoff)
	}
	if r.config.RetainDays > 0 {
		segmentCutoff := now.Add(-time.Duration(r.config.RetainDays) * 24 * time.Hour)
		r.cleanMotionActivity(segmentCutoff)
	}
	scan := mediaScan{recorder: r, recordings: root, snapshots: snapshots, nested: nested}
	reconcileEventMediaAvailability(r.db, scan.stat)
	scan.close()
	r.enforceStorageCap()
}

// enforceStorageCap deletes the oldest segments until total storage is under the configured cap.
func (r *Recorder) enforceStorageCap() {
	cap := r.config.MaxStorageBytes()
	if cap <= 0 {
		return
	}

	totalBytes, err := r.db.TotalStorageBytes()
	if err != nil {
		slog.Error("failed to query total storage for cap enforcement", "error", err)
		return
	}

	if totalBytes <= cap {
		return
	}

	slog.Warn("storage exceeds cap, removing oldest segments",
		"total", totalBytes,
		"cap", cap,
	)

	// Fetch oldest segments in batches rather than loading all per camera.
	for totalBytes > cap {
		oldest, err := r.db.GetOldestSegments(20)
		if err != nil {
			slog.Error("failed to query oldest segments", "error", err)
			return
		}
		if len(oldest) == 0 {
			return
		}

		removed := false
		for _, seg := range oldest {
			if totalBytes <= cap {
				return
			}

			slog.Debug("removing segment for storage cap",
				"camera", seg.Camera,
				"path", seg.Path,
			)
			if err := r.segments.RemoveSegment(seg.Camera, seg.Path); err != nil {
				slog.Error("failed to remove segment", "path", seg.Path, "error", err)
				if errors.Is(err, errVolumeUnavailable) {
					return
				}
				continue
			}
			totalBytes -= seg.SizeBytes
			removed = true
		}
		// An unchanged batch would repeat forever while holding segmentOpMu.
		// A later pass retries when the volume or index is writable again.
		if !removed {
			return
		}
	}
}

// cleanSegments removes expired segments. Each camera uses its per-camera
// retain_days override if configured; otherwise the global RetainDays applies.
//
// Per-camera overrides can extend OR shorten retention relative to the global.
// When extending (e.g. global=7, cam=30), segments selected by the global
// query are filtered out for that camera. When shortening (e.g. global=7,
// cam=1), an additional per-camera query catches segments the global query
// would miss.
func (r *Recorder) cleanSegments() {
	now := time.Now()

	// A global retain_days of 0 (or negative) means "keep forever": the
	// global expiry query is skipped entirely. Explicit per-camera overrides
	// (always > 0) still apply so a camera can opt into shorter retention even
	// when the global default keeps everything.
	globalEnabled := r.config.RetainDays > 0
	globalCutoff := now.Add(-time.Duration(r.config.RetainDays) * 24 * time.Hour)

	var expired []storage.SegmentRecord
	if globalEnabled {
		var err error
		expired, err = r.db.GetSegmentsEndingBefore(globalCutoff)
		if err != nil {
			slog.Error("failed to query expired segments", "error", err)
			return
		}
	}

	// Per-camera overrides: pick up segments older than the per-camera cutoff.
	// When the global query is enabled, only cameras with shorter-than-global
	// retention add new rows (longer overrides are filtered below). When the
	// global query is disabled, every override drives its own deletions.
	for cam, days := range r.cameraRetention {
		camCutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
		if globalEnabled && !camCutoff.After(globalCutoff) {
			continue // override is >= global; the global query already covered it
		}
		more, err := r.db.GetSegmentsEndingBeforeForCamera(cam, camCutoff)
		if err != nil {
			slog.Error("failed to query expired segments for camera", "camera", cam, "error", err)
			continue
		}
		expired = append(expired, more...)
	}

	if len(expired) == 0 {
		return
	}

	slog.Debug("retention cleanup: removing expired segments", "count", len(expired))
	seen := make(map[string]struct{}, len(expired))
	for _, seg := range expired {
		if _, dup := seen[seg.Path]; dup {
			continue
		}
		seen[seg.Path] = struct{}{}

		// For cameras with longer-than-global retention, the global query may
		// have included segments that should still be kept.
		if days, ok := r.cameraRetention[seg.Camera]; ok {
			camCutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
			if seg.EndTime.After(camCutoff) {
				continue
			}
		}

		slog.Debug("removing expired segment",
			"camera", seg.Camera,
			"path", seg.Path,
			"age", time.Since(seg.EndTime).Round(time.Hour),
		)
		if err := r.segments.RemoveSegment(seg.Camera, seg.Path); err != nil {
			slog.Error("failed to remove segment", "path", seg.Path, "error", err)
			if errors.Is(err, errVolumeUnavailable) {
				return
			}
		}
	}
}

func (r *Recorder) cleanSnapshotDir(snapshots snapshotRoots, dir string, cutoff time.Time) {
	if dir == "" {
		return
	}
	var root *os.Root
	var err error
	var skip []string
	if _, local := recordingRelative(r.segments.baseDir, dir); local {
		// The independent reserve cannot overlap the recording tree.
		primary := snapshots[nil]
		if primary == nil {
			return
		}
		root, err = primary.OpenRoot(".")
	} else if v, name := r.snapshotDrive(dir); v != nil {
		if snapshots[v] == nil {
			return
		}
		root, err = snapshots[v].OpenRoot(name)
	} else {
		root, err = os.OpenRoot(dir)
	}
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("open snapshots for cleanup", "path", dir, "error", err)
		}
		return
	}
	defer root.Close()
	// A parent directory must not walk into a separately paired mount.
	base, err := filepath.Abs(dir)
	if err != nil {
		slog.Warn("cannot resolve snapshot directory", "error", err)
		return
	}
	children := []string{r.segments.baseDir}
	for _, v := range r.snapshotDrives {
		children = append(children, v.dir)
	}
	for _, child := range children {
		if rel, local := recordingRelative(base, child); local && rel != "." {
			skip = append(skip, rel)
		}
	}
	// Only user-selected object images outlive the snapshot window.
	// A failed lookup must not turn every reference into an orphan.
	var keep map[string]bool
	if !cutoff.IsZero() {
		paths, err := r.db.ObjectCropPaths()
		if err != nil {
			slog.Warn("cannot check object references during snapshot cleanup", "error", err)
		} else {
			keep = make(map[string]bool, len(paths))
			for _, p := range paths {
				if rel, ok := recordingRelative(base, p); ok {
					keep[rel] = true
				}
			}
		}
	}
	cleanMediaDir(root, cutoff, true, skip, keep)
}

// Walk and remove through the same directory handle. An empty cutoff
// disables age-based expiry but still allows empty directory cleanup.
func cleanMediaDir(root *os.Root, cutoff time.Time, snapshots bool, skip []string, keep map[string]bool) {
	var clean func(string)
	clean = func(dir string) {
		entries, err := fs.ReadDir(root.FS(), dir)
		if err != nil {
			slog.Warn("read event media directory", "path", dir, "error", err)
			return
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			if entry.IsDir() {
				if !slices.Contains(skip, path) {
					clean(path)
				}
				continue
			}
			if cutoff.IsZero() {
				continue
			}
			if snapshots {
				if filepath.Ext(path) != ".jpg" || keep[path] || (dir == "objects" && keep == nil) {
					continue
				}
			} else if filepath.Ext(path) != ".mp4" || filepath.Base(filepath.Dir(dir)) != "clips" {
				continue
			}
			info, err := entry.Info()
			if err == nil && info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
				if err := root.Remove(path); err != nil {
					slog.Warn("remove expired event media", "path", path, "error", err)
				}
			}
		}
		if dir != "." && filepath.Base(dir) != "segments" && filepath.Base(dir) != "clips" {
			// Remove succeeds only if no files remain.
			_ = root.Remove(dir)
		}
	}
	clean(".")
}

func (r *Recorder) cleanEventMetadata(cutoff time.Time) {
	if err := r.db.DeleteFacesOlderThan(cutoff); err != nil {
		slog.Error("failed to delete expired faces", "error", err)
	}
	if err := r.db.DeleteEventsOlderThan(cutoff); err != nil {
		slog.Error("failed to delete expired events", "error", err)
	}
}

func (r *Recorder) cleanMotionActivity(cutoff time.Time) {
	if err := r.db.DeleteMotionActivityBefore(cutoff); err != nil {
		slog.Error("failed to delete expired motion activity", "error", err)
	}
}
