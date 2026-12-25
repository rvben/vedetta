package recording

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/rtsp"
	"github.com/rvben/vedetta/internal/safepath"
	"github.com/rvben/vedetta/internal/snapshot"
	"github.com/rvben/vedetta/internal/storage"
)

// StorageStats contains aggregate storage information.
type StorageStats struct {
	// Refreshed distinguishes startup from a completed refresh with a failed read.
	Refreshed bool
	Segments  *storage.SegmentUsage
	// ClipBytes and CameraClipBytes count event clips, which live beside the
	// segments on the recording filesystem.
	ClipBytes       int64            `json:"clip_bytes"`
	CameraClipBytes map[string]int64 `json:"camera_clip_bytes"`
	DiskMeasured    bool
	DiskAvailable   uint64             `json:"disk_available_bytes"`
	DiskLow         bool               `json:"disk_low"`
	RecordingPaused bool               `json:"recording_paused"`
	NextFileBlocked bool               `json:"next_file_blocked"`
	Recompression   RecompressionStats `json:"recompression"`
	Projection      *StorageProjection `json:"projection"`
}

// UsedBytes includes event clips. Both measurements must be complete.
func (s StorageStats) UsedBytes() (int64, bool) {
	if s.Segments == nil || s.CameraClipBytes == nil {
		return 0, false
	}
	return s.Segments.TotalBytes + s.ClipBytes, true
}

// RecompressionStats summarises the tiered storage recompression feature.
type RecompressionStats struct {
	Enabled              bool      `json:"enabled"`
	IsRunning            bool      `json:"is_running"`
	LastRun              time.Time `json:"last_run,omitempty"`
	SegmentsRecompressed int64     `json:"segments_recompressed"`
	ClipsRecompressed    int64     `json:"clips_recompressed"`
	BytesReclaimed       int64     `json:"bytes_reclaimed"`
	TranscodeFailures    int64     `json:"transcode_failures"`
	WorkerCrashes        int64     `json:"worker_crashes"`
	WorkerTimeouts       int64     `json:"worker_timeouts"`
}

// StorageProjection projects future storage usage based on current ingest
// rate, retention config, and observed segment history. Helps answer
// "will my config fit?" and "how long until disk is full?" before limits
// are actually hit.
type StorageProjection struct {
	// DailyIngestBytes is the observed ingest rate computed from segments
	// written in the last 24 hours.
	DailyIngestBytes int64 `json:"daily_ingest_bytes"`

	// SteadyStateBytes is the predicted total storage usage once retention
	// is fully cycling (daily ingest × retain days, plus a small buffer).
	SteadyStateBytes int64 `json:"steady_state_bytes"`

	// SteadyStateFits is true when the projected steady state will fit on
	// the disk with a 5% safety margin.
	SteadyStateFits bool `json:"steady_state_fits"`

	// HeadroomBytes is the disk space remaining after steady state. Negative
	// values mean the config will not fit.
	HeadroomBytes int64 `json:"headroom_bytes"`

	// DaysUntilFull is a linear projection of days until the disk fills at
	// the current ingest rate, assuming no retention cleanup kicks in.
	// Only set while the system is still filling (oldest segment younger
	// than retain_days). Negative means already full.
	DaysUntilFull *float64 `json:"days_until_full,omitempty"`

	// OldestSegmentDays is the age in days of the oldest segment in the
	// database. When this exceeds RetainDays, the system is at steady state.
	OldestSegmentDays float64 `json:"oldest_segment_days"`

	// RetainDays is the configured continuous recording retention.
	RetainDays int `json:"retain_days"`

	// Status is a human-readable summary: ok, warning, insufficient, critical.
	// - ok: steady state fits comfortably (<85% of disk)
	// - warning: steady state uses 85-95% of disk OR <14 days until full
	// - insufficient: steady state will not fit — config is broken
	// - critical: disk is already full (disk_low flag tripped)
	Status string `json:"status"`
}

