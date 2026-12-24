package detect

// rfdetrClasses counts the class columns, which are numbered by original COCO
// category id. Column 0 and the ids COCO retired are never trained.
const rfdetrClasses = 91

// rfdetr is RF-DETR nano, whose input is normalized with the ImageNet
// statistics.
var rfdetr = &queryModel{
	name:      "RF-DETR",
	inputSize: 384,
	mean:      [3]float32{0.485, 0.456, 0.406},
	std:       [3]float32{0.229, 0.224, 0.225},
	labels:    rfdetrLabels,
}

var rfdetrFormat = rfdetr.format()

// rfdetrLabels maps each class column to its label, or "" for a column that
// stands for no class.
var rfdetrLabels = func() []string {
	retired := map[int]bool{12: true, 26: true, 29: true, 30: true, 45: true, 66: true, 68: true, 69: true, 71: true, 83: true}
	labels := make([]string, rfdetrClasses)
	next := 0
	for id := 1; id < rfdetrClasses; id++ {
		if !retired[id] {
			labels[id] = CocoLabels[next]
			next++
		}
	}
	return labels
}()
