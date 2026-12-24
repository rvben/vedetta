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

	// YOLOv8n by Ultralytics, AGPL-3.0: https://github.com/ultralytics/ultralytics
	yolov8nFileName       = "yolov8n.onnx"
	yolov8nSHA256         = "8dafc1bdfdeb0edf001542a26a0d9e395f9ff7aa145df2e28df11d2800ab562b"
	yolov8nCoreMLFileName = "yolov8n-coreml.zip"
	yolov8nCoreMLSHA256   = "289e1a47a760ebf1f5fdd1fa29b1381601e3e81097945bbec25204b20b92e4ed"

	// RTMDet-tiny by OpenMMLab, trained on ImageNet and COCO, Apache License
	// 2.0: https://github.com/open-mmlab/mmdetection. `make rtmdet-model`
	// converts it to the input and output of YOLOv8.
	rtmdetTinyFileName       = "rtmdet-tiny.onnx"
	rtmdetTinySHA256         = "0ba79f508bd6cf5a5081cd62f2b7b63a1bc4037a2701565dd37ed4437e533606"
	rtmdetTinyCoreMLFileName = "rtmdet-tiny-coreml.zip"
	rtmdetTinyCoreMLSHA256   = "c90e41643698afc2b8c2a572623527ee41ee52676391e83eeee7fe26bfd1ad25"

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
// file name. The Core ML archives are tools/coreml/export.py's conversions of
// the ONNX model with the same name.
var pinnedModels = map[string]artifact.Spec{
	yolov8nFileName:          pinnedModel(yolov8nFileName, yolov8nSHA256),
	yolov8nCoreMLFileName:    pinnedModel(yolov8nCoreMLFileName, yolov8nCoreMLSHA256),
	rtmdetTinyFileName:       pinnedModel(rtmdetTinyFileName, rtmdetTinySHA256),
	rtmdetTinyCoreMLFileName: pinnedModel(rtmdetTinyCoreMLFileName, rtmdetTinyCoreMLSHA256),
	yunetFileName:            pinnedModel(yunetFileName, yunetSHA256),
	faceEmbedderFileName:     pinnedModel(faceEmbedderFileName, faceEmbedderSHA256),
	osnetFileName:            pinnedModel(osnetFileName, osnetSHA256),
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
