package recording

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/rtsp"
	"github.com/rvben/vedetta/internal/safepath"
	"github.com/rvben/vedetta/internal/storage"
)

// Segment represents a recorded video file covering a time range.
type Segment struct {
	Path      string
	Camera    string
	StartTime time.Time
	EndTime   time.Time
}

// SegmentRecorder continuously records RTSP streams into fixed-length segments
// using the native Go media pipeline (no ffmpeg).
type SegmentRecorder struct {
	config    config.RecordingConfig
	baseDir   string
	volumeMu  sync.Mutex
	marker    string
	waiting   int // sessions waiting for the recording directory, guarded by mu
	db        *storage.DB
	hub       *rtsp.Hub
	disk      *media.DiskSpace
	playback  media.HLSCache
	wg        sync.WaitGroup
	mu        sync.Mutex
	consumers []*media.RecordingConsumer
	// reattachInterval overrides rtsp.ReattachInterval. Zero means the
	// production interval; only tests set it.
	reattachInterval time.Duration
	// volumeOpenTimeout overrides the constant of that name. Zero means the
	// production value; only tests set it.
	volumeOpenTimeout time.Duration
	sessions          map[string]*recordingSession
}

// recordingSession is the single recording of one camera. Overlapping callers
// (two events on the same camera, or an event during continuous recording) each
// hold a lease on the same session instead of starting a second recorder: two
// recorders on one camera derive the same second-resolution filename, truncate
// each other's file, and collapse into one DB row. The session runs until the
// last lease is released, so a second event extends recording rather than
// restarting it. Every field is guarded by SegmentRecorder.mu.
type recordingSession struct {
	started time.Time
	cancel  context.CancelFunc
	closed  chan struct{} // closed when the last lease is released
	done    chan struct{} // closed when the record loop has exited
	refs    int
	stopped bool
}

func NewSegmentRecorder(cfg config.RecordingConfig, db *storage.DB, hub *rtsp.Hub) *SegmentRecorder {
	baseDir := cfg.Path
	if abs, err := filepath.Abs(baseDir); err == nil {
		baseDir = abs
	}
	disk := media.NewDiskSpace(baseDir)
	disk.SetThreshold(uint64(cfg.MinDiskFreeBytes()), db.GetLargestSegmentSizeSince)
	marker, err := recordingMarker(baseDir, db)
	if err != nil {
		slog.Warn("cannot identify recording root, preserving missing segment entries", "path", baseDir, "error", err)
	}
	return &SegmentRecorder{
		config:   cfg,
		baseDir:  baseDir,
		marker:   marker,
		db:       db,
		hub:      hub,
		disk:     disk,
		sessions: make(map[string]*recordingSession),
	}
}

// StartRecording begins continuous segment recording for a camera
// by creating a RecordingConsumer that receives RTP packets from the Hub.
// Calling it again for a camera that is already recording takes an additional
// lease on the running session: recording then continues until every caller's
// context has ended, and no second writer is attached to the same camera.
func (sr *SegmentRecorder) StartRecording(ctx context.Context, cameraName, rtspURL string) {
	segDir, err := safepath.Join(sr.baseDir, cameraName, "segments")
	if err != nil {
		// Invalid path is a permanent config error, not a transient I/O
		// condition: nothing to retry.
		slog.Error("invalid segment directory", "camera", cameraName, "error", err)
		return
	}

	sr.mu.Lock()
	if sr.sessions == nil {
		sr.sessions = make(map[string]*recordingSession)
	}
	if sess, ok := sr.sessions[cameraName]; ok && !sess.stopped {
		sess.refs++
		// refs is read here rather than in the log call: releaseLease can
		// decrement it the moment the mutex is dropped, and a logging argument
		// is an ordinary read that races with that decrement whether or not the
		// level is enabled.
		holders := sess.refs
		sr.mu.Unlock()
		slog.Debug("recording session extended", "camera", cameraName, "holders", holders)
		go sr.holdLease(ctx, sess)
		return
	}

	// A session that is already stopping cannot be revived (its record loop is
	// finalizing the current file), so the new one waits for it to finish
	// rather than briefly running two writers on the same camera.
	prev := sr.sessions[cameraName]

	// The session outlives any single caller, so it must not inherit one
	// caller's cancellation; leases end it instead.
	sessCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	sess := &recordingSession{
		started: time.Now(),
		cancel:  cancel,
		closed:  make(chan struct{}),
		done:    make(chan struct{}),
		refs:    1,
	}
	sr.sessions[cameraName] = sess
	sr.wg.Add(1)
	sr.mu.Unlock()

	go func() {
		defer sr.wg.Done()
		defer close(sess.done)
		defer func() {
			sr.mu.Lock()
			if cur, ok := sr.sessions[cameraName]; ok && cur == sess {
				delete(sr.sessions, cameraName)
			}
			sr.mu.Unlock()
		}()
		if prev != nil {
			select {
			case <-prev.done:
			case <-sessCtx.Done():
				return
			}
		}
		sr.recordLoop(sessCtx, cameraName, rtspURL, segDir)
	}()

	go sr.holdLease(ctx, sess)
}