// Recorder manages saving video clips for detected events.
type Recorder struct {
	config               config.RecordingConfig
	eventConfig          config.EventConfig
	db                   *storage.DB
	hub                  *rtsp.Hub
	segments             *SegmentRecorder
	recompressor         *Recompressor
	cameraURLs           map[string]string // camera name → record RTSP URL
	cameraRetention      map[string]int    // camera name → retain_days override (only cameras with explicit overrides)
	startTime            time.Time
	snapshotPath         string
	snapshotFallbackPath string
	snapshotSaver        *snapshot.Saver
	external             *snapshotVolume
	reserve              *snapshotVolume
	snapshotDrives       []*snapshotVolume
	snapshotIndexErr     error
	exportProcess        func(context.Context, io.Writer, []media.ClipInput) error
	staleExports         sync.Once

	// segmentOpMu serializes every operation that creates, renames, or
	// deletes a segment, clip, or snapshot file. Callers that perform
	// any of those file operations must hold this mutex.
	segmentOpMu sync.Mutex

	// Cached storage stats refreshed in background
	statsMu     sync.RWMutex
	cachedStats StorageStats

	storageCache atomic.Pointer[storageCache]
}

// New builds the recorder and prepares its drives. A drive that does not answer
// within driveTimeout does not hold up the rest of the process.
func New(cfg config.RecordingConfig, eventCfg config.EventConfig, cameras []config.CameraConfig, db *storage.DB, hub *rtsp.Hub, snapshotPath, snapshotFallbackPath string, snapshotSaver *snapshot.Saver) *Recorder {
	r := newRecorder(cfg, eventCfg, cameras, db, hub, snapshotPath, snapshotFallbackPath, snapshotSaver)
	r.prepareDrives()
	return r
}

// newRecorder builds the recorder from the configuration and the index. It does
// not touch the recording or snapshot drives.
func newRecorder(cfg config.RecordingConfig, eventCfg config.EventConfig, cameras []config.CameraConfig, db *storage.DB, hub *rtsp.Hub, snapshotPath, snapshotFallbackPath string, snapshotSaver *snapshot.Saver) *Recorder {
	r := &Recorder{
		config:               cfg,
		eventConfig:          eventCfg,
		db:                   db,
		hub:                  hub,
		segments:             NewSegmentRecorder(cfg, db, hub),
		cameraURLs:           make(map[string]string),
		cameraRetention:      buildCameraRetention(cameras),
		startTime:            time.Now(),
		snapshotPath:         snapshotPath,
		snapshotFallbackPath: snapshotFallbackPath,
		snapshotSaver:        snapshotSaver,
		exportProcess:        media.WriteClip,
	}
	r.segments.playback.OpenFile = r.OpenSegment
	r.storageCache.Store(&storageCache{})
	r.initSnapshotVolume()
	r.recompressor = NewRecompressor(cfg.TieredStorage, cameras, r.segments, &r.segmentOpMu)
	return r
}

// prepareDrives pairs the drives and tidies up after an earlier process. That
// goes on in the background for a drive that does not answer, because live view,
// detection and the API do not need the drive.
func (r *Recorder) prepareDrives() {
	root, err := r.segments.drive.open(func() (*os.Root, error) {
		if err := os.MkdirAll(r.config.Path, 0o755); err != nil {
			slog.Error("failed to create recording directory", "path", r.config.Path, "error", err)
		}
		root, err := r.segments.openVolumeBlocking()
		if err == nil {
			r.removeStaleExports(root)
		}
		return root, err
	})
	if err != nil {
		slog.Warn("cannot identify recording root, preserving missing segment entries", "path", r.segments.baseDir, "error", err)
	} else {
		root.Close()
	}
	if r.external == nil {
		return
	}
	root, err = r.openSnapshotDrive(r.external, false)
	if err != nil {
		slog.Warn("cannot verify snapshot directory", "path", r.external.dir, "error", err)
	}
	if root != nil {
		root.Close()
	}
}

// removeStaleExports discards what an earlier process left behind, once and
// before this process creates an export of its own. root must be the paired
// drive.
func (r *Recorder) removeStaleExports(root *os.Root) {
	r.staleExports.Do(func() { _ = root.RemoveAll(".exports") })
}

// Playback shares fragment indexes between the recorder and its readers.
func (r *Recorder) Playback() *media.HLSCache {
	return &r.segments.playback
}

