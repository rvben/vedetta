package recording

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/storage"
)

// ErrStorageBusy is returned when segmentOpMu cannot be acquired
// via TryLock. The HTTP layer maps this to 409 + Retry-After: 5.
var ErrStorageBusy = errors.New("storage operation in progress")

// ErrOpenSegmentProtected is returned when a delete request explicitly
// targets a currently-open segment. The HTTP layer maps this to 422
// with the protected paths in the body.
type ErrOpenSegmentProtected struct {
	Paths []string
}

func (e *ErrOpenSegmentProtected) Error() string {
	return "request targets currently-open segment(s)"
}

// FilesystemStats describes one storage root.
type FilesystemStats struct {
	UsedBytes      int64  `json:"used_bytes"`
	SegmentBytes   int64  `json:"segment_bytes,omitempty"`
	ClipBytes      int64  `json:"clip_bytes,omitempty"`
	DiskAvailable  *int64 `json:"disk_available"`
	Root           string `json:"root"`
	SameFilesystem bool   `json:"same_filesystem_as_recording,omitempty"`
}

// CameraBreakdown is one row of the per-camera table.
type CameraBreakdown struct {
	Name                string     `json:"name"`
	SegmentBytes        int64      `json:"segment_bytes"`
	ClipBytes           int64      `json:"clip_bytes"`
	OldestSegment       *time.Time `json:"oldest_segment,omitempty"`
	Last7dBytes         int64      `json:"last_7d_bytes"`
	PerDay              []DayBytes `json:"per_day"`
	EffectiveRetainDays int        `json:"effective_retain_days"`
}

// DayBytes is one bar of the 30-day chart.
type DayBytes struct {
	Date  string `json:"date"` // YYYY-MM-DD, UTC
	Bytes int64  `json:"bytes"`
}

// StorageBreakdown is the response shape of GET /api/storage.
type StorageBreakdown struct {
	Recording       FilesystemStats    `json:"recording"`
	Snapshots       FilesystemStats    `json:"snapshots"`
	RecordingPaused bool               `json:"recording_paused"`
	Recompression   RecompressionStats `json:"recompression"`
	Projection      *StorageProjection `json:"projection"`
	Cameras         []CameraBreakdown  `json:"cameras"`
}

// DeleteTarget enumerates the four valid delete shapes.
type DeleteTarget string

const (
	DeleteSegments  DeleteTarget = "segments"
	DeleteClips     DeleteTarget = "clips"
	DeleteAll       DeleteTarget = "all"
	DeleteFreeBytes DeleteTarget = "free_bytes"
)

// DeleteRequest is the input to Recorder.DeleteStorage.
type DeleteRequest struct {
	Target          DeleteTarget `json:"target"`
	Camera          string       `json:"camera,omitempty"`
	OlderThanDays   int          `json:"older_than_days,omitempty"`
	From            string       `json:"from,omitempty"` // YYYY-MM-DD
	To              string       `json:"to,omitempty"`   // YYYY-MM-DD
	FreeBytesTarget int64        `json:"free_bytes_target,omitempty"`
	DryRun          bool         `json:"-"` // populated from query string
}

// DeleteResult is the response shape of POST /api/storage/delete.
type DeleteResult struct {
	Segments  int      `json:"segments"`
	Clips     int      `json:"clips"`
	Snapshots int      `json:"snapshots"`
	Bytes     int64    `json:"bytes"`
	Cameras   []string `json:"cameras"`
}

// MarshalScope serializes a DeleteRequest into the JSON shape stored
// in storage_audit.scope_json.
func (req DeleteRequest) MarshalScope() string {
	b, _ := json.Marshal(req)
	return string(b)
}

// A failed refresh replaces both caches together. Reads in flight keep
// their old cache, so a late result cannot repopulate the new one.
type storageCache struct {
	pageMu       sync.Mutex
	page         *StorageBreakdown
	pageAt       time.Time
	snapshotDirs map[*snapshotVolume]os.FileInfo

	clipMu  sync.Mutex
	clips   map[string]int64
	clipsAt time.Time
}

const (
	breakdownTTL = 30 * time.Second
	clipBytesTTL = time.Minute
)

