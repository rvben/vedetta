package detect

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/rvben/vedetta/internal/artifact"
)

const (
	pinnedModelsURL = "https://github.com/rvben/vedetta/releases/download/v0.0.1-models/"

	// YuNet by Shiqi Yu, MIT license, as published in the OpenCV Zoo:
	// https://huggingface.co/opencv/face_detection_yunet
	yunetFileName = "face_detection_yunet_2023mar.onnx"
	yunetSHA256   = "8f2383e4dd3cfbb4553ea8718107fc0423210dc964f9f4280604804ed2552fa4"

	// Intel's model from the Open Model Zoo, Apache License 2.0, converted to
	// ONNX by `make face-model`.
	faceEmbedderFileName = "face-reidentification-retail-0095.onnx"
	faceEmbedderSHA256   = "cc5df95cc3f0e60e79dfde8d92d8887d4a0582deb6057211d27950faf7ea251a"

	// OSNet x0.25 with the weights its authors trained on ImageNet, MIT
	// license: https://github.com/KaiyangZhou/deep-person-reid
	osnetFileName = "osnet_x0_25.onnx"
	osnetSHA256   = "871732ac7f75d951ab0ed1cc3ecdf5ecc9d83eaea58a88117c5dc1d1b5105e5b"
)

// pinnedModels are the models that are downloaded when a feature needs them, by
// file name.
var pinnedModels = map[string]artifact.Spec{
	yunetFileName:        pinnedModel(yunetFileName, yunetSHA256),
	faceEmbedderFileName: pinnedModel(faceEmbedderFileName, faceEmbedderSHA256),
	osnetFileName:        pinnedModel(osnetFileName, osnetSHA256),
}

func pinnedModel(fileName, sha256 string) artifact.Spec {
	return artifact.Spec{Name: fileName, URL: pinnedModelsURL + fileName, SHA256: sha256, MaxBytes: maxModelBytes}
}

// loadPinnedModel returns the bytes of a model from the first place that has
// it, and the path of that place: the configured path, the working directory,
// the cache or the download. Only the last two are checked against the pinned
// checksum, so that someone can put a model of their own in the first two.
func loadPinnedModel(configPath, fileName string) (data []byte, path string, err error) {
	spec, ok := pinnedModels[fileName]
	if !ok {
		return nil, "", fmt.Errorf("no pinned model is called %q", fileName)
	}
	if configPath != "" {
		data, err := os.ReadFile(configPath)
		if err == nil {
			return data, configPath, nil
		}
		slog.Warn("configured model cannot be read, trying cache and download",
			"path", configPath, "error", err)
	}
	if data, err := os.ReadFile(fileName); err == nil {
		slog.Info("using model from the working directory", "path", fileName)
		return data, fileName, nil
	}
	path, err = ensureCachedArtifact(spec, filepath.Join(modelCacheDir(), fileName))
	if err != nil {
		return nil, "", fmt.Errorf("download %s: %w", fileName, err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", fileName, err)
	}
	return data, path, nil
}