// RegisterCamera registers a camera's recording URL for direct-from-stream recording.
func (r *Recorder) RegisterCamera(name, rtspURL string) {
	r.cameraURLs[name] = rtspURL
}

// CameraURL returns the recording URL for a camera, or empty string if not registered.
func (r *Recorder) CameraURL(name string) string {
	return r.cameraURLs[name]
}

// StartTemporaryRecording begins segment recording for a single camera.
// Used when continuous recording is off but an event requires video.
// Cancel the context to stop recording.
func (r *Recorder) StartTemporaryRecording(ctx context.Context, cameraName, rtspURL string) {
	r.segments.StartRecording(ctx, cameraName, rtspURL)
}

// StopCameraRecording stops recording for a single camera.
func (r *Recorder) StopCameraRecording(name string) {
	r.segments.StopRecording(name)
}

// StartCameraRecording starts recording for a single camera.
func (r *Recorder) StartCameraRecording(ctx context.Context, name string) {
	url, ok := r.cameraURLs[name]
	if !ok {
		slog.Warn("no recording URL registered for camera", "camera", name)
		return
	}
	r.segments.StartRecording(ctx, name, url)
}

// StartContinuousRecording begins segment recording for all registered cameras
// that are not in the stoppedCameras set.
func (r *Recorder) StartContinuousRecording(ctx context.Context, stoppedCameras map[string]bool) {
	if !r.config.Continuous {
		slog.Info("continuous recording disabled")
		return
	}

	for name, url := range r.cameraURLs {
		if stoppedCameras[name] {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		r.segments.StartRecording(ctx, name, url)
	}

	// Retention starts concurrently. Keep each directory listing and its
	// imports together so cleanup cannot delete files between the two.
	r.segments.wg.Go(func() {
		for name := range r.cameraURLs {
			if ctx.Err() != nil {
				return
			}
			segDir, err := safepath.Join(r.config.Path, name, "segments")
			if err != nil {
				slog.Error("invalid segment scan directory", "camera", name, "error", err)
				continue
			}
			scan := func() error {
				r.segmentOpMu.Lock()
				defer r.segmentOpMu.Unlock()
				return r.segments.ScanExistingSegments(name, segDir)
			}
			err = scan()
			for WaitForDrive(ctx, err) {
				err = scan()
			}
			if err != nil {
				slog.Warn("skipping segment scan", "camera", name, "error", err)
			}
		}
	})

	slog.Info("continuous recording started", "cameras", len(r.cameraURLs))
}

// SaveClip extracts a clip around the event timestamp and persists its
// path on the event row. Blocks on segmentOpMu so a concurrent manual
// delete cannot run between ExtractClip and SetEventClip.
func (r *Recorder) SaveClip(ctx context.Context, event camera.Event) (ClipStats, error) {
	r.segmentOpMu.Lock()
	defer r.segmentOpMu.Unlock()

	root, err := r.segments.openVolume()
	if err != nil {
		return ClipStats{}, fmt.Errorf("%w: %w", errVolumeUnavailable, err)
	}
	defer root.Close()
	clipPath, stats, err := r.extractClip(ctx, root, event)
	if err != nil {
		return stats, fmt.Errorf("extract clip: %w", err)
	}

	previous, err := r.db.SetEventClip(event.ID, clipPath, stats.OutputBytes)
	if err != nil {
		removeClipFile(root, clipPath)
		return stats, fmt.Errorf("record event clip: %w", err)
	}
	// A retry loaded from SQLite uses UTC and can land in a different
	// date directory. Only retire MP4s under this camera's clips directory.
	if previous != clipPath && filepath.Ext(previous) == ".mp4" &&
		filepath.Dir(filepath.Dir(previous)) == filepath.Dir(filepath.Dir(clipPath)) {
		removeClipFile(root, previous)
	}

	slog.Info("clip saved",
		"camera", event.CameraName,
		"label", event.Label,
		"path", clipPath,
	)

	return stats, nil
}

// Close waits for all recording goroutines to finalize their segments,
// with a timeout to prevent hanging on shutdown.
func (r *Recorder) Close() {
	done := make(chan struct{})
	go func() {
		r.segments.Wait()
		close(done)
	}()
	select {
	case <-done:
		slog.Info("all recording segments finalized")
	case <-time.After(10 * time.Second):
		slog.Warn("timed out waiting for recording segments to finalize")
	}
}

// StartRecompressionJob begins the tiered storage recompression goroutine.
func (r *Recorder) StartRecompressionJob(ctx context.Context) {
	r.recompressor.Start(ctx)
}

// StartStatsRefresh begins a background loop that periodically refreshes
// cached storage stats. This prevents API handlers from blocking on DB queries.
func (r *Recorder) StartStatsRefresh(ctx context.Context) {
	go func() {
		// Initial refresh in the goroutine to avoid blocking startup
		// when segment scanning holds the DB connection.
		r.RefreshStats()

		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.RefreshStats()
			}
		}
	}()
}

