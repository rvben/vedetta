package detect

import (
	"fmt"
	"image"
	"image/draw"
	"math"

	"github.com/rvben/vedetta/internal/detect/onnxruntime"
	xdraw "golang.org/x/image/draw"
)

const (
	faceEmbedderInputSize = 128

	// FaceEmbeddingDim is the length of the vectors the face embedder makes.
	// Vectors of another length come from another model and cannot be compared
	// with them.
	FaceEmbeddingDim = 256
)

// faceEmbedderRegion is the part of an aligned face the embedder looks at. It
// was trained on faces of 96 by 112 pixels with the landmarks of
// canonicalLandmarks moved eight pixels to the left, stretched to its square
// input.
var faceEmbedderRegion = image.Rect(8, 0, 104, 112)

// faceEmbedder turns an aligned face into a vector with
// face-reidentification-retail-0095. Not safe for concurrent use.
type faceEmbedder struct {
	session *onnxruntime.Session
	input   []float32
	scaled  *image.RGBA
}

// embed returns the L2-normalized vector of a face made by alignFace.
func (e *faceEmbedder) embed(aligned *image.RGBA) ([]float32, error) {
	tensor := onnxruntime.NewTensor([]int64{1, 3, faceEmbedderInputSize, faceEmbedderInputSize}, e.prepareInput(aligned))
	outputs, err := e.session.Run(map[string]*onnxruntime.Tensor{e.session.InputNames()[0]: tensor})
	if err != nil {
		return nil, err
	}
	name := e.session.OutputNames()[0]
	out := outputs[name]
	if out == nil || len(out.Data) != FaceEmbeddingDim {
		return nil, fmt.Errorf("face embedder output %q is not a vector of %d values", name, FaceEmbeddingDim)
	}
	embedding := append([]float32(nil), out.Data...)
	if !l2Normalize(embedding) {
		return nil, fmt.Errorf("face embedder returned a vector without a direction")
	}
	return embedding, nil
}

// prepareInput writes the face as blue, green and red planes of 0 to 255. The
// model does its own normalization.
func (e *faceEmbedder) prepareInput(aligned *image.RGBA) []float32 {
	const size, plane = faceEmbedderInputSize, faceEmbedderInputSize * faceEmbedderInputSize
	if e.input == nil {
		e.input = make([]float32, 3*plane)
		e.scaled = image.NewRGBA(image.Rect(0, 0, size, size))
	}
	xdraw.ApproxBiLinear.Scale(e.scaled, e.scaled.Rect, aligned, faceEmbedderRegion.Add(aligned.Rect.Min), draw.Src, nil)
	blue, green, red := e.input[:plane], e.input[plane:2*plane], e.input[2*plane:]
	for i := range plane {
		red[i] = float32(e.scaled.Pix[i*4])
		green[i] = float32(e.scaled.Pix[i*4+1])
		blue[i] = float32(e.scaled.Pix[i*4+2])
	}
	return e.input
}

// l2Normalize scales v to unit length in place. It reports false when v has no
// usable direction: it is zero, or holds a value that is not finite.
func l2Normalize(v []float32) bool {
	var norm float64
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	norm = math.Sqrt(norm)
	if !(norm >= 1e-10) || math.IsInf(norm, 0) {
		return false
	}
	invNorm := float32(1.0 / norm)
	for i := range v {
		v[i] *= invNorm
	}
	return true
}