// StorageBreakdown returns the cached per-camera storage figures used
// by GET /api/storage. The cache expires after 30s, at UTC midnight,
// or when a snapshot directory disappears, returns or changes identity.
func (r *Recorder) StorageBreakdown() (*StorageBreakdown, error) {
	cache := r.storageCache.Load()
	root, disk, err := r.storageVolume()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	snapshots, err := r.snapshotRoots()
	defer snapshots.close()
	if err != nil {
		r.storageCache.Store(&storageCache{})
		return nil, fmt.Errorf("snapshot volume: %w", err)
	}

	cache.pageMu.Lock()
	defer cache.pageMu.Unlock()
	// Use the same handle for identity, free space and the file scan.
	// Otherwise a disconnect during the index read can look like expiry.
	nested, local := recordingRelative(root.Name(), r.snapshotPath)
	if local {
		primary, err := root.OpenRoot(nested)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			cache.page = nil
			return nil, fmt.Errorf("snapshot directory: %w", err)
		}
		// The nil key represents the primary inside the recording tree.
		// snapshots.close releases it with the other pinned directories.
		snapshots[nil] = primary
	}
	dirs, err := snapshots.identities()
	if err != nil {
		cache.page = nil
		return nil, fmt.Errorf("snapshot directories: %w", err)
	}
	if !maps.EqualFunc(cache.snapshotDirs, dirs, os.SameFile) {
		// Invalidate before measuring. A failed scan followed by a
		// reconnect must not resurrect the pre-disconnect total.
		cache.page = nil
	}
	now := time.Now()
	today := now.UTC().Truncate(24 * time.Hour)
	if v := cache.page; v != nil && now.Sub(cache.pageAt) < breakdownTTL && cache.pageAt.UTC().Truncate(24*time.Hour).Equal(today) {
		// The recorder refreshes these independently of the page cache.
		fresh := *v
		fresh.Recompression = r.recompressionStats()
		fresh.Projection = r.StorageStats().Projection
		return &fresh, nil
	}

	out := &StorageBreakdown{
		Recording: FilesystemStats{Root: r.config.Path},
		Snapshots: FilesystemStats{Root: r.snapshotPath},
	}
	out.Recording.DiskAvailable = new(int64(disk.Bavail) * int64(disk.Bsize))
	if primary := snapshots[r.external]; primary != nil {
		snap, err := filesystem(primary)
		if err != nil {
			return nil, fmt.Errorf("snapshot volume: %w", err)
		}
		out.Snapshots.DiskAvailable = new(int64(snap.Bavail) * int64(snap.Bsize))
		out.Snapshots.SameFilesystem = disk.Fsid == snap.Fsid
	}

	cameras := r.cameraNames()
	clips, err := cache.clipBytesByCamera(root, cameras)
	if err != nil {
		return nil, err
	}
	openByCamera := make(map[string]string)
	for _, s := range r.segments.CurrentSegmentPaths() {
		openByCamera[s.Camera] = s.Path
	}

	for _, cam := range cameras {
		cb, err := r.cameraBreakdown(root, cam, openByCamera[cam], today)
		if err != nil {
			return nil, fmt.Errorf("storage breakdown for %q: %w", cam, err)
		}
		cb.ClipBytes = clips[cam]
		if cb.SegmentBytes > math.MaxInt64-cb.ClipBytes || cb.SegmentBytes+cb.ClipBytes > math.MaxInt64-out.Recording.UsedBytes {
			return nil, errors.New("recording usage overflow")
		}
		out.Cameras = append(out.Cameras, cb)
		out.Recording.SegmentBytes += cb.SegmentBytes
		out.Recording.ClipBytes += cb.ClipBytes
		out.Recording.UsedBytes += cb.SegmentBytes + cb.ClipBytes
	}
	snapshotBytes, err := r.totalSnapshotBytes(root, snapshots)
	if err != nil {
		return nil, fmt.Errorf("snapshot usage: %w", err)
	}
	// Links that cross the nested directory use the wider recording
	// root. Reject the result if that path no longer names our handle.
	if pinned := dirs[nil]; pinned != nil {
		current, err := root.Stat(nested)
		if err != nil || !os.SameFile(pinned, current) {
			return nil, fmt.Errorf("snapshot directory changed during scan: %w", errVolumeUnavailable)
		}
	}
	out.Snapshots.UsedBytes = snapshotBytes
	out.RecordingPaused = r.recordingPaused()
	out.Recompression = r.recompressionStats()
	out.Projection = r.StorageStats().Projection

	cache.page, cache.pageAt, cache.snapshotDirs = out, now, dirs
	return out, nil
}

