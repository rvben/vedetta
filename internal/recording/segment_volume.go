package recording

import (
	"crypto/rand"
	"errors"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/storage"
)

var errVolumeUnavailable = errors.New("media volume unavailable")

const volumeKey = "recording.volume"
const markerPrefix = ".vedetta-volume-"

// parseVolumeState splits a stored volume state into the marker filename and
// what still has to happen before the volume is paired. A fresh volume pairs
// with the first directory that opens. A pending one also has to hold a file
// the index knows.
func parseVolumeState(state string) (marker string, fresh, pending bool, err error) {
	marker, fresh = strings.CutPrefix(state, "fresh:")
	if !fresh {
		marker, pending = strings.CutPrefix(state, "pending:")
	}
	if !strings.HasPrefix(marker, markerPrefix) || filepath.Base(marker) != marker {
		return "", false, false, errors.New("invalid volume marker")
	}
	return marker, fresh, pending, nil
}

// newVolumeState names a marker for a volume that has none. known tells
// whether the index refers to files on that volume.
func newVolumeState(known bool) string {
	state := "fresh:"
	if known {
		state = "pending:"
	}
	return state + markerPrefix + rand.Text()
}

// recordingVolumeState returns the stored state of the recording volume and
// creates it on first use. It reads only the index, so the answer does not
// depend on a disk that fails or blocks, and it has to run before this process
// adds anything to the index.
func recordingVolumeState(dir string, db *storage.DB) (string, error) {
	state, found, err := db.GetKV(volumeKey)
	if err != nil || found {
		return state, err
	}
	known, err := indexHasMedia(dir, db)
	if err != nil {
		return "", err
	}
	state = newVolumeState(known)
	return state, db.SetKV(volumeKey, state)
}

// indexHasMedia reports whether the index holds a recording, or an event file
// or crop under dir.
func indexHasMedia(dir string, db *storage.DB) (bool, error) {
	samples, err := db.RecordingVolumeSamples(0)
	if err != nil || len(samples) > 0 {
		return len(samples) > 0, err
	}
	for refs, err := range db.EventMediaBatches() {
		if err != nil {
			return false, err
		}
		for _, ref := range refs {
			for _, path := range []string{ref.ClipPath, ref.SnapshotPath} {
				if _, local := recordingRelative(dir, path); local {
					return true, nil
				}
			}
		}
	}
	// A live track can have a saved crop without ever creating an event.
	paths, err := db.RecognitionCropPaths()
	if err != nil {
		return false, err
	}
	for _, path := range paths {
		if _, local := recordingRelative(dir, path); local {
			return true, nil
		}
	}
	return false, nil
}

// A mount point can be an ordinary writable directory during startup.
// Pair a unique filename on the recording volume with the index. Never
// recreate a known marker when the disk is unavailable.
func recordingMarker(dir string, db *storage.DB) (string, error) {
	state, err := recordingVolumeState(dir, db)
	if err != nil {
		return "", err
	}
	marker, fresh, pending, err := parseVolumeState(state)
	if err != nil {
		return "", err
	}
	if !fresh && !pending {
		return marker, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", fmt.Errorf("expected marker %q: %w", marker, err)
	}
	defer root.Close()
	// A pending marker can also be restored by an operator who has
	// verified a replacement disk or after a crash during initial pairing.
	if info, err := root.Lstat(marker); errors.Is(err, os.ErrNotExist) {
		if pending {
			matched, err := matchesIndex(root, db)
			if err != nil {
				return "", err
			}
			if !matched {
				return "", fmt.Errorf("no indexed recording or event media matches this volume, expected marker %q", marker)
			}
		}
		if err := createVolumeMarker(root, marker); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	} else if !info.Mode().IsRegular() {
		return "", errors.New("recording volume marker must be a regular file")
	}
	if err := db.SetKV(volumeKey, marker); err != nil {
		return "", err
	}
	return marker, nil
}

// matchesIndex looks for a file the index knows. Event media only counts when
// no recording is indexed.
func matchesIndex(root *os.Root, db *storage.DB) (bool, error) {
	samples, err := db.RecordingVolumeSamples(0)
	if err != nil {
		return false, err
	}
	if len(samples) == 0 {
		return matchesEventMedia(root, db)
	}
	for len(samples) > 0 {
		if containsRecording(root, samples) {
			return true, nil
		}
		samples, err = db.RecordingVolumeSamples(samples[len(samples)-1].ID)
		if err != nil {
			return false, err
		}
	}
	return false, nil
}

