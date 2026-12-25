package recording

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/rvben/vedetta/internal/storage"
)

// A primary snapshot directory outside recording.path has its own identity.
// First use can be lazy, but the event row already contains the intended
// filename by the time the saver runs. Check the index for older media at
// startup.
type snapshotVolume struct {
	dir    string
	drive  driveGate
	mu     sync.Mutex
	marker string
}

func newSnapshotVolume(dir string) *snapshotVolume {
	return &snapshotVolume{dir: dir, drive: driveGate{path: dir}}
}

// initSnapshotVolume lists the snapshot drives from the configuration and the
// index, without touching a disk.
func (r *Recorder) initSnapshotVolume() {
	dirs, err := r.db.SnapshotDirectories()
	if err != nil {
		r.snapshotIndexErr = err
		slog.Error("cannot read snapshot drive identities", "error", err)
		return
	}
	dir, err := filepath.Abs(r.snapshotPath)
	if err != nil {
		r.snapshotIndexErr = err
		return
	}
	if _, local := recordingRelative(r.segments.baseDir, dir); !local && r.snapshotPath != "" {
		r.external = newSnapshotVolume(dir)
		r.snapshotDrives = append(r.snapshotDrives, r.external)
	}
	for _, path := range dirs {
		if r.external == nil || path != dir {
			r.snapshotDrives = append(r.snapshotDrives, newSnapshotVolume(path))
		}
	}
	if r.snapshotFallbackPath != "" {
		if path, err := filepath.Abs(r.snapshotFallbackPath); err == nil {
			r.reserve = newSnapshotVolume(path)
			r.snapshotDrives = append(r.snapshotDrives, r.reserve)
		}
	}
	if r.external != nil {
		if _, err := r.snapshotVolumeState(r.external); err != nil {
			slog.Error("cannot read snapshot drive identity", "path", dir, "error", err)
		}
	}
}

// The most specific paired directory owns a snapshot. Older directories
// remain readable only with their original marker.
func (r *Recorder) snapshotDrive(path string) (*snapshotVolume, string) {
	if len(r.snapshotDrives) == 0 {
		return nil, ""
	}
	if _, local := recordingRelative(r.segments.baseDir, path); local {
		return nil, ""
	}
	var drive *snapshotVolume
	var name string
	for _, v := range r.snapshotDrives {
		if rel, ok := recordingRelative(v.dir, path); ok && (drive == nil || len(v.dir) > len(drive.dir)) {
			drive, name = v, rel
		}
	}
	return drive, name
}

type snapshotRoots map[*snapshotVolume]*os.Root

func (roots snapshotRoots) close() {
	for _, root := range roots {
		if root != nil {
			root.Close()
		}
	}
}

// Pin the handles for a whole scan. A missing former drive affects only
// references on that drive.
func (r *Recorder) snapshotRoots() (snapshotRoots, error) {
	roots := make(snapshotRoots)
	primary, err := r.openSnapshotDrive(r.external, false)
	if r.external != nil {
		roots[r.external] = primary
	}
	for _, v := range r.snapshotDrives {
		if v != r.external {
			roots[v], _ = r.openSnapshotDrive(v, false)
		}
	}
	return roots, err
}

// A new snapshot directory stays absent until the first write. A missing
// marker on a paired directory is a drive error, never a missing JPEG.
func (r *Recorder) openSnapshotDrive(v *snapshotVolume, create bool) (*os.Root, error) {
	if r.snapshotIndexErr != nil {
		return nil, r.snapshotIndexErr
	}
	if v == nil {
		return nil, nil
	}
	if v == r.reserve {
		if !r.independentReserve() {
			return nil, errVolumeUnavailable
		}
		return v.drive.open(func() (*os.Root, error) { return os.OpenRoot(v.dir) })
	}
	return v.drive.open(func() (*os.Root, error) {
		marker, err := r.snapshotMarker(v, create)
		if err != nil || marker == "" {
			return nil, err
		}
		return openMarkedRoot(v.dir, marker)
	})
}

// snapshotMarker returns the marker of a paired drive. It is empty for a new
// directory that nothing has created yet.
func (r *Recorder) snapshotMarker(v *snapshotVolume, create bool) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.marker == "" {
		if err := r.pairSnapshots(v, create); err != nil {
			return "", fmt.Errorf("pair snapshots at %q: %w", v.dir, err)
		}
	}
	return v.marker, nil
}

func (r *Recorder) eventMediaStat(recordings *os.Root, snapshots snapshotRoots, path string) (os.FileInfo, error) {
	root, name, err := r.indexedMediaPath(recordings, snapshots, path)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return os.Stat(name)
	}
	return root.Stat(name)
}

// Resolve a path against the handles pinned for this scan. A nil root
// without an error means the path is outside the managed directories.
func (r *Recorder) indexedMediaPath(recordings *os.Root, snapshots snapshotRoots, path string) (*os.Root, string, error) {
	if v, rel := r.snapshotDrive(path); v != nil {
		if snapshots[v] == nil {
			return nil, "", errVolumeUnavailable
		}
		return snapshots[v], rel, nil
	}
	if r.snapshotIndexErr != nil {
		return nil, "", errVolumeUnavailable
	}
	if rel, local := recordingRelative(r.segments.baseDir, path); local {
		if recordings == nil {
			return nil, "", errVolumeUnavailable
		}
		return recordings, rel, nil
	}
	return nil, path, nil
}