// A former drive or reserve may be absent without affecting the page
// unless a snapshot uses it. Track only the directories that are present.
func (roots snapshotRoots) identities() (map[*snapshotVolume]os.FileInfo, error) {
	dirs := make(map[*snapshotVolume]os.FileInfo, len(roots))
	for v, drive := range roots {
		if drive == nil {
			continue
		}
		info, err := drive.Stat(".")
		if err != nil {
			return nil, err
		}
		dirs[v] = info
	}
	return dirs, nil
}

func (r *Recorder) cameraNames() []string {
	names := make([]string, 0, len(r.cameraURLs))
	for name := range r.cameraURLs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (r *Recorder) effectiveRetainDays(cam string) int {
	if v, ok := r.cameraRetention[cam]; ok {
		return v
	}
	return r.config.RetainDays
}

func (r *Recorder) recordingPaused() bool {
	if r.segments == nil {
		return false
	}
	return r.segments.AnyPaused()
}

// cameraBreakdown computes one row, including a stat of the currently
// open segment (if any) so the live segment isn't reported as 0 bytes.
func (r *Recorder) cameraBreakdown(root *os.Root, camera, openPath string, today time.Time) (CameraBreakdown, error) {
	cb := CameraBreakdown{
		Name:                camera,
		EffectiveRetainDays: r.effectiveRetainDays(camera),
	}
	usage, err := r.db.CameraSegmentUsage(camera, openPath, time.Unix(0, 0), time.Now().AddDate(100, 0, 0))
	if err != nil {
		return CameraBreakdown{}, fmt.Errorf("read segments: %w", err)
	}
	cb.SegmentBytes = usage.Bytes
	cb.OldestSegment = usage.Oldest
	if openPath != "" && !usage.OpenFinalized {
		size, err := r.mediaSize(root, nil, openPath)
		if err != nil {
			return CameraBreakdown{}, fmt.Errorf("active segment: %w", err)
		}
		if size > math.MaxInt64-cb.SegmentBytes {
			return CameraBreakdown{}, errors.New("active segment size overflows camera usage")
		}
		cb.SegmentBytes += size
	}
	const historyDays = 30
	first := today.AddDate(0, 0, 1-historyDays)
	rows, err := r.db.PerDayCameraSegmentBytes(camera, first, today.AddDate(0, 0, 1))
	if err != nil {
		return CameraBreakdown{}, fmt.Errorf("read daily usage: %w", err)
	}
	// Keep gaps on the calendar so the last seven bars always span one week.
	cb.PerDay = make([]DayBytes, historyDays)
	for i := range cb.PerDay {
		date := first.AddDate(0, 0, i).Format(time.DateOnly)
		cb.PerDay[i].Date = date
		if len(rows) > 0 && rows[0].Date == date {
			cb.PerDay[i].Bytes = rows[0].Bytes
			rows = rows[1:]
		}
	}
	if len(rows) > 0 {
		return CameraBreakdown{}, fmt.Errorf("unexpected daily recording date %q", rows[0].Date)
	}
	for _, d := range cb.PerDay[historyDays-7:] {
		cb.Last7dBytes += d.Bytes
	}
	return cb, nil
}

// Share the directory scan between the background refresh and the page.
// Publish the map only after every camera has been measured.
func (c *storageCache) clipBytesByCamera(root *os.Root, cameras []string) (map[string]int64, error) {
	c.clipMu.Lock()
	defer c.clipMu.Unlock()
	if c.clips != nil && time.Since(c.clipsAt) < clipBytesTTL {
		return c.clips, nil
	}
	out := make(map[string]int64, len(cameras))
	for _, cam := range cameras {
		n, err := clipDirectoryBytes(root, cam)
		if err != nil {
			return nil, fmt.Errorf("measure clips for %q: %w", cam, err)
		}
		out[cam] = n
	}
	c.clips, c.clipsAt = out, time.Now()
	return out, nil
}

func clipDirectoryBytes(root *os.Root, cam string) (int64, error) {
	dir := filepath.Join(cam, "clips")
	// WalkDir follows a symlink at its starting path. Never count an
	// alias of the segments directory or another camera's clips.
	info, err := root.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil // The first clip creates this directory.
	}
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, fmt.Errorf("%s is not a directory", dir)
	}
	var sum int64
	err = fs.WalkDir(root.FS(), filepath.ToSlash(dir), func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		sum += fi.Size()
		return nil
	})
	return sum, err
}

