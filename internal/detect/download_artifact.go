package detect

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/rvben/vedetta/internal/artifact"
)

const (
	maxModelBytes   = 64 << 20
	maxArchiveBytes = 128 << 20
)

// modelCacheDir returns the directory that downloaded models are kept in.
func modelCacheDir() string {
	if dir, err := os.UserCacheDir(); err == nil {
		return filepath.Join(dir, "vedetta")
	}
	return filepath.Join(os.TempDir(), "vedetta-cache")
}

func ensureCachedArtifact(spec artifact.Spec, destPath string) (string, error) {
	if err := artifact.VerifyFile(destPath, spec); err == nil {
		return destPath, nil
	} else if err != nil && !os.IsNotExist(err) {
		slog.Warn("cached artifact invalid, re-downloading", "path", destPath, "artifact", spec.Name, "error", err)
		_ = os.Remove(destPath)
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return "", fmt.Errorf("create cache dir: %w", err)
	}

	slog.Info("downloading artifact", "artifact", spec.Name, "url", spec.URL)
	data, err := artifact.Download(context.Background(), nil, spec)
	if err != nil {
		return "", err
	}
	if err := artifact.WriteAtomic(destPath, data, 0o644); err != nil {
		return "", fmt.Errorf("write %s: %w", spec.Name, err)
	}
	slog.Info("artifact cached", "artifact", spec.Name, "path", destPath, "size", len(data))
	return destPath, nil
}