// snapshotVolumeState returns the stored state of a snapshot drive and creates
// it on first use. It reads only the index. A fresh index may initialize an
// empty directory even if the first asynchronous save was interrupted. A legacy
// index always needs proof, including after retention has expired its last
// sample.
func (r *Recorder) snapshotVolumeState(v *snapshotVolume) (string, error) {
	key := storage.SnapshotVolumeKey + v.dir
	state, found, err := r.db.GetKV(key)
	if err != nil || found {
		return state, err
	}
	samples, err := r.snapshotSamples(v)
	if err != nil {
		return "", err
	}
	state = newVolumeState(len(samples) > 0)
	return state, r.db.SetKV(key, state)
}

func (r *Recorder) pairSnapshots(v *snapshotVolume, create bool) error {
	state, err := r.snapshotVolumeState(v)
	if err != nil {
		return err
	}
	marker, fresh, pending, err := parseVolumeState(state)
	if err != nil {
		return err
	}
	if !fresh && !pending {
		v.marker = marker
		return nil
	}
	if fresh && create {
		if err := os.MkdirAll(v.dir, 0755); err != nil {
			return err
		}
	}
	root, err := os.OpenRoot(v.dir)
	if fresh && !create && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("expected marker %q: %w", marker, err)
	}
	defer root.Close()
	if info, err := root.Lstat(marker); errors.Is(err, os.ErrNotExist) {
		// During an upgrade every event page can retry pairing. Only read
		// the index again if this directory might contain a matching JPEG.
		var samples []string
		if pending && !emptySnapshotRoot(root) {
			samples, err = r.snapshotSamples(v)
			if err != nil {
				return err
			}
		}
		matched := fresh
		for _, sample := range samples {
			if readableJPEG(root, sample) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("no indexed snapshot matches this volume, expected marker %q", marker)
		}
		if err := createVolumeMarker(root, marker); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return errors.New("snapshot marker must be a regular file")
	}
	if err := r.db.SetKV(storage.SnapshotVolumeKey+v.dir, marker); err != nil {
		return err
	}
	v.marker = marker
	return nil
}

// A directory may allow access by name without allowing a listing.
// Only a definite EOF rules out a match.
func emptySnapshotRoot(root *os.Root) bool {
	dir, err := root.Open(".")
	if err != nil {
		return false
	}
	defer dir.Close()
	_, err = dir.Readdirnames(1)
	return err == io.EOF
}

// An independent reserve or recording directory cannot prove the identity
// of the primary. Use crops only if no primary event snapshots are indexed.
func (r *Recorder) snapshotSamples(target *snapshotVolume) ([]string, error) {
	var samples []string
	for _, paths := range []func() ([]string, error){r.db.AllSnapshotPaths, r.db.RecognitionCropPaths} {
		rows, err := paths()
		if err != nil {
			return nil, err
		}
		for _, p := range rows {
			if v, rel := r.snapshotDrive(p); v == target {
				samples = append(samples, rel)
			}
		}
		if len(samples) > 0 {
			break
		}
	}
	return samples, nil
}

// OpenSnapshotDirectory pins the verified primary directory for face backfill.
func (r *Recorder) OpenSnapshotDirectory() (*os.Root, error) {
	root, name, err := r.eventMediaPath(r.snapshotPath, false)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return nil, errVolumeUnavailable
	}
	defer root.Close()
	return root.OpenRoot(name)
}

// A reserve that overlaps either managed tree can write back into the
// unmounted directory when the saver mirrors the camera subdirectory.
func (r *Recorder) independentReserve() bool {
	if r.reserve == nil || r.snapshotIndexErr != nil {
		return false
	}
	dir := r.reserve.dir
	real, err := resolveSnapshotDir(dir)
	if err != nil {
		return false
	}
	overlaps := func(base string) bool {
		if overlappingPaths(dir, base) {
			return true
		}
		resolved, err := filepath.EvalSymlinks(base)
		return err == nil && overlappingPaths(real, resolved)
	}
	if overlaps(r.segments.baseDir) {
		return false
	}
	for _, v := range r.snapshotDrives {
		if v != r.reserve && overlaps(v.dir) {
			return false
		}
	}
	return true
}

// Resolve the existing ancestors even when the first reserve write still
// has to create the directory itself.
func resolveSnapshotDir(dir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if !errors.Is(err, os.ErrNotExist) || filepath.Dir(dir) == dir {
		return resolved, err
	}
	parent, err := resolveSnapshotDir(filepath.Dir(dir))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(dir)), nil
}

func overlappingPaths(a, b string) bool {
	_, left := recordingRelative(a, b)
	_, right := recordingRelative(b, a)
	return left || right
}