func (r *Recorder) totalSnapshotBytes(root *os.Root, snapshots snapshotRoots) (int64, error) {
	paths, err := r.db.AllSnapshotPaths()
	if err != nil {
		return 0, err
	}
	var primaryPath string
	if r.snapshotPath != "" && r.external == nil {
		primaryPath, err = filepath.Abs(r.snapshotPath)
		if err != nil {
			return 0, err
		}
	}
	// Several events can reference one file. Sorting also lets the scan
	// reuse one directory handle at a time, regardless of library size.
	slices.Sort(paths)
	var scan snapshotScan
	defer scan.close()
	var sum int64
	for _, p := range slices.Compact(paths) {
		drive, name, err := r.indexedMediaPath(root, snapshots, p)
		if err != nil {
			return 0, err
		}
		if primaryPath != "" {
			if rel, local := recordingRelative(primaryPath, p); local {
				if snapshots[nil] == nil {
					return 0, fmt.Errorf("indexed snapshot directory %q is unavailable", primaryPath)
				}
				drive, name = snapshots[nil], rel
			}
		}
		info, err := scan.stat(drive, name)
		if err != nil && !errors.Is(err, os.ErrNotExist) && drive != nil && drive == snapshots[nil] {
			// A link may reach a sibling inside the recording tree.
			info, err = r.eventMediaStat(root, snapshots, p)
		}
		// Expired snapshot references can outlive their files.
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if !info.Mode().IsRegular() {
			return 0, fmt.Errorf("%s is not a regular file", p)
		}
		sum += info.Size()
	}
	return sum, nil
}

type snapshotScan struct {
	drive *os.Root
	dir   string
	root  *os.Root
}

func (s *snapshotScan) close() {
	if s.root != nil {
		s.root.Close()
		s.root = nil
	}
}

func (s *snapshotScan) stat(drive *os.Root, name string) (os.FileInfo, error) {
	if drive == nil {
		return os.Stat(name)
	}
	dir, file := filepath.Split(name)
	if dir == "" {
		return drive.Stat(name)
	}
	if s.drive != drive || s.dir != dir {
		s.close()
		s.drive, s.dir = drive, dir
		root, err := drive.OpenRoot(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			// A searchable directory can allow stat without read access.
			s.drive = nil
			return drive.Stat(name)
		}
		s.root = root
	}
	if s.root == nil {
		return nil, os.ErrNotExist
	}
	info, err := s.root.Lstat(file)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return drive.Stat(name)
	}
	return info, err
}

func (r *Recorder) mediaSize(root *os.Root, snapshots snapshotRoots, path string) (int64, error) {
	info, err := r.eventMediaStat(root, snapshots, path)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("%s is not a regular file", path)
	}
	return info.Size(), nil
}

// Verify the volume before reusing either cache. An empty mount point
// can report the free space of an entirely different filesystem.
func (r *Recorder) storageVolume() (*os.Root, syscall.Statfs_t, error) {
	root, err := r.segments.openVolume()
	if err == nil {
		var disk syscall.Statfs_t
		disk, err = filesystem(root)
		if err == nil {
			return root, disk, nil
		}
		root.Close()
	}
	r.storageCache.Store(&storageCache{})
	return nil, syscall.Statfs_t{}, fmt.Errorf("measure recording volume: %w", err)
}

