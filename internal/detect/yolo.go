package detect

import (
	"image"
	"log/slog"
	"math"
	"sort"
)

const (
	modelInputSize = 640
	numClasses     = 80
	numDetections  = 8400 // YOLOv8 outputs 8400 candidate detections
	// yoloOutputSize is the element count of the (1, 84, 8400) YOLOv8 head:
	// 4 box coordinates plus one score per class, for every candidate.
	yoloOutputSize = (4 + numClasses) * numDetections
)

// yoloFormat is YOLOv8: the frame letterboxed into a square, and one column per
// candidate holding a box and class scores.
var yoloFormat = &modelFormat{
	name:         "YOLOv8",
	inputSize:    modelInputSize,
	outputShape:  []int{1, 4 + numClasses, numDetections},
	prepareRGBA:  prepareInputInto,
	prepareRGB24: prepareInputFromRGB24Into,
	decode:       processOutput,
}

// prepareInput converts an RGBA image to a float32 tensor in CHW format
// normalized to [0, 1], resized to 640x640 with letterboxing.
func prepareInput(img *image.RGBA) ([]float32, float64, float64, float64) {
	buf := make([]float32, 3*modelInputSize*modelInputSize)
	return prepareInputInto(buf, img)
}

// prepareInputInto is like prepareInput but writes into the provided buffer,
// avoiding allocation. buf must have length >= 3*640*640.
func prepareInputInto(buf []float32, img *image.RGBA) ([]float32, float64, float64, float64) {
	bounds := img.Bounds()
	origW := float64(bounds.Dx())
	origH := float64(bounds.Dy())

	scale := math.Min(float64(modelInputSize)/origW, float64(modelInputSize)/origH)
	newW := int(origW * scale)
	newH := int(origH * scale)
	padX := (modelInputSize - newW) / 2
	padY := (modelInputSize - newH) / 2

	const channelStride = modelInputSize * modelInputSize
	fillLetterboxPadding(buf, modelInputSize, newW, newH, padX, padY, 0.5)

	var xoffBuf [modelInputSize]int32
	xoff := xoffBuf[:newW]
	for x := range xoff {
		srcX := int(float64(x) / scale)
		if srcX >= bounds.Dx() {
			srcX = bounds.Dx() - 1
		}
		xoff[x] = int32(srcX * 4)
	}
	srcRowBytes := bounds.Dx() * 4
	for y := 0; y < newH; y++ {
		srcY := int(float64(y) / scale)
		if srcY >= bounds.Dy() {
			srcY = bounds.Dy() - 1
		}
		srcBase := srcY * srcRowBytes
		dstBase := (y+padY)*modelInputSize + padX
		dstR := buf[dstBase : dstBase+newW]
		dstG := buf[channelStride+dstBase : channelStride+dstBase+newW]
		dstB := buf[2*channelStride+dstBase : 2*channelStride+dstBase+newW]
		for x := range newW {
			si := srcBase + int(xoff[x])
			dstR[x] = float32(img.Pix[si]) / 255.0
			dstG[x] = float32(img.Pix[si+1]) / 255.0
			dstB[x] = float32(img.Pix[si+2]) / 255.0
		}
	}

	return buf, scale, float64(padX), float64(padY)
}

// prepareInputFromRGB24Into builds a float32 CHW tensor directly from RGB24 data,
// skipping the intermediate RGBA conversion. buf must have length >= 3*640*640.
func prepareInputFromRGB24Into(buf []float32, data []byte, w, h int) ([]float32, float64, float64, float64) {
	origW := float64(w)
	origH := float64(h)

	scale := math.Min(float64(modelInputSize)/origW, float64(modelInputSize)/origH)
	newW := int(origW * scale)
	newH := int(origH * scale)
	padX := (modelInputSize - newW) / 2
	padY := (modelInputSize - newH) / 2

	const channelStride = modelInputSize * modelInputSize
	fillLetterboxPadding(buf, modelInputSize, newW, newH, padX, padY, 0.5)

	var xoffBuf [modelInputSize]int32
	xoff := xoffBuf[:newW]
	for x := range xoff {
		srcX := int(float64(x) / scale)
		if srcX >= w {
			srcX = w - 1
		}
		xoff[x] = int32(srcX * 3)
	}
	srcRowBytes := w * 3
	for y := 0; y < newH; y++ {
		srcY := int(float64(y) / scale)
		if srcY >= h {
			srcY = h - 1
		}
		srcBase := srcY * srcRowBytes
		dstBase := (y+padY)*modelInputSize + padX
		dstR := buf[dstBase : dstBase+newW]
		dstG := buf[channelStride+dstBase : channelStride+dstBase+newW]
		dstB := buf[2*channelStride+dstBase : 2*channelStride+dstBase+newW]
		for x := range newW {
			si := srcBase + int(xoff[x])
			dstR[x] = float32(data[si]) / 255.0
			dstG[x] = float32(data[si+1]) / 255.0
			dstB[x] = float32(data[si+2]) / 255.0
		}
	}

	return buf, scale, float64(padX), float64(padY)
}

// fillLetterboxPadding fills every tensor element outside the newW x newH
// rectangle centred at (padX, padY) with v. The rectangle itself is written
// by the caller, so its elements are never touched twice.
func fillLetterboxPadding(buf []float32, stride, newW, newH, padX, padY int, v float32) {
	channelStride := stride * stride
	for c := range 3 {
		base := c * channelStride
		if padY > 0 {
			fillFloat32(buf[base:base+padY*stride], v)
		}
		bottom := padY + newH
		if bottom < stride {
			fillFloat32(buf[base+bottom*stride:base+channelStride], v)
		}
	}
	if padX == 0 && padX+newW == stride {
		return
	}
	right := padX + newW
	for y := padY; y < padY+newH; y++ {
		rowStart := y * stride
		for c := range 3 {
			row := buf[c*channelStride+rowStart : c*channelStride+rowStart+stride]
			if padX > 0 {
				fillFloat32(row[:padX], v)
			}
			if right < stride {
				fillFloat32(row[right:], v)
			}
		}
	}
}

