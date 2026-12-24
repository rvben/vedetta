package detect

// COCO dataset class labels (80 classes) in the order YOLOv8 numbers them.
var CocoLabels = []string{
	"person", "bicycle", "car", "motorcycle", "airplane",
	"bus", "train", "truck", "boat", "traffic light",
	"fire hydrant", "stop sign", "parking meter", "bench", "bird",
	"cat", "dog", "horse", "sheep", "cow",
	"elephant", "bear", "zebra", "giraffe", "backpack",
	"umbrella", "handbag", "tie", "suitcase", "frisbee",
	"skis", "snowboard", "sports ball", "kite", "baseball bat",
	"baseball glove", "skateboard", "surfboard", "tennis racket", "bottle",
	"wine glass", "cup", "fork", "knife", "spoon",
	"bowl", "banana", "apple", "sandwich", "orange",
	"broccoli", "carrot", "hot dog", "pizza", "donut",
	"cake", "chair", "couch", "potted plant", "bed",
	"dining table", "toilet", "tv", "laptop", "mouse",
	"remote", "keyboard", "cell phone", "microwave", "oven",
	"toaster", "sink", "refrigerator", "book", "clock",
	"vase", "scissors", "teddy bear", "hair drier", "toothbrush",
}

// A van can alternate between car, truck and bus. Keep those labels
// together, but never let a person or bicycle inherit that vehicle's track.
func vehicleGroup(label string) string {
	switch label {
	case "car", "truck", "bus":
		return "motor vehicle"
	case "motorcycle", "bicycle":
		return label
	default:
		return ""
	}
}

// IsParkableVehicle identifies objects that can stay in view between trips.
func IsParkableVehicle(label string) bool {
	return vehicleGroup(label) != ""
}