// RefreshStats queries the database and updates the cached stats.
func (r *Recorder) RefreshStats() {
	usage, err := r.db.ReadSegmentUsage()
	if err != nil {
		slog.Error("failed to read segment usage", "error", err)
		// The longer-lived page cache must not mask a failed measurement.
		r.storageCache.Store(&storageCache{})
	}
	stats := StorageStats{Refreshed: true, Segments: usage}
	cache := r.storageCache.Load()
	root, disk, err := r.storageVolume()
	if isDriveStalled(err) {
		slog.Debug("storage not measured", "error", err)
	} else if err != nil {
		slog.Error("failed to read recording volume", "error", err)
	} else {
		stats.DiskMeasured = true
		stats.DiskAvailable = disk.Bavail * uint64(disk.Bsize)
		stats.DiskLow = stats.DiskAvailable < r.segments.Disk().MinRequired()
		stats.CameraClipBytes, err = cache.clipBytesByCamera(root, r.cameraNames())
		root.Close()
		if err != nil {
			slog.Error("failed to read clip usage", "error", err)
			r.storageCache.Store(&storageCache{})
		}
		for _, n := range stats.CameraClipBytes {
			stats.ClipBytes += n
		}
		stats.Projection = r.computeProjection(&stats)
	}
	stats.Recompression = r.recompressionStats()

	r.statsMu.Lock()
	r.cachedStats = stats
	r.statsMu.Unlock()
}

// computeProjection builds a StorageProjection from the current stats and
// recent segment history. Must be called with all stats fields already
// populated (TotalBytes, DiskAvailable, DiskLow).
func (r *Recorder) computeProjection(stats *StorageStats) *StorageProjection {
	if stats.Segments == nil {
		return nil
	}
	proj := &StorageProjection{
		RetainDays: r.config.RetainDays,
		Status:     "ok",
	}

	if r.config.RetainDays <= 0 {
		// No retention configured — can't project
		return proj
	}

	// Recent ingest rate: bytes added in the last 24h
	cutoff := time.Now().Add(-24 * time.Hour)
	recentBytes, err := r.db.SegmentBytesSince(cutoff)
	if err != nil {
		slog.Warn("projection: failed to query recent bytes", "error", err)
		return nil
	}
	proj.DailyIngestBytes = recentBytes

	// Oldest segment age
	oldest, err := r.db.OldestSegmentTime()
	if err != nil {
		slog.Warn("projection: failed to query oldest segment", "error", err)
		return nil
	}
	if oldest.IsZero() {
		return proj
	}
	proj.OldestSegmentDays = time.Since(oldest).Hours() / 24.0

	// Steady state: daily ingest × retain days
	proj.SteadyStateBytes = recentBytes * int64(r.config.RetainDays)

	totalDisk := int64(stats.DiskAvailable) + stats.Segments.TotalBytes
	if totalDisk <= 0 {
		return proj
	}

	const safetyMargin = 0.95
	safeCapacity := int64(float64(totalDisk) * safetyMargin)
	proj.HeadroomBytes = safeCapacity - proj.SteadyStateBytes
	proj.SteadyStateFits = proj.HeadroomBytes >= 0

	// Days until full (linear): only meaningful while still filling
	stillFilling := proj.OldestSegmentDays < float64(r.config.RetainDays)
	if stillFilling && recentBytes > 0 {
		remaining := safeCapacity - stats.Segments.TotalBytes
		days := float64(remaining) / float64(recentBytes)
		proj.DaysUntilFull = &days
	}

	// Status classification
	switch {
	case stats.DiskLow:
		proj.Status = "critical"
	case !proj.SteadyStateFits:
		proj.Status = "insufficient"
	case float64(proj.SteadyStateBytes) > float64(safeCapacity)*0.90:
		// Steady state > 85% of disk (since safeCapacity is already 95% of total)
		proj.Status = "warning"
	case proj.DaysUntilFull != nil && *proj.DaysUntilFull < 14:
		proj.Status = "warning"
	}

	return proj
}