func filesystem(root *os.Root) (syscall.Statfs_t, error) {
	var disk syscall.Statfs_t
	dir, err := root.Open(".")
	if err != nil {
		return disk, err
	}
	defer dir.Close()
	err = syscall.Fstatfs(int(dir.Fd()), &disk)
	return disk, err
}

// DeleteStorage implements POST /api/storage/delete. It validates the
// request, acquires segmentOpMu via TryLock (returns ErrStorageBusy on
// failure), excludes any currently-open segment by path equality
// (returns ErrOpenSegmentProtected if the request explicitly targets
// one), and removes files + DB rows in the same order as RemoveSegment
// (FS first, then DB).
func (r *Recorder) DeleteStorage(req DeleteRequest) (*DeleteResult, error) {
	if err := validateDeleteRequest(req); err != nil {
		return nil, err
	}
	if !req.DryRun {
		if !r.segmentOpMu.TryLock() {
			return nil, ErrStorageBusy
		}
		defer r.segmentOpMu.Unlock()
	}

	var openPaths map[string]struct{}
	if r.segments != nil {
		openPaths = pathSet(r.segments.CurrentSegmentPaths())
	} else {
		openPaths = map[string]struct{}{}
	}

	switch req.Target {
	case DeleteSegments:
		return r.deleteSegmentsScoped(req, openPaths)
	case DeleteClips, DeleteAll:
		return r.deleteEventMedia(req, openPaths)
	case DeleteFreeBytes:
		return r.deleteFreeBytes(req, openPaths)
	}
	return nil, fmt.Errorf("recording: unreachable target %q", req.Target)
}

func validateDeleteRequest(req DeleteRequest) error {
	switch req.Target {
	case DeleteSegments, DeleteAll:
		if req.Camera == "" {
			return fmt.Errorf("camera required for target=%q", req.Target)
		}
		if !hasWindow(req) {
			return fmt.Errorf("window required for target=%q", req.Target)
		}
	case DeleteClips:
		if req.Camera == "" {
			return fmt.Errorf("camera required for target=clips")
		}
	case DeleteFreeBytes:
		if req.FreeBytesTarget <= 0 {
			return fmt.Errorf("free_bytes_target must be > 0")
		}
		if req.Camera != "" || hasWindow(req) {
			return fmt.Errorf("free_bytes target accepts no camera or window")
		}
	default:
		return fmt.Errorf("invalid target %q", req.Target)
	}
	hasOTD := req.OlderThanDays > 0
	hasRange := req.From != "" && req.To != ""
	if hasOTD && hasRange {
		return fmt.Errorf("set either older_than_days or from/to, not both")
	}
	if (req.From != "") != (req.To != "") {
		return fmt.Errorf("set both from and to or neither")
	}
	return nil
}

func hasWindow(req DeleteRequest) bool {
	return req.OlderThanDays > 0 || (req.From != "" && req.To != "")
}

func pathSet(segs []CurrentSegment) map[string]struct{} {
	m := make(map[string]struct{}, len(segs))
	for _, s := range segs {
		m[s.Path] = struct{}{}
	}
	return m
}

func (r *Recorder) deleteSegmentsScoped(req DeleteRequest, openPaths map[string]struct{}) (*DeleteResult, error) {
	from, to, err := resolveWindow(req)
	if err != nil {
		return nil, err
	}
	segs, err := r.db.SegmentsByCameraInRange(req.Camera, from, to)
	if err != nil {
		return nil, err
	}
	res := &DeleteResult{Cameras: []string{req.Camera}}
	var protected []string
	for _, s := range segs {
		if _, isOpen := openPaths[s.Path]; isOpen {
			protected = append(protected, s.Path)
			continue
		}
		if req.DryRun {
			res.Segments++
			res.Bytes += s.SizeBytes
			continue
		}
		if err := r.segments.removeSegmentFile(s.Path); err != nil {
			if errors.Is(err, errVolumeUnavailable) {
				return res, err
			}
			continue
		}
		if err := r.db.DeleteSegmentByID(s.ID); err == nil {
			res.Segments++
			res.Bytes += s.SizeBytes
		}
	}
	if len(protected) > 0 && !req.DryRun {
		return nil, &ErrOpenSegmentProtected{Paths: protected}
	}
	return res, nil
}