// holdLease releases the caller's lease on the session once the caller's
// context ends (or the session has already stopped for another reason).
func (sr *SegmentRecorder) holdLease(ctx context.Context, sess *recordingSession) {
	select {
	case <-ctx.Done():
	case <-sess.closed:
	}
	sr.releaseLease(sess)
}

// releaseLease drops one lease and stops the session when the last one goes.
func (sr *SegmentRecorder) releaseLease(sess *recordingSession) {
	sr.mu.Lock()
	if sess.refs > 0 {
		sess.refs--
	}
	stop := sess.refs == 0 && !sess.stopped
	if stop {
		sess.stopped = true
	}
	sr.mu.Unlock()
	if stop {
		close(sess.closed)
		sess.cancel()
	}
}

// StopRecording stops recording for a single camera, regardless of how many
// callers still hold a lease on it.
func (sr *SegmentRecorder) StopRecording(cameraName string) {
	sr.mu.Lock()
	sess, ok := sr.sessions[cameraName]
	stop := ok && !sess.stopped
	if stop {
		sess.stopped = true
		sess.refs = 0
	}
	sr.mu.Unlock()
	if stop {
		close(sess.closed)
		sess.cancel()
	}
}

// Wait blocks until all recording goroutines have finished and finalized their segments.
func (sr *SegmentRecorder) Wait() {
	sr.wg.Wait()
}

// DiskAvailable returns the bytes available on the recording filesystem.
func (sr *SegmentRecorder) DiskAvailable() uint64 {
	if sr.disk == nil {
		return 0
	}
	return sr.disk.Available()
}

// Disk exposes the underlying DiskSpace monitor for callers that need to
// read the dynamic MinRequired threshold (e.g. retention emergency path).
func (sr *SegmentRecorder) Disk() *media.DiskSpace {
	return sr.disk
}

// AnyPaused includes cameras waiting for the recording volume before attachment.
func (sr *SegmentRecorder) AnyPaused() bool {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	if sr.waiting > 0 {
		return true
	}
	for _, c := range sr.consumers {
		if c.Paused() {
			return true
		}
	}
	return false
}

// AnyNextFileBlocked reports whether a camera records past the end of its
// segment because the volume does not open the next file. That recording is not
// paused, but it ends with the open file.
func (sr *SegmentRecorder) AnyNextFileBlocked() bool {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	return slices.ContainsFunc(sr.consumers, (*media.RecordingConsumer).NextFileBlocked)
}

// CurrentSegment names an actively-recording segment file.
type CurrentSegment struct {
	Camera string
	Path   string
}

