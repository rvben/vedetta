package recording

import (
	"errors"
	"os"
	"path/filepath"
)

// Pin the primary before cleanup can remove empty directories. The nil
// key represents the primary inside the recording tree. An absent root
// is different from an expired file on a drive we could verify.
func (roots snapshotRoots) pinNested(recordings *os.Root, path string) (string, error) {
	if recordings == nil {
		return "", nil
	}
	nested, local := recordingRelative(recordings.Name(), path)
	if !local {
		return "", nil
	}
	root, err := recordings.OpenRoot(nested)
	roots[nil] = root
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return nested, err
}

// A scan borrows the verified drives and owns its camera directory handles.
type mediaScan struct {
	recorder   *Recorder
	recordings *os.Root
	snapshots  snapshotRoots
	nested     string
	dirs       map[mediaDirectory]*os.Root
}

type mediaDirectory struct {
	drive *os.Root
	name  string
}

func (s *mediaScan) close() {
	for _, root := range s.dirs {
		if root != nil {
			root.Close()
		}
	}
	clear(s.dirs)
}

func (s *mediaScan) stat(path string) (os.FileInfo, error) {
	drive, name, err := s.recorder.indexedMediaPath(s.recordings, s.snapshots, path)
	if err != nil {
		return nil, err
	}
	if drive == nil {
		return os.Stat(name)
	}
	if drive != s.recordings || s.nested == "" {
		return s.statFile(drive, name)
	}
	rel, err := filepath.Rel(s.nested, name)
	if err != nil || !filepath.IsLocal(rel) {
		return s.statFile(drive, name)
	}
	primary := s.snapshots[nil]
	if primary == nil {
		return nil, errVolumeUnavailable
	}
	info, err := s.statFile(primary, rel)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return info, err
	}
	// A link may reach a sibling inside the recording tree. Only trust
	// that wider lookup if the path still names our pinned directory.
	info, err = drive.Stat(name)
	pinned, pinErr := primary.Stat(".")
	current, statErr := drive.Stat(s.nested)
	if pinErr != nil || statErr != nil || !os.SameFile(pinned, current) {
		return nil, errVolumeUnavailable
	}
	return info, err
}

func (s *mediaScan) statFile(drive *os.Root, name string) (os.FileInfo, error) {
	dir, file := filepath.Split(name)
	if dir == "" {
		return drive.Stat(name)
	}
	key := mediaDirectory{drive, dir}
	root, known := s.dirs[key]
	if !known {
		// Interleaved cameras share a small set of clip and snapshot
		// directories. Bound open handles even for years of dated clips.
		const maxDirs = 16
		if s.dirs == nil {
			s.dirs = make(map[mediaDirectory]*os.Root)
		} else if len(s.dirs) >= maxDirs {
			s.close()
		}
		var err error
		root, err = drive.OpenRoot(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			// A searchable directory can allow stat without read access.
			return drive.Stat(name)
		}
		s.dirs[key] = root
	}
	if root == nil {
		return nil, os.ErrNotExist
	}
	info, err := root.Lstat(file)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return drive.Stat(name)
	}
	return info, err
}