// StorageStats returns cached aggregate storage information, updated in the
// background every 10s by StartStatsRefresh. RecordingPaused and
// NextFileBlocked are read live: the refresh opens the recording volume, so a
// disk that stops answering blocks it and would keep the last value from before
// the outage in the cache.
func (r *Recorder) StorageStats() StorageStats {
	r.statsMu.RLock()
	stats := r.cachedStats
	r.statsMu.RUnlock()
	stats.RecordingPaused = r.recordingPaused()
	stats.NextFileBlocked = r.segments != nil && r.segments.AnyNextFileBlocked()
	return stats
}

// recompressionStats snapshots the tiered storage recompression state. It is
// segment-independent, so it is safe to call from StorageBreakdown even when
// the segment store is absent.
func (r *Recorder) recompressionStats() RecompressionStats {
	if r.recompressor == nil {
		return RecompressionStats{Enabled: r.config.TieredStorage.Enabled}
	}
	rStats := r.recompressor.Stats()
	return RecompressionStats{
		Enabled:              r.config.TieredStorage.Enabled,
		IsRunning:            rStats.IsRunning,
		LastRun:              rStats.LastRun,
		SegmentsRecompressed: rStats.SegmentsRecompressed,
		ClipsRecompressed:    rStats.ClipsRecompressed,
		BytesReclaimed:       rStats.BytesReclaimed,
		TranscodeFailures:    rStats.TranscodeFailures,
		WorkerCrashes:        rStats.WorkerCrashes,
		WorkerTimeouts:       rStats.WorkerTimeouts,
	}
}

// DiskAvailable returns the bytes available on the recording filesystem.
func (r *Recorder) DiskAvailable() uint64 {
	return r.segments.DiskAvailable()
}

// AnyCameraPaused returns true if any camera's recording is paused, by disk
// pressure or by a recording volume that fails or does not answer.
func (r *Recorder) AnyCameraPaused() bool {
	return r.segments.AnyPaused()
}

// DiskMonitorSampler returns the DiskSampler used by DiskMonitor. Convenience
// accessor so main.go doesn't need to reach through r.segments.Disk().
func (r *Recorder) DiskMonitorSampler() DiskSampler {
	return r.segments.Disk()
}

// HasSegments returns true if there are any segments covering the given time for a camera.
func (r *Recorder) HasSegments(cameraName string, t time.Time) bool {
	// Check a small window around the timestamp
	from := t.Add(-1 * time.Second)
	to := t.Add(1 * time.Second)
	segments := r.segments.FindSegments(cameraName, from, to)
	return len(segments) > 0
}

// ExportResult holds a prepared export ready to be served via http.ServeContent.
// The caller must call Close when done.
type ExportResult struct {
	File *os.File
}

// Close releases the prepared export.
func (er *ExportResult) Close() {
	er.File.Close()
}