// CurrentSegmentPaths returns one CurrentSegment per consumer that
// currently has an open writer. Consumers with no open segment are
// omitted. Order is the consumer-registration order.
func (sr *SegmentRecorder) CurrentSegmentPaths() []CurrentSegment {
	sr.mu.Lock()
	consumers := make([]*media.RecordingConsumer, len(sr.consumers))
	copy(consumers, sr.consumers)
	sr.mu.Unlock()

	out := make([]CurrentSegment, 0, len(consumers))
	for _, c := range consumers {
		path := c.CurrentSegmentPath()
		if path == "" {
			continue
		}
		out = append(out, CurrentSegment{Camera: c.Camera(), Path: path})
	}
	return out
}

// volumeOpenTimeout is how long the first open of the recording volume may take
// before the camera counts as paused.
const volumeOpenTimeout = 5 * time.Second

// ensureSegmentDir creates segDir, retrying on failure until it succeeds or
// ctx is cancelled. Returns false only if cancelled before success. The camera
// counts as paused from the first failure, or once the first attempt outlasts
// volumeOpenTimeout: a disk can block an open indefinitely without failing it.
func (sr *SegmentRecorder) ensureSegmentDir(ctx context.Context, cameraName, segDir string) bool {
	const retryInterval = 5 * time.Second
	loggedFailure := false

	var waiting, finished bool // guarded by sr.mu
	markWaiting := func() (first bool) {
		sr.mu.Lock()
		defer sr.mu.Unlock()
		if waiting || finished {
			return false
		}
		waiting = true
		sr.waiting++
		return true
	}
	timeout := volumeOpenTimeout
	if sr.volumeOpenTimeout > 0 {
		timeout = sr.volumeOpenTimeout
	}
	stalled := time.AfterFunc(timeout, func() {
		if markWaiting() {
			slog.Error("recording paused, the recording volume does not answer",
				"camera", cameraName, "path", segDir, "waited", timeout)
		}
	})
	stopWaiting := func() {
		stalled.Stop()
		sr.mu.Lock()
		defer sr.mu.Unlock()
		if waiting && !finished {
			sr.waiting--
		}
		finished = true
	}
	defer stopWaiting()
	// A blocked open cannot be cancelled, so this function can outlive the
	// recording. A camera that was stopped is not paused.
	defer context.AfterFunc(ctx, stopWaiting)()

	for {
		if err := sr.prepareSegmentDir(segDir); err == nil {
			if loggedFailure {
				slog.Info("segment directory created, recording resuming", "camera", cameraName)
			}
			return true
		} else if !loggedFailure {
			markWaiting()
			slog.Error("recording paused, retrying segment directory",
				"camera", cameraName, "error", err)
			loggedFailure = true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(retryInterval):
		}
	}
}