func resolveWindow(req DeleteRequest) (from, to time.Time, err error) {
	if req.OlderThanDays > 0 {
		to = time.Now().UTC().AddDate(0, 0, -req.OlderThanDays)
		from = time.Unix(0, 0)
		return from, to, nil
	}
	fromDay, err := time.Parse("2006-01-02", req.From)
	if err != nil {
		return from, to, fmt.Errorf("invalid from: %w", err)
	}
	toDay, err := time.Parse("2006-01-02", req.To)
	if err != nil {
		return from, to, fmt.Errorf("invalid to: %w", err)
	}
	if toDay.Before(fromDay) {
		return from, to, fmt.Errorf("to must be >= from")
	}
	return fromDay.UTC(), toDay.AddDate(0, 0, 1).UTC(), nil
}

// clipRefClearer is the subset of *storage.DB used to drop database references
// to clip and snapshot files once they are deleted from disk. *storage.DB
// satisfies it.
type clipRefClearer interface {
	ClearEventClip(eventID string) error
	UpdateEventSnapshotPath(eventID, snapshotPath string) error
	UpdateEventSnapshotAvailability(eventID string, available bool) error
}

// clearClipRef removes the DB reference to a deleted clip file, zeroing the
// clip path, availability, size, and recompression state in one write.
func clearClipRef(db clipRefClearer, eventID string) error {
	return db.ClearEventClip(eventID)
}

// clearSnapshotRef removes the DB reference to a deleted snapshot file.
func clearSnapshotRef(db clipRefClearer, eventID string) error {
	return errors.Join(
		db.UpdateEventSnapshotPath(eventID, ""),
		db.UpdateEventSnapshotAvailability(eventID, false),
	)
}

func (r *Recorder) deleteEventMedia(req DeleteRequest, openPaths map[string]struct{}) (*DeleteResult, error) {
	events, err := r.fetchEventsForDelete(req)
	if err != nil {
		return nil, err
	}
	res := &DeleteResult{Cameras: []string{req.Camera}}
	root, err := r.segments.openVolume()
	if err != nil {
		return res, fmt.Errorf("%w: %w", errVolumeUnavailable, err)
	}
	defer root.Close()
	// Verify every drive in this selection before removing segments or clips.
	if r.snapshotIndexErr != nil {
		return res, r.snapshotIndexErr
	}
	snapshots := make(snapshotRoots)
	defer snapshots.close()
	for _, ev := range events {
		if v, _ := r.snapshotDrive(ev.SnapshotPath); v != nil && snapshots[v] == nil {
			snapshots[v], err = r.openSnapshotDrive(v, false)
			if err != nil {
				return res, fmt.Errorf("%w: %w", errVolumeUnavailable, err)
			}
			if snapshots[v] == nil {
				return res, errVolumeUnavailable
			}
		}
	}
	if req.Target == DeleteAll {
		res, err = r.deleteSegmentsScoped(req, openPaths)
		if err != nil {
			return res, err
		}
	}
	var refErrs []error
	for _, ev := range events {
		if ev.ClipPath != "" {
			size, err := deleteEventFile(root, ev.ClipPath, req.DryRun)
			if err != nil {
				return res, errors.Join(err, errors.Join(refErrs...))
			}
			if !req.DryRun {
				if err := clearClipRef(r.db, ev.ID); err != nil {
					refErrs = append(refErrs, fmt.Errorf("event %s clip ref: %w", ev.ID, err))
				}
			}
			res.Clips++
			res.Bytes += size
		}
		if ev.SnapshotPath != "" {
			drive := root
			if v, _ := r.snapshotDrive(ev.SnapshotPath); v != nil {
				drive = snapshots[v]
			}
			size, err := deleteEventFile(drive, ev.SnapshotPath, req.DryRun)
			if err != nil {
				return res, errors.Join(err, errors.Join(refErrs...))
			}
			if !req.DryRun {
				if err := clearSnapshotRef(r.db, ev.ID); err != nil {
					refErrs = append(refErrs, fmt.Errorf("event %s snapshot ref: %w", ev.ID, err))
				}
			}
			res.Snapshots++
			res.Bytes += size
		}
	}
	if len(refErrs) > 0 {
		// The files are gone but their DB rows still reference them: surface
		// the inconsistency rather than reporting a clean success.
		joined := errors.Join(refErrs...)
		slog.Error("deleted media files but failed to clear DB references",
			"camera", req.Camera, "error", joined)
		return res, fmt.Errorf("clearing DB references for deleted media: %w", joined)
	}
	return res, nil
}

