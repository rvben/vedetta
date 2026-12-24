package detect

import (
	"fmt"
	"strings"
)

// objectModel is an object detection model that Vedetta downloads itself.
type objectModel struct {
	name string // the value of detect.model that selects it
	// The names of the model in pinnedModels: the ONNX file and the archive
	// with the Core ML package that is made from it.
	onnxFile, coreMLArchive string
}

// objectModels lists the models detect.model can name. The first one is used
// when it names none.
var objectModels = []objectModel{
	{name: "rtmdet-tiny", onnxFile: rtmdetTinyFileName, coreMLArchive: rtmdetTinyCoreMLFileName},
	{name: "yolov8n", onnxFile: yolov8nFileName, coreMLArchive: yolov8nCoreMLFileName},
}

func objectModelNamed(name string) (objectModel, error) {
	if name == "" {
		return objectModels[0], nil
	}
	names := make([]string, len(objectModels))
	for i, m := range objectModels {
		if m.name == name {
			return m, nil
		}
		names[i] = m.name
	}
	return objectModel{}, fmt.Errorf("unknown detect.model %q: use %s, or leave it out and set detect.model_path to use a model file", name, strings.Join(names, " or "))
}