func (sr *SegmentRecorder) recordLoop(ctx context.Context, cameraName, rtspURL, segDir string) {
	// Creating the segment directory can fail transiently when the recording
	// volume is briefly unavailable (just after a reboot or a USB stall).
	// Retry until it succeeds rather than abandoning the camera permanently -
	// the same self-healing philosophy as RTSP reconnect and the consumer's
	// disk-full pause/resume.
	if !sr.ensureSegmentDir(ctx, cameraName, segDir) {
		return // context cancelled before the volume came back
	}

	source := sr.hub.GetOrCreate(rtspURL)

	videoTrack, audioTrack := source.WaitForVideoTrack(ctx)
	if videoTrack == nil {
		return
	}
	slog.Info("starting native recording",
		"camera", cameraName,
		"video", videoTrack.Codec,
		"audio_available", audioTrack != nil,
	)

	segmentLen := sr.config.SegmentLength
	if segmentLen == 0 {
		segmentLen = 10 * time.Minute
	}

	db := sr.db
	build := func() (*media.RecordingConsumer, bool) {
		rc := media.NewRecordingConsumer(segDir, cameraName, segmentLen, source, sr.disk, func(info media.SegmentInfo) {
			rec := storage.SegmentRecord{
				Camera:    info.Camera,
				Path:      info.Path,
				StartTime: info.StartTime,
				EndTime:   info.EndTime,
				SizeBytes: info.SizeBytes,
			}
			if err := db.SaveSegment(rec); err != nil {
				slog.Error("failed to save segment to database", "path", info.Path, "error", err)
			}
		})
		if rc == nil {
			return nil, false
		}
		rc.SetPlaybackCache(&sr.playback)
		rc.SetSegmentDirectory(func() (*os.Root, error) {
			root, err := sr.openVolume()
			if err != nil {
				return nil, err
			}
			defer root.Close()
			return root.OpenRoot(filepath.Join(cameraName, "segments"))
		})
		// The row above is written as soon as the file is created, so the
		// consumer has to be able to retract it when it deletes that file again.
		rc.SetSegmentRemovedHook(func(path string) {
			if err := db.DeleteSegment(path); err != nil {
				slog.Error("failed to delete segment from database", "path", path, "error", err)
			}
		})
		return rc, true
	}

	consumer, ok := build()
	if !ok {
		slog.Error("could not create recording consumer", "camera", cameraName)
		return
	}

	sr.mu.Lock()
	sr.consumers = append(sr.consumers, consumer)
	sr.mu.Unlock()

	source.AddConsumer(consumer)
	// Deferred calls run in reverse order, so this pair detaches the consumer
	// from the fan-out first and only then closes it. Closing while still
	// registered leaves the source delivering packets into a consumer that is
	// tearing down. Both read the variable rather than the value bound when the
	// defer ran, because the consumer is replaced if the source detaches it.
	defer func() { consumer.Close() }()
	defer func() { source.RemoveConsumer(consumer) }()
	defer func() {
		sr.mu.Lock()
		for i, c := range sr.consumers {
			if c == consumer {
				sr.consumers = append(sr.consumers[:i], sr.consumers[i+1:]...)
				break
			}
		}
		sr.mu.Unlock()
	}()

	// The Hub handles reconnection, but not a consumer the Source itself
	// detached. RecordingConsumer.OnDisconnect finalizes the open segment on the
	// fan-out goroutine, which is the same MP4 muxing that dispatch needs a
	// recover for; a panic there detaches the recorder, and this camera then
	// records nothing at all until the process restarts.
	reattach := time.NewTicker(sr.reattachEvery())
	defer reattach.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-reattach.C:
			next, replaced := rtsp.ReattachIfDetached(source, consumer, build)
			if !replaced {
				continue
			}
			slog.Warn("recording consumer was detached, rebuilt it", "camera", cameraName)
			old := consumer
			consumer = next
			sr.replaceConsumer(old, next)
			old.Close()
		}
	}
}

// replaceConsumer swaps a detached consumer for its replacement in place, so
// the registration order the status endpoints report stays the order cameras
// started in.
func (sr *SegmentRecorder) replaceConsumer(old, next *media.RecordingConsumer) {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	for i, c := range sr.consumers {
		if c == old {
			sr.consumers[i] = next
			return
		}
	}
	sr.consumers = append(sr.consumers, next)
}

// reattachEvery is how often the recorder re-checks its consumers. Tests set
// reattachInterval so a case that has to survive a tick does not cost the
// production interval in wall time.
func (sr *SegmentRecorder) reattachEvery() time.Duration {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	if sr.reattachInterval > 0 {
		return sr.reattachInterval
	}
	return rtsp.ReattachInterval
}

// FindSegments returns segments for a camera that overlap the given time range.
func (sr *SegmentRecorder) FindSegments(cameraName string, from, to time.Time) []Segment {
	records, err := sr.db.QuerySegments(cameraName, from, to)
	if err != nil {
		slog.Error("failed to query segments from database", "camera", cameraName, "error", err)
		return nil
	}

	segments := make([]Segment, len(records))
	for i, r := range records {
		segments[i] = Segment{
			Path:      r.Path,
			Camera:    r.Camera,
			StartTime: r.StartTime,
			EndTime:   r.EndTime,
		}
	}
	return segments
}