// fetchEventsForDelete returns the events matching the delete request's
// camera and optional time window. When no window is specified, all events
// for the camera are returned.
func (r *Recorder) fetchEventsForDelete(req DeleteRequest) ([]camera.Event, error) {
	if req.OlderThanDays == 0 && req.From == "" && req.To == "" {
		return r.db.ClipsByCamera(req.Camera)
	}
	from, to, err := resolveWindow(req)
	if err != nil {
		return nil, err
	}
	if req.OlderThanDays > 0 {
		return r.db.ClipsByCameraOlderThan(req.Camera, to)
	}
	return r.db.ClipsByCameraInRange(req.Camera, from, to)
}

// A missing file is an orphan only on a verified drive. Snapshot files
// can also live in a separate primary or fallback directory.
func deleteEventFile(root *os.Root, path string, dryRun bool) (int64, error) {
	stat, remove := os.Lstat, os.Remove
	if rel, ok := recordingRelative(root.Name(), path); ok {
		stat, remove, path = root.Lstat, root.Remove, rel
	}
	info, err := stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !dryRun {
		if err := remove(path); err != nil {
			return 0, err
		}
	}
	return info.Size(), nil
}

func (r *Recorder) deleteFreeBytes(req DeleteRequest, openPaths map[string]struct{}) (*DeleteResult, error) {
	segs, err := r.db.OldestSegmentsUntilBytes(req.FreeBytesTarget)
	if err != nil {
		return nil, err
	}
	res := &DeleteResult{}
	cameras := make(map[string]struct{})
	for _, s := range segs {
		if _, isOpen := openPaths[s.Path]; isOpen {
			continue
		}
		if req.DryRun {
			res.Segments++
			res.Bytes += s.SizeBytes
			cameras[s.Camera] = struct{}{}
			continue
		}
		if err := r.segments.removeSegmentFile(s.Path); err != nil {
			if errors.Is(err, errVolumeUnavailable) {
				return res, err
			}
			continue
		}
		if err := r.db.DeleteSegmentByID(s.ID); err == nil {
			res.Segments++
			res.Bytes += s.SizeBytes
			cameras[s.Camera] = struct{}{}
		}
	}
	for c := range cameras {
		res.Cameras = append(res.Cameras, c)
	}
	sort.Strings(res.Cameras)
	return res, nil
}

// TryRunCleanupAsync starts a background retention pass. Returns
// ErrStorageBusy if segmentOpMu cannot be acquired. The spawned
// goroutine owns the lock for the duration of the run.
func (r *Recorder) TryRunCleanupAsync() error {
	if !r.segmentOpMu.TryLock() {
		return ErrStorageBusy
	}
	go func() {
		defer r.segmentOpMu.Unlock()
		r.runCleanupLocked()
	}()
	return nil
}

// RecordStorageAudit writes one audit row after a successful manual
// delete. Errors are returned but the caller usually only logs them.
func (r *Recorder) RecordStorageAudit(actor, scopeJSON string, bytes int64, files int) error {
	return r.db.InsertStorageAudit(storage.StorageAuditEntry{
		Timestamp: time.Now().UTC(),
		Actor:     actor,
		ScopeJSON: scopeJSON,
		Bytes:     bytes,
		Files:     files,
	})
}

// StorageAudit returns the most recent N audit rows for GET /api/storage/audit.
func (r *Recorder) StorageAudit(limit int) ([]storage.StorageAuditEntry, error) {
	return r.db.StorageAudit(limit)
}
