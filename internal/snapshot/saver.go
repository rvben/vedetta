package snapshot

import (
	"errors"
	"fmt"
	"image"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
)

// Saver writes event snapshots to a primary location and transparently falls
// back to a local-disk reserve directory when the primary volume fills up or fails.
// Construct with NewSaver; the zero value is not valid.
type Saver struct {
	primaryRoot  string
	fallbackRoot string
	quality      int

	// writeFunc is the underlying writer. Replaced in tests to simulate errors.
	writeFunc func(img *image.RGBA, path string, quality int) error
}

// NewSaver returns a Saver that writes to primaryRoot and falls back to
// fallbackRoot on storage errors.
func NewSaver(primaryRoot, fallbackRoot string, quality int) *Saver {
	return &Saver{
		primaryRoot:  primaryRoot,
		fallbackRoot: fallbackRoot,
		quality:      quality,
		writeFunc:    SaveSnapshot,
	}
}

// DefaultFallbackRoot returns the default fallback directory:
// ~/.vedetta/snapshots-fallback/ when the home directory is resolvable,
// otherwise $TMPDIR/vedetta-snapshots-fallback/.
func DefaultFallbackRoot() string {
	home, err := os.UserHomeDir()
	if err != nil {
		slog.Warn("cannot determine home directory for snapshot fallback; using temp dir",
			"error", err)
		return filepath.Join(os.TempDir(), "vedetta-snapshots-fallback")
	}
	return filepath.Join(home, ".vedetta", "snapshots-fallback")
}

// Save writes img to primaryPath. If the write fails because the primary
// volume is full or unavailable, it remaps the relative sub-path to fallbackRoot
// and retries there. The actual path written is returned so callers can
// persist the correct location.
func (s *Saver) Save(img *image.RGBA, primaryPath string) (string, error) {
	return s.finishSave(img, primaryPath, s.writeFunc(img, primaryPath, s.quality))
}

// SaveAt keeps the primary write on the recorder's verified drive.
func (s *Saver) SaveAt(root *os.Root, img *image.RGBA, primaryPath string) (string, error) {
	abs, err := filepath.Abs(primaryPath)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root.Name(), abs)
	if err != nil {
		return "", err
	}
	return s.finishSave(img, primaryPath, SaveSnapshotAt(root, img, rel, s.quality))
}

func (s *Saver) finishSave(img *image.RGBA, primaryPath string, err error) (string, error) {
	if err == nil {
		return primaryPath, nil
	}
	if !errors.Is(err, syscall.ENOSPC) && !errors.Is(err, syscall.EIO) &&
		!errors.Is(err, syscall.EROFS) && !errors.Is(err, syscall.ENODEV) && !errors.Is(err, syscall.ENXIO) {
		return "", err
	}
	slog.Warn("saving snapshot to local reserve", "primary", primaryPath, "error", err)
	path, fbErr := s.SaveFallback(img, primaryPath)
	if fbErr != nil {
		return "", fmt.Errorf("primary failed (%w), fallback also failed: %v", err, fbErr)
	}
	return path, nil
}

// SaveFallback writes directly to the local reserve when the primary
// drive is unavailable. It never creates the primary directory.
func (s *Saver) SaveFallback(img *image.RGBA, primaryPath string) (string, error) {
	if s.fallbackRoot == "" {
		return "", errors.New("no snapshot fallback directory")
	}
	path := s.fallbackPath(primaryPath)
	if err := s.writeFunc(img, path, s.quality); err != nil {
		return "", err
	}
	return path, nil
}

// fallbackPath computes the destination under fallbackRoot by mirroring the
// relative portion of primaryPath beneath primaryRoot. If primaryPath is not
// under primaryRoot (defensive), just the base name is used.
func (s *Saver) fallbackPath(primaryPath string) string {
	root, rootErr := filepath.Abs(s.primaryRoot)
	path, pathErr := filepath.Abs(primaryPath)
	rel, err := filepath.Rel(root, path)
	if rootErr != nil || pathErr != nil || err != nil || !filepath.IsLocal(rel) {
		rel = filepath.Base(primaryPath)
	}
	return filepath.Join(s.fallbackRoot, rel)
}
