package detect

// dfine is D-FINE nano. It takes pixel values from 0 to 1 as they are, and
// numbers its classes like YOLOv8.
var dfine = &queryModel{
	name:      "D-FINE",
	inputSize: 640,
	std:       [3]float32{1, 1, 1},
	labels:    CocoLabels,
}

var dfineFormat = dfine.format()
