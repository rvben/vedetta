package detect

import (
	"fmt"
	"image"
	"slices"
	"strings"
)

// modelFormat describes one detection model family: the tensors its networks
// exchange and how frames and detections are converted to and from them.
type modelFormat struct {
	name string
	// inputSize is the width and height of the square input image.
	inputSize int
	// outputShape is the shape of the single output tensor.
	outputShape []int

	// prepareRGBA and prepareRGB24 write a frame into buf, which holds
	// inputLen elements. The scale and padding they return describe how the
	// frame was placed in the input, and are handed to decode.
	prepareRGBA  func(buf []float32, img *image.RGBA) (input []float32, scale, padX, padY float64)
	prepareRGB24 func(buf []float32, data []byte, w, h int) (input []float32, scale, padX, padY float64)
	// decode turns the raw output into detections in frame coordinates.
	decode func(output []float32, scoreThreshold float32, scale, padX, padY float64, frameW, frameH int) []Detection
}

// modelFormats lists every supported format. Input and output shape together
// identify a model.
var modelFormats = []*modelFormat{yoloFormat, rfdetrFormat, dfineFormat}

func (f *modelFormat) inputShape() []int { return []int{1, 3, f.inputSize, f.inputSize} }

func (f *modelFormat) inputLen() int { return 3 * f.inputSize * f.inputSize }

func (f *modelFormat) String() string {
	return fmt.Sprintf("%s %v to %v", f.name, f.inputShape(), f.outputShape)
}

// formatForModel returns the format of an ONNX model from the shapes it
// declares. A model that leaves the image size open is taken for YOLOv8, whose
// exports often do. An output no format of that image size has selects the
// first of them; checkOutput tells what the model really returns.
func formatForModel(input, output []int64) (*modelFormat, error) {
	if len(input) != 4 || input[2] <= 0 || input[3] <= 0 {
		return yoloFormat, nil
	}
	var first *modelFormat
	for _, f := range modelFormats {
		if input[2] != int64(f.inputSize) || input[3] != int64(f.inputSize) {
			continue
		}
		if f.checkOutput(output) == nil {
			return f, nil
		}
		if first == nil {
			first = f
		}
	}
	if first == nil {
		return nil, fmt.Errorf("model input %v is not supported, want one of: %s", input, describeFormats(modelFormats))
	}
	return first, nil
}

// checkOutput reports an output that is not laid out the way decode reads it.
func (f *modelFormat) checkOutput(shape []int64) error {
	if slices.EqualFunc(shape, f.outputShape, func(got int64, want int) bool { return got == int64(want) }) {
		return nil
	}
	return fmt.Errorf("model output is %v, want %v for %s", shape, f.outputShape, f.name)
}

// formatForShapes returns the format among candidates with exactly these
// shapes. Both are compared in full: a model with the right number of values
// in another arrangement would be read in the wrong order.
func formatForShapes(candidates []*modelFormat, input, output []int) (*modelFormat, error) {
	for _, f := range candidates {
		if slices.Equal(input, f.inputShape()) && slices.Equal(output, f.outputShape) {
			return f, nil
		}
	}
	return nil, fmt.Errorf("model maps %v to %v, want one of: %s", input, output, describeFormats(candidates))
}

func describeFormats(formats []*modelFormat) string {
	parts := make([]string, len(formats))
	for i, f := range formats {
		parts[i] = f.String()
	}
	return strings.Join(parts, "; ")
}
