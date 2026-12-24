//go:build darwin && cgo

package detect

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework CoreML -framework Foundation
#include <stdlib.h>
#include "coreml_darwin.h"
*/
import "C"

import (
	"errors"
	"unsafe"
)

// coreMLBackendCompiledIn reports that this build carries the Core ML backend.
const coreMLBackendCompiledIn = true

// CoreMLBackend runs the model through Apple's Core ML framework, which
// executes it on the GPU.
//
// Not safe for concurrent use. Each goroutine needs its own instance.
type CoreMLBackend struct {
	handle unsafe.Pointer
	model  *modelFormat
	output []float32
}

// NewCoreMLBackend loads a compiled Core ML model (a .mlmodelc directory).
func NewCoreMLBackend(compiledModelPath string) (*CoreMLBackend, error) {
	handle, model, err := openCoreMLModel(compiledModelPath, modelFormats)
	if err != nil {
		return nil, err
	}
	size := 1
	for _, dim := range model.outputShape {
		size *= dim
	}
	return &CoreMLBackend{handle: handle, model: model, output: make([]float32, size)}, nil
}

// openCoreMLModel loads a compiled model that maps one float32 array to
// another in one of the given formats, and refuses any other.
func openCoreMLModel(compiledModelPath string, formats []*modelFormat) (unsafe.Pointer, *modelFormat, error) {
	path := C.CString(compiledModelPath)
	defer C.free(unsafe.Pointer(path))

	var in, out C.vd_coreml_shape
	var cerr *C.char
	handle := C.vd_coreml_open(path, &in, &out, &cerr)
	if handle == nil {
		return nil, nil, coreMLError(cerr)
	}
	model, err := formatForShapes(formats, coreMLShape(in), coreMLShape(out))
	if err != nil {
		C.vd_coreml_close(handle)
		return nil, nil, err
	}
	return handle, model, nil
}

func coreMLShape(shape C.vd_coreml_shape) []int {
	dims := make([]int, shape.count)
	for i := range dims {
		dims[i] = int(shape.dims[i])
	}
	return dims
}

// coreMLPinnedModelsSupported reports whether this system can load the Core ML
// models that are downloaded.
func coreMLPinnedModelsSupported() bool {
	return C.vd_coreml_pinned_models_supported() != 0
}

// Run executes inference through Core ML.
func (b *CoreMLBackend) Run(input []float32) ([]float32, error) {
	if b.handle == nil {
		return nil, errors.New("core ML backend is closed")
	}
	if err := checkInput(b.model, input); err != nil {
		return nil, err
	}

	var cerr *C.char
	if C.vd_coreml_run(b.handle, (*C.float)(unsafe.Pointer(&input[0])), (*C.float)(unsafe.Pointer(&b.output[0])), &cerr) != 0 {
		return nil, coreMLError(cerr)
	}
	return b.output, nil
}

// Close releases the loaded model. Safe to call multiple times.
func (b *CoreMLBackend) Close() {
	if b.handle != nil {
		C.vd_coreml_close(b.handle)
		b.handle = nil
	}
}

func (b *CoreMLBackend) format() *modelFormat { return b.model }

func (b *CoreMLBackend) Name() string { return "Core ML" }

// compileCoreMLModel compiles the model package at src for this machine and
// stores the result at dst, which must not exist.
func compileCoreMLModel(src, dst string) error {
	csrc := C.CString(src)
	defer C.free(unsafe.Pointer(csrc))
	cdst := C.CString(dst)
	defer C.free(unsafe.Pointer(cdst))

	var cerr *C.char
	if C.vd_coreml_compile(csrc, cdst, &cerr) != 0 {
		return coreMLError(cerr)
	}
	return nil
}

// coreMLError takes ownership of a message returned by the Objective-C side.
func coreMLError(msg *C.char) error {
	if msg == nil {
		return errors.New("core ML failed without a message")
	}
	defer C.free(unsafe.Pointer(msg))
	return errors.New(C.GoString(msg))
}