func fillFloat32(dst []float32, v float32) {
	for i := range dst {
		dst[i] = v
	}
}

// processOutput extracts detections from the raw YOLOv8 output tensor.
// The output shape is (1, 84, 8400): 4 bbox coords + 80 class scores per detection.
// frameW and frameH are the dimensions of the frame the boxes are mapped back
// onto; boxes are clamped to it and empty ones are dropped.
//
// An output of any other size belongs to a different architecture that this
// decoder cannot read, so it yields no detections instead of indexing past the
// end of the tensor.
func processOutput(output []float32, scoreThreshold float32, scale, padX, padY float64, frameW, frameH int) []Detection {
	if len(output) != yoloOutputSize {
		slog.Error("unexpected model output size, expected the YOLOv8 (1,84,8400) layout",
			"got", len(output), "want", yoloOutputSize)
		return nil
	}

	// Find the best class per candidate by walking each class row
	// sequentially. Scanning classes inside each candidate instead jumps
	// 33 KB between elements, missing caches on every one of the 80 checks.
	var maxScores [numDetections]float32
	var maxClasses [numDetections]uint8
	for c := 0; c < numClasses; c++ {
		// Output layout: row-major (84, 8400), so element [row][col] = output[row*8400 + col]
		row := output[(4+c)*numDetections : (5+c)*numDetections]
		cc := uint8(c)
		i := 0
		for ; i+3 < len(row); i += 4 {
			if s0 := row[i]; s0 > maxScores[i] {
				maxScores[i] = s0
				maxClasses[i] = cc
			}
			if s1 := row[i+1]; s1 > maxScores[i+1] {
				maxScores[i+1] = s1
				maxClasses[i+1] = cc
			}
			if s2 := row[i+2]; s2 > maxScores[i+2] {
				maxScores[i+2] = s2
				maxClasses[i+2] = cc
			}
			if s3 := row[i+3]; s3 > maxScores[i+3] {
				maxScores[i+3] = s3
				maxClasses[i+3] = cc
			}
		}
		for ; i < len(row); i++ {
			if score := row[i]; score > maxScores[i] {
				maxScores[i] = score
				maxClasses[i] = cc
			}
		}
	}

	var detections []Detection
	for i := 0; i < numDetections; i++ {
		maxScore := maxScores[i]
		if maxScore < scoreThreshold {
			continue
		}
		maxClass := int(maxClasses[i])

		// Extract bounding box (center_x, center_y, width, height)
		cx := float64(output[0*numDetections+i])
		cy := float64(output[1*numDetections+i])
		w := float64(output[2*numDetections+i])
		h := float64(output[3*numDetections+i])

		// Convert from center format to corner format
		x1 := cx - w/2
		y1 := cy - h/2
		x2 := cx + w/2
		y2 := cy + h/2

		// Remove letterbox padding and scale back to original image coordinates
		x1 = (x1 - padX) / scale
		y1 = (y1 - padY) / scale
		x2 = (x2 - padX) / scale
		y2 = (y2 - padY) / scale

		box, ok := clampBox([4]int{int(x1), int(y1), int(x2), int(y2)}, frameW, frameH)
		if !ok {
			continue
		}

		label := "unknown"
		if maxClass < len(CocoLabels) {
			label = CocoLabels[maxClass]
		}

		detections = append(detections, Detection{
			Label: label,
			Score: maxScore,
			Box:   box,
		})
	}

	// Apply Non-Maximum Suppression
	detections = nms(detections, 0.5)

	return detections
}

// nms applies Non-Maximum Suppression to filter overlapping detections.
func nms(detections []Detection, iouThreshold float64) []Detection {
	if len(detections) == 0 {
		return nil
	}

	// Sort by score descending
	sort.Slice(detections, func(i, j int) bool {
		return detections[i].Score > detections[j].Score
	})

	keep := make([]bool, len(detections))
	for i := range keep {
		keep[i] = true
	}

	for i := 0; i < len(detections); i++ {
		if !keep[i] {
			continue
		}
		for j := i + 1; j < len(detections); j++ {
			if !keep[j] {
				continue
			}
			if detections[i].Label == detections[j].Label {
				if iou(detections[i].Box, detections[j].Box) > iouThreshold {
					keep[j] = false
				}
			}
		}
	}

	var result []Detection
	for i, d := range detections {
		if keep[i] {
			result = append(result, d)
		}
	}
	return result
}

// iou computes Intersection over Union between two bounding boxes.
func iou(a, b [4]int) float64 {
	x1 := math.Max(float64(a[0]), float64(b[0]))
	y1 := math.Max(float64(a[1]), float64(b[1]))
	x2 := math.Min(float64(a[2]), float64(b[2]))
	y2 := math.Min(float64(a[3]), float64(b[3]))

	intersection := math.Max(0, x2-x1) * math.Max(0, y2-y1)
	areaA := float64(a[2]-a[0]) * float64(a[3]-a[1])
	areaB := float64(b[2]-b[0]) * float64(b[3]-b[1])
	union := areaA + areaB - intersection

	if union == 0 {
		return 0
	}
	return intersection / union
}
