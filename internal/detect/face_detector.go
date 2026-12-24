package detect

import (
	"fmt"
	"image"
	"image/draw"
	"math"
	"sort"

	"github.com/rvben/vedetta/internal/detect/onnxruntime"
	xdraw "golang.org/x/image/draw"
)

const (
	// faceDetectorMaxSide bounds the longest side of the picture the face
	// detector reads, and with it the time one detection takes.
	faceDetectorMaxSide = 640
	// faceDetectorGrid is the largest stride of the detector. Both sides of
	// its input must be a multiple of it.
	faceDetectorGrid = 32

	faceScoreThreshold = 0.5
	faceIoUThreshold   = 0.4
)

// faceDetection is one face in the coordinates of the picture it was found in.
// The landmarks are the eyes, the nose and the corners of the mouth, each pair
// with the one on the left of the picture first.
type faceDetection struct {
	box       [4]int
	landmarks [5][2]float32
	score     float32
}

// faceDetector finds faces and their landmarks with YuNet. Not safe for
// concurrent use.
type faceDetector struct {
	session *onnxruntime.Session
	input   []float32
	scaled  []byte
}

func (d *faceDetector) detect(img *image.RGBA) ([]faceDetection, error) {
	if img.Bounds().Empty() {
		return nil, nil
	}
	input, scale := d.prepareInput(img)
	outputs, err := d.session.Run(map[string]*onnxruntime.Tensor{d.session.InputNames()[0]: input})
	if err != nil {
		return nil, err
	}
	faces, err := decodeFaces(outputs, int(input.Shape[3]), int(input.Shape[2]), scale)
	if err != nil {
		return nil, err
	}
	return nmsFaces(faces, faceIoUThreshold), nil
}

// prepareInput writes img into the top left of the input as blue, green and red
// planes of 0 to 255, and returns the scale it applied. A large picture is
// scaled down. A small one keeps its size: the model finds faces from about ten
// pixels up, and the time it takes follows the number of pixels.
func (d *faceDetector) prepareInput(img *image.RGBA) (*onnxruntime.Tensor, float64) {
	bounds := img.Bounds()
	scale := min(1, float64(faceDetectorMaxSide)/float64(max(bounds.Dx(), bounds.Dy())))
	scaledW := max(1, int(math.Round(float64(bounds.Dx())*scale)))
	scaledH := max(1, int(math.Round(float64(bounds.Dy())*scale)))

	src, stride := img.Pix, img.Stride
	if scale < 1 {
		stride = scaledW * 4
		if need := stride * scaledH; cap(d.scaled) < need {
			d.scaled = make([]byte, need)
		}
		scaled := &image.RGBA{Pix: d.scaled[:stride*scaledH], Stride: stride, Rect: image.Rect(0, 0, scaledW, scaledH)}
		xdraw.ApproxBiLinear.Scale(scaled, scaled.Rect, img, bounds, draw.Src, nil)
		src = scaled.Pix
	}

	inputW, inputH := roundUpToGrid(scaledW), roundUpToGrid(scaledH)
	plane := inputW * inputH
	if cap(d.input) < 3*plane {
		d.input = make([]float32, 3*plane)
	}
	buf := d.input[:3*plane]
	for y := range inputH {
		blue := buf[y*inputW : (y+1)*inputW]
		green := buf[plane+y*inputW : plane+(y+1)*inputW]
		red := buf[2*plane+y*inputW : 2*plane+(y+1)*inputW]
		covered := 0
		if y < scaledH {
			covered = scaledW
			// Pix of a SubImage starts at the crop's own origin, so the
			// position inside the crop indexes it directly.
			row := src[y*stride : y*stride+scaledW*4]
			for x := range scaledW {
				red[x] = float32(row[x*4])
				green[x] = float32(row[x*4+1])
				blue[x] = float32(row[x*4+2])
			}
		}
		clear(blue[covered:])
		clear(green[covered:])
		clear(red[covered:])
	}
	return onnxruntime.NewTensor([]int64{1, 3, int64(inputH), int64(inputW)}, buf), scale
}

func roundUpToGrid(n int) int {
	return (n + faceDetectorGrid - 1) / faceDetectorGrid * faceDetectorGrid
}

// decodeFaces turns the outputs for an inputW by inputH picture into faces, in
// the coordinates the picture had before it was scaled. The model has one set
// of outputs for each stride, with one row for each cell of that stride: the
// probability of a face, the probability of an object, the box as an offset of
// its centre and the logarithm of its size, and the five landmarks as offsets.
// All of them are in units of the stride.
func decodeFaces(outputs map[string]*onnxruntime.Tensor, inputW, inputH int, scale float64) ([]faceDetection, error) {
	var faces []faceDetection
	for _, stride := range []int{8, 16, 32} {
		cols, rows := inputW/stride, inputH/stride
		read := func(kind string, width int) ([]float32, error) {
			name := fmt.Sprintf("%s_%d", kind, stride)
			t := outputs[name]
			if t == nil {
				return nil, fmt.Errorf("face detector has no output %q", name)
			}
			if want := cols * rows * width; len(t.Data) != want {
				return nil, fmt.Errorf("face detector output %q has %d values, want %d", name, len(t.Data), want)
			}
			return t.Data, nil
		}
		faceness, err := read("cls", 1)
		if err != nil {
			return nil, err
		}
		objectness, err := read("obj", 1)
		if err != nil {
			return nil, err
		}
		boxes, err := read("bbox", 4)
		if err != nil {
			return nil, err
		}
		points, err := read("kps", 10)
		if err != nil {
			return nil, err
		}

		// One cell in the coordinates of the original picture.
		unit := float64(stride) / scale
		for i := range faceness {
			score := math.Sqrt(float64(min(max(faceness[i], 0), 1)) * float64(min(max(objectness[i], 0), 1)))
			if !(score >= faceScoreThreshold) {
				continue
			}
			col, row := float64(i%cols), float64(i/cols)
			box, point := boxes[i*4:i*4+4], points[i*10:i*10+10]
			centreX, centreY := (col+float64(box[0]))*unit, (row+float64(box[1]))*unit
			halfW, halfH := math.Exp(float64(box[2]))*unit/2, math.Exp(float64(box[3]))*unit/2
			face := faceDetection{
				box: [4]int{
					int(math.Round(centreX - halfW)), int(math.Round(centreY - halfH)),
					int(math.Round(centreX + halfW)), int(math.Round(centreY + halfH)),
				},
				score: float32(score),
			}
			for k := range face.landmarks {
				face.landmarks[k] = [2]float32{
					float32((col + float64(point[k*2])) * unit),
					float32((row + float64(point[k*2+1])) * unit),
				}
			}
			faces = append(faces, face)
		}
	}
	return faces, nil
}

// nmsFaces applies Non-Maximum Suppression to face detections.
func nmsFaces(faces []faceDetection, iouThreshold float64) []faceDetection {
	if len(faces) == 0 {
		return nil
	}

	sort.Slice(faces, func(i, j int) bool {
		return faces[i].score > faces[j].score
	})

	keep := make([]bool, len(faces))
	for i := range keep {
		keep[i] = true
	}

	for i := range faces {
		if !keep[i] {
			continue
		}
		for j := i + 1; j < len(faces); j++ {
			if !keep[j] {
				continue
			}
			if iou(faces[i].box, faces[j].box) > iouThreshold {
				keep[j] = false
			}
		}
	}

	var result []faceDetection
	for i, f := range faces {
		if keep[i] {
			result = append(result, f)
		}
	}
	return result
}