// Event clips and snapshots can outlive every continuous recording.
// Require a readable example of the media indexed on this drive, ignoring
// local reserves and availability flags, which can reflect an earlier outage.
func matchesEventMedia(root *os.Root, db *storage.DB) (bool, error) {
	hasEventMedia := false
	for refs, err := range db.EventMediaBatches() {
		if err != nil {
			return false, err
		}
		for _, ref := range refs {
			if rel, local := recordingRelative(root.Name(), ref.ClipPath); local {
				hasEventMedia = true
				if duration, err := probeSegment(root, rel); err == nil && duration > 0 {
					return true, nil
				}
			}
			if rel, local := recordingRelative(root.Name(), ref.SnapshotPath); local {
				hasEventMedia = true
				if readableJPEG(root, rel) {
					return true, nil
				}
			}
		}
	}
	if hasEventMedia {
		return false, nil
	}

	// A crop is evidence only if no event media is indexed.
	paths, err := db.RecognitionCropPaths()
	if err != nil {
		return false, err
	}
	for _, path := range paths {
		if rel, local := recordingRelative(root.Name(), path); local && readableJPEG(root, rel) {
			return true, nil
		}
	}
	return false, nil
}

func readableJPEG(root *os.Root, path string) bool {
	file, err := root.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	_, err = jpeg.DecodeConfig(file)
	return err == nil
}

func createVolumeMarker(root *os.Root, marker string) error {
	f, err := root.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	parent, err := root.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func containsRecording(root *os.Root, samples []storage.SegmentRecord) bool {
	for _, sample := range samples {
		rel, err := filepath.Rel(root.Name(), sample.Path)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		info, err := root.Lstat(rel)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			continue
		}
		if info.Size() == sample.SizeBytes {
			return true
		}
		// An interrupted writer may leave playable fragments behind its
		// initial zero-byte registration.
		if sample.SizeBytes == 0 {
			if duration, err := probeSegment(root, rel); err == nil && duration > 0 {
				return true
			}
		}
	}
	return false
}

func probeSegment(root *os.Root, rel string) (time.Duration, error) {
	file, err := root.Open(rel)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	return media.ProbeDurationReader(file)
}

// A legacy index can start before its volume is mounted. Retry pairing on
// demand without holding the recording session lock during disk I/O.
func (sr *SegmentRecorder) volumeMarker() (string, error) {
	sr.volumeMu.Lock()
	defer sr.volumeMu.Unlock()
	if sr.marker == "" {
		marker, err := recordingMarker(sr.baseDir, sr.db)
		if err != nil {
			return "", err
		}
		sr.marker = marker
	}
	return sr.marker, nil
}

// openVolume opens the recording drive, or returns an error that WaitForDrive
// understands when the drive does not answer in time.
func (sr *SegmentRecorder) openVolume() (*os.Root, error) {
	return sr.drive.open(sr.openVolumeBlocking)
}

// openVolumeBlocking waits for as long as the drive takes. Open and verify the
// same directory handle used for the file operation: a remount between the two
// cannot redirect a removal to a different disk.
func (sr *SegmentRecorder) openVolumeBlocking() (*os.Root, error) {
	marker, err := sr.volumeMarker()
	if err != nil {
		return nil, err
	}
	return openMarkedRoot(sr.baseDir, marker)
}

func openMarkedRoot(dir, marker string) (*os.Root, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open volume %q with marker %q: %w", dir, marker, err)
	}
	info, err := root.Lstat(marker)
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("verify volume at %q: %w", dir, err)
	}
	if !info.Mode().IsRegular() {
		root.Close()
		return nil, fmt.Errorf("invalid volume marker %q at %q", marker, dir)
	}
	return root, nil
}

func (sr *SegmentRecorder) prepareSegmentDir(dir string) error {
	rel, err := filepath.Rel(sr.baseDir, dir)
	if err != nil {
		return err
	}
	root, err := sr.drive.open(func() (*os.Root, error) {
		root, err := sr.openVolumeBlocking()
		if err != nil {
			return nil, err
		}
		if err := root.MkdirAll(rel, 0o755); err != nil {
			root.Close()
			return nil, err
		}
		return root, nil
	})
	if err != nil {
		return err
	}
	root.Close()
	return nil
}

// segmentFile returns the file an index entry stands for, relative to root, or
// "" without one. An entry from a former recording.path is looked for where the
// scan at startup would relocate it. Files at the former path are left alone.
func (sr *SegmentRecorder) segmentFile(root *os.Root, seg storage.SegmentRecord) (string, error) {
	rel, local := recordingRelative(sr.baseDir, seg.Path)
	if !local {
		rel = filepath.Join(seg.Camera, "segments", filepath.Base(seg.Path))
		if !filepath.IsLocal(rel) {
			return "", nil
		}
	}
	info, err := root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil || local {
		return rel, err
	}
	if !info.Mode().IsRegular() || info.Size() != seg.SizeBytes {
		return "", nil
	}
	indexed, err := sr.db.GetSegmentByPath(filepath.Join(sr.baseDir, rel))
	if err != nil {
		return "", err
	}
	if indexed != nil {
		return "", nil // The file has an entry of its own.
	}
	return rel, nil
}

// hasSegmentFile reports whether removeSegmentFile has a file to delete.
func (sr *SegmentRecorder) hasSegmentFile(seg storage.SegmentRecord) (bool, error) {
	root, err := sr.openVolume()
	if err != nil {
		return false, fmt.Errorf("%w: %w", errVolumeUnavailable, err)
	}
	defer root.Close()
	rel, err := sr.segmentFile(root, seg)
	return err == nil && rel != "", err
}