// RemoveSegment deletes a segment file and removes it from the database.
// removed reports whether there was a file to delete.
func (sr *SegmentRecorder) RemoveSegment(seg storage.SegmentRecord) (removed bool, err error) {
	removed, err = sr.removeSegmentFile(seg)
	if err != nil {
		return removed, err
	}
	if err := sr.db.DeleteSegment(seg.Path); err != nil {
		return removed, fmt.Errorf("delete segment from database: %w", err)
	}
	return removed, nil
}

// AllSegments returns all segments for a given camera.
func (sr *SegmentRecorder) AllSegments(cameraName string) []Segment {
	records, err := sr.db.GetAllSegments(cameraName)
	if err != nil {
		slog.Error("failed to get all segments from database", "camera", cameraName, "error", err)
		return nil
	}

	segments := make([]Segment, len(records))
	for i, r := range records {
		segments[i] = Segment{
			Path:      r.Path,
			Camera:    r.Camera,
			StartTime: r.StartTime,
			EndTime:   r.EndTime,
		}
	}
	return segments
}

// ScanExistingSegments reconciles the filesystem with the database for a camera.
func (sr *SegmentRecorder) ScanExistingSegments(cameraName, segDir string) {
	slog.Info("scanning existing segments", "camera", cameraName, "dir", segDir)

	root, err := sr.openVolume()
	if err != nil {
		slog.Warn("skipping segment scan", "camera", cameraName, "error", err)
		return
	}
	defer root.Close()
	rel, err := filepath.Rel(sr.baseDir, segDir)
	if err != nil {
		slog.Error("invalid segment directory", "dir", segDir, "error", err)
		return
	}
	dir, err := root.Open(rel)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Error("failed to open segment directory", "dir", segDir, "error", err)
		}
		return
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		slog.Error("failed to read segment directory", "dir", segDir, "error", err)
		return
	}
	diskFiles := make(map[string]os.FileInfo)
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".remux.mp4") || strings.HasSuffix(name, ".mp4.tmp") {
			_ = root.Remove(filepath.Join(rel, name))
			continue
		}
		if entry.IsDir() || !strings.HasSuffix(name, ".mp4") {
			continue
		}
		fullPath := filepath.Join(segDir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		diskFiles[fullPath] = info
	}

	// Check DB records against disk: remove orphans
	dbRecords, err := sr.db.GetAllSegments(cameraName)
	if err != nil {
		slog.Error("failed to query segments from database", "camera", cameraName, "error", err)
		return
	}

	var interrupted []storage.SegmentRecord
	dbPaths := make(map[string]bool, len(dbRecords))
	for _, rec := range dbRecords {
		dbPaths[rec.Path] = true
		if rec.SizeBytes == 0 {
			path := filepath.Join(segDir, filepath.Base(rec.Path))
			if info, exists := diskFiles[path]; exists {
				dbPaths[path] = true
				if info.Mode().IsRegular() && info.Size() > 0 {
					interrupted = append(interrupted, rec)
				}
				continue
			}
		}
		if _, exists := diskFiles[rec.Path]; exists {
			continue
		}
		// Moving a marked directory preserves the camera layout. Reuse
		// the original row so cap enforcement counts the file only once.
		if filepath.Dir(rec.Path) != segDir {
			moved := filepath.Join(segDir, filepath.Base(rec.Path))
			if info, ok := diskFiles[moved]; ok && info.Size() == rec.SizeBytes {
				dbPaths[moved] = true
				if err := sr.db.RelocateSegment(rec.ID, moved); err != nil {
					slog.Error("failed to relocate segment", "path", moved, "error", err)
				}
			}
			continue
		}
		if _, err := sr.reconcileSegment(root, rec); err != nil {
			slog.Error("failed to verify segment", "path", rec.Path, "error", err)
		}
	}

	// Relocate finalized files first. A prior import of an interrupted
	// recording can itself have moved since the last scan.
	if len(interrupted) > 0 {
		// Read open paths after the rows so a writer that registered
		// during startup keeps its projected end until it closes.
		open := pathSet(sr.CurrentSegmentPaths())
		for _, reg := range interrupted {
			name := filepath.Base(reg.Path)
			path := filepath.Join(segDir, name)
			if _, writing := open[path]; writing {
				continue
			}
			if err := sr.recoverSegment(root, filepath.Join(rel, name), reg, path); err != nil {
				slog.Warn("cannot recover interrupted segment", "path", path, "error", err)
			}
		}
	}

	// Check disk files against DB: insert missing
	for path, info := range diskFiles {
		if dbPaths[path] {
			continue
		}

		duration, err := probeSegment(root, filepath.Join(rel, info.Name()))
		if err != nil {
			// A duration that cannot be read is not a duration of zero.
			// Importing it as zero writes StartTime == EndTime, which is
			// indistinguishable from a genuine zero-length segment: the row
			// then overlaps no query range, so the footage is silently
			// unreachable while still being counted. Leave the file alone and
			// skip the row.
			slog.Warn("skipping segment with unreadable duration",
				"camera", cameraName, "path", path, "error", err)
			continue
		}
		if duration <= 0 {
			// A readable file that holds no samples (a bare init segment left
			// by a create that never got a keyframe). A row for it would
			// describe an empty instant.
			slog.Warn("skipping segment with no media",
				"camera", cameraName, "path", path)
			continue
		}
		startTime := info.ModTime().Add(-duration)

		rec := storage.SegmentRecord{
			Camera:    cameraName,
			Path:      path,
			StartTime: startTime,
			EndTime:   info.ModTime(),
			SizeBytes: info.Size(),
		}

		slog.Info("importing segment from disk", "camera", cameraName, "path", path)
		if err := sr.db.SaveSegment(rec); err != nil {
			slog.Error("failed to import segment", "path", path, "error", err)
		}
	}
}