// PrepareExport builds an MP4 covering [from, to) for a camera and returns
// a result that can be streamed. This separates validation/preparation
// (which can fail with a proper error) from streaming (which happens after
// HTTP headers are sent).
func (r *Recorder) PrepareExport(ctx context.Context, cameraName string, from, to time.Time) (*ExportResult, error) {
	segments := r.segments.FindSegments(cameraName, from, to)
	if len(segments) == 0 {
		return nil, fmt.Errorf("no segments found for camera %q in range %s to %s", cameraName, from.Format(time.RFC3339), to.Format(time.RFC3339))
	}

	root, err := r.segments.openVolume()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errVolumeUnavailable, err)
	}
	defer root.Close()
	inputs, err := clipInputs(root, segments, from, to)
	if err != nil {
		return nil, err
	}
	r.removeStaleExports(root)
	if err := root.MkdirAll(".exports", 0o755); err != nil {
		return nil, fmt.Errorf("create export dir: %w", err)
	}
	tmpPath := filepath.Join(".exports", "export-"+rand.Text()+".mp4")
	tmpFile, err := root.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, fmt.Errorf("create temp file: %w", err)
	}
	// The returned reader keeps the file alive after unlink. Cleanup must
	// use this drive even if the configured mount changes during the export.
	defer func() {
		if err := root.Remove(tmpPath); err != nil {
			slog.Warn("remove temporary export", "error", err)
		}
	}()
	if ctx == nil {
		ctx = context.Background()
	}
	// Run trim/concat with a timeout to prevent hanging on corrupt segments.
	// Generous limit: 2 minutes per input segment.
	timeout := time.Duration(len(inputs)) * 2 * time.Minute
	workCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resultCh := make(chan error, 1)
	go func() {
		err := r.exportProcess(workCtx, tmpFile, inputs)
		if closeErr := tmpFile.Close(); err == nil {
			err = closeErr
		}
		resultCh <- err
	}()

	select {
	case err := <-resultCh:
		if err != nil {
			return nil, fmt.Errorf("process segments: %w", err)
		}
	case <-workCtx.Done():
		return nil, workCtx.Err()
	}

	f, err := root.Open(tmpPath)
	if err != nil {
		return nil, fmt.Errorf("open export result: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("stat export: %w", err)
	}
	if info.Size() == 0 {
		f.Close()
		return nil, fmt.Errorf("no video data in the requested range for camera %q", cameraName)
	}
	return &ExportResult{File: f}, nil
}

// TriggerRecompression starts a full recompression pass in the background.
// Returns an error if a pass is already running or tiered storage is disabled.
func (r *Recorder) TriggerRecompression(ctx context.Context) error {
	if !r.config.TieredStorage.Enabled {
		return fmt.Errorf("tiered storage is not enabled")
	}
	if r.recompressor.isRunning.Load() {
		return fmt.Errorf("recompression already running")
	}
	go r.recompressor.RunNow(ctx)
	return nil
}

// buildCameraRetention constructs a map from camera name to retain_days for
// cameras that have an explicit per-camera override set.
func buildCameraRetention(cams []config.CameraConfig) map[string]int {
	m := make(map[string]int, len(cams))
	for _, c := range cams {
		if c.RetainDays != nil && *c.RetainDays > 0 {
			m[c.Name] = *c.RetainDays
		}
	}
	return m
}

type VideoProgress struct {
	SessionStart time.Time
	media.SegmentInfo
}

// WrittenVideo snapshots the last flushed interval for each active recording
// without waiting behind disk operations. Open files have projected end times
// in the index, which must not be used to infer how far video has advanced.
func (r *Recorder) WrittenVideo() map[string]VideoProgress {
	out := make(map[string]VideoProgress)
	if r == nil || r.segments == nil {
		return out
	}
	sr := r.segments
	sr.mu.Lock()
	defer sr.mu.Unlock()
	for name, session := range sr.sessions {
		if !session.stopped {
			out[name] = VideoProgress{SessionStart: session.started}
		}
	}
	for _, c := range sr.consumers {
		if v, ok := c.WrittenVideo(); ok {
			entry := out[c.Camera()]
			if v.EndTime.Before(entry.SessionStart) {
				continue
			}
			entry.SegmentInfo = v
			out[c.Camera()] = entry
		}
	}
	return out
}

func (r *Recorder) Continuous(name string) bool {
	return r != nil && r.config.Continuous && r.cameraURLs[name] != ""
}

// AudioErrors reports cameras whose recording audio is unavailable.
func (r *Recorder) AudioErrors() map[string]string {
	if r.segments == nil {
		return map[string]string{}
	}
	return r.segments.AudioErrors()
}