// removeSegmentFile deletes the file an index entry stands for. removed reports
// whether a file went.
func (sr *SegmentRecorder) removeSegmentFile(seg storage.SegmentRecord) (removed bool, err error) {
	root, err := sr.openVolume()
	if err != nil {
		return false, fmt.Errorf("%w: %w", errVolumeUnavailable, err)
	}
	defer root.Close()
	rel, err := sr.segmentFile(root, seg)
	if err != nil || rel == "" {
		return false, err
	}
	err = root.Remove(rel)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Directory listings can predate a newly opened segment. Confirm absence
// on the verified disk and delete only the row observed by the caller.
func (sr *SegmentRecorder) reconcileSegment(root *os.Root, seg storage.SegmentRecord) (bool, error) {
	rel, err := filepath.Rel(sr.baseDir, seg.Path)
	if err != nil {
		return false, err
	}
	info, err := root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return false, sr.db.DeleteSegmentByID(seg.ID)
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("segment %q is not a regular file", seg.Path)
	}
	return true, nil
}

// Stored media paths can be relative even when the recorder root is absolute.
func recordingRelative(base, path string) (string, bool) {
	if path == "" {
		return "", false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(base, abs)
	return rel, err == nil && filepath.IsLocal(rel)
}

// Snapshot paths may be outside the recording tree. Only files within
// that tree depend on its marker, including when a mount is absent.
func (sr *SegmentRecorder) mediaStat(root *os.Root, path string) (os.FileInfo, error) {
	rel, local := recordingRelative(sr.baseDir, path)
	if !local {
		return os.Stat(path)
	}
	if root == nil {
		return nil, errVolumeUnavailable
	}
	return root.Stat(rel)
}

// OpenSegment opens only indexed paths inside the paired recording tree.
// A stale row can still point to the old mount after a drive move.
func (r *Recorder) OpenSegment(path string) (*os.File, error) {
	rel, ok := recordingRelative(r.segments.baseDir, path)
	if !ok {
		return nil, os.ErrNotExist
	}
	root, err := r.segments.openVolume()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", os.ErrNotExist, err)
	}
	defer root.Close()
	return root.Open(rel)
}

// OpenEventMedia opens a download on the same drive that supplied the
// marker. A separately stored snapshot does not need the recording drive.
func (r *Recorder) OpenEventMedia(path string) (*os.File, error) {
	root, name, err := r.eventMediaPath(path, false)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return os.Open(name)
	}
	defer root.Close()
	return root.Open(name)
}

// RemoveCrop deletes a known object's image after its database row is gone.
func (r *Recorder) RemoveCrop(path string) error {
	root, name, err := r.eventMediaPath(path, false)
	if err != nil {
		return err
	}
	remove := os.Remove
	if root != nil {
		defer root.Close()
		remove = root.Remove
	}
	if err := remove(name); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// A file inside a paired tree must be accessed through its verified handle.
// Only writes can initialize a new snapshot directory.
func (r *Recorder) eventMediaPath(path string, create bool) (*os.Root, string, error) {
	if v, name := r.snapshotDrive(path); v != nil {
		root, err := r.openSnapshotDrive(v, create)
		if err != nil {
			return nil, "", fmt.Errorf("%w: %w", errVolumeUnavailable, err)
		}
		if root == nil {
			return nil, "", os.ErrNotExist
		}
		return root, name, nil
	}
	rel, local := recordingRelative(r.segments.baseDir, path)
	if !local {
		if r.snapshotIndexErr != nil {
			return nil, "", errVolumeUnavailable
		}
		return nil, path, nil
	}
	root, err := r.segments.openVolume()
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", errVolumeUnavailable, err)
	}
	return root, rel, nil
}

// EventMediaFilter checks each drive once per page. It returns a filter for
// response copies and reports recording playback availability independently.
func (r *Recorder) EventMediaFilter() (func(*camera.Event), bool) {
	root, err := r.segments.openVolume()
	recordingsOnline := err == nil
	var offlineDir string
	if root != nil {
		if nested, local := recordingRelative(root.Name(), r.snapshotPath); local {
			if info, err := root.Stat(nested); err != nil || !info.IsDir() {
				offlineDir = filepath.Join(root.Name(), nested)
			}
		}
		root.Close()
	} else {
		offlineDir = r.segments.baseDir
	}
	roots, _ := r.snapshotRoots()
	roots.close()
	if recordingsOnline && offlineDir == "" && len(roots) == 0 && r.snapshotIndexErr == nil {
		return nil, true
	}
	return func(ev *camera.Event) {
		if offlineDir != "" {
			if _, local := recordingRelative(offlineDir, ev.ClipPath); local {
				ev.ClipAvailable = false
			}
			if _, local := recordingRelative(offlineDir, ev.SnapshotPath); local {
				ev.SnapshotAvailable = false
			}
		}
		if v, _ := r.snapshotDrive(ev.SnapshotPath); r.snapshotIndexErr != nil || (v != nil && roots[v] == nil) {
			ev.SnapshotAvailable = false
		}
	}, recordingsOnline
}