func (sr *SegmentRecorder) recoverSegment(root *os.Root, rel string, reg storage.SegmentRecord, path string) error {
	file, err := root.Open(rel)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	duration, err := media.RecordedVideoDuration(file, info.Size())
	if err != nil {
		return err
	}
	if reg.Path != path {
		imported, err := sr.db.GetSegmentByPath(path)
		if err != nil {
			return err
		}
		if imported != nil {
			if imported.Camera != reg.Camera || imported.ID <= reg.ID || imported.SizeBytes != info.Size() ||
				!matchesSegmentImport(file, info, reg, *imported, duration) {
				return fmt.Errorf("cannot confirm destination is a duplicate")
			}
			return sr.db.MergeInterruptedSegment(reg, *imported, duration)
		}
	}
	return sr.db.RecoverSegment(reg, path, info.Size(), duration)
}

func matchesSegmentImport(file *os.File, info os.FileInfo, reg, imported storage.SegmentRecord, duration time.Duration) bool {
	// A disk import derives both timestamps from the file's mtime.
	if imported.EndTime.Equal(info.ModTime()) {
		span := imported.EndTime.Sub(imported.StartTime)
		return span > 0 && (span == duration || media.MatchesLegacyImport(file, span))
	}
	// Recompression replaces the file but retains the imported interval.
	// Require the same duration, an end within the writer's window, and
	// no file modification since the worker committed its result.
	return imported.Recompressed && !info.ModTime().After(imported.RecompressedAt) &&
		duration > 0 && imported.EndTime.Sub(imported.StartTime) == duration &&
		!imported.EndTime.Before(reg.StartTime) && !imported.EndTime.After(reg.EndTime)
}

// AudioErrors reports current codec failures without waiting on recording I/O.
func (sr *SegmentRecorder) AudioErrors() map[string]string {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	errors := make(map[string]string)
	for _, c := range sr.consumers {
		if reason := c.AudioError(); reason != "" {
			errors[c.Camera()] = reason
		}
	}
	return errors
}
