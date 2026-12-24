package detect

import (
	"errors"
	"fmt"
	"image"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/config"
)

// --- mock backend for unit tests ---

type mockBackend struct {
	name     string
	output   []float32
	runCount int
	closed   int
	runErr   error
}

func (m *mockBackend) Run(input []float32) ([]float32, error) {
	m.runCount++
	if m.runErr != nil {
		return nil, m.runErr
	}
	return m.output, nil
}

func (m *mockBackend) Close() { m.closed++ }

func (m *mockBackend) Name() string { return m.name }

func (m *mockBackend) format() *modelFormat { return yoloFormat }

// --- interface compliance ---

func TestBackendInterfaceCompliance(t *testing.T) {
	var _ Backend = &mockBackend{}
	var _ Backend = &GoBackend{}
	var _ Backend = &CAPIBackend{}
}

// --- backend selection ---

func TestSelectBackend_Go(t *testing.T) {
	modelData := loadTestModel(t)
	b, err := selectBackend("go", modelData)
	if err != nil {
		t.Fatalf("selectBackend(go): %v", err)
	}
	defer b.Close()

	if _, ok := b.(*GoBackend); !ok {
		t.Fatalf("expected *GoBackend, got %T", b)
	}
	if b.Name() == "" {
		t.Fatal("backend name should not be empty")
	}
}

func TestSelectBackend_AutoFallsBackToGo(t *testing.T) {
	modelData := loadTestModel(t)
	b, err := selectBackend("auto", modelData)
	if err != nil {
		t.Fatalf("selectBackend(auto): %v", err)
	}
	defer b.Close()

	// A build without the C backend has exactly one correct answer, so assert
	// it. A build with the C backend may still land on Go when the runtime
	// fails to initialize, which is the fallback working, so accept either.
	if _, isGo := b.(*GoBackend); !isGo && !capiBackendCompiledIn {
		t.Fatalf("auto selected %T (%s) in a build with no C ONNX Runtime backend", b, b.Name())
	}
}

func TestSelectBackend_EmptyMeansAuto(t *testing.T) {
	modelData := loadTestModel(t)
	b, err := selectBackend("", modelData)
	if err != nil {
		t.Fatalf("selectBackend(empty): %v", err)
	}
	defer b.Close()
}

func TestSelectBackend_UnknownReturnsError(t *testing.T) {
	_, err := selectBackend("tensorrt", []byte{})
	if err == nil {
		t.Fatal("expected error for unknown backend")
	}
}

// Asking for a backend this binary does not carry must say so. The model is a
// real one on purpose: with empty bytes the C constructor rejects the input
// instead, so an "any error" assertion would pass for the wrong reason and could
// not tell a missing backend from a bad model.
func TestSelectBackend_OnnxruntimeCWithoutTag(t *testing.T) {
	if capiBackendCompiledIn {
		t.Skip("built with -tags cgo_onnxruntime: the C backend is present")
	}

	_, err := selectBackend("onnxruntime_c", loadTestModel(t))
	if !errors.Is(err, errCAPINotCompiledIn) {
		t.Fatalf("error = %v, want one wrapping errCAPINotCompiledIn", err)
	}
}

// --- GoBackend ---

func TestGoBackend_Run(t *testing.T) {
	modelData := loadTestModel(t)
	b, err := NewGoBackend(modelData)
	if err != nil {
		t.Fatalf("NewGoBackend: %v", err)
	}
	defer b.Close()

	input := make([]float32, yoloFormat.inputLen())
	output, err := b.Run(input)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	// YOLOv8n output: [1, 84, 8400] = 705600 elements.
	if len(output) != 84*8400 {
		t.Fatalf("output size = %d, want %d", len(output), 84*8400)
	}
}

func TestGoBackend_WrongInputSize(t *testing.T) {
	modelData := loadTestModel(t)
	b, err := NewGoBackend(modelData)
	if err != nil {
		t.Fatalf("NewGoBackend: %v", err)
	}
	defer b.Close()

	_, err = b.Run(make([]float32, 100))
	if err == nil {
		t.Fatal("expected error for wrong input size")
	}
}

func TestGoBackend_MultipleRuns(t *testing.T) {
	modelData := loadTestModel(t)
	b, err := NewGoBackend(modelData)
	if err != nil {
		t.Fatalf("NewGoBackend: %v", err)
	}
	defer b.Close()

	input := make([]float32, yoloFormat.inputLen())
	for i := range 5 {
		output, err := b.Run(input)
		if err != nil {
			t.Fatalf("Run %d: %v", i, err)
		}
		if len(output) != 84*8400 {
			t.Fatalf("Run %d: output size = %d", i, len(output))
		}
	}
}

func TestGoBackend_ConcurrentInstances(t *testing.T) {
	modelData := loadTestModel(t)

	// Each goroutine gets its own backend (single instances are not thread-safe).
	var wg sync.WaitGroup
	errs := make(chan error, 4)

	for range 4 {
		wg.Go(func() {
			b, err := NewGoBackend(modelData)
			if err != nil {
				errs <- err
				return
			}
			defer b.Close()

			input := make([]float32, yoloFormat.inputLen())
			_, err = b.Run(input)
			if err != nil {
				errs <- err
			}
		})
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent run failed: %v", err)
	}
}

func TestGoBackend_DoubleClose(t *testing.T) {
	modelData := loadTestModel(t)
	b, err := NewGoBackend(modelData)
	if err != nil {
		t.Fatalf("NewGoBackend: %v", err)
	}
	b.Close()
	b.Close() // must not panic
}

// --- Detector end-to-end through backend ---

func TestDetector_EndToEnd_GoBackend(t *testing.T) {
	modelData := loadTestModel(t)
	b, err := NewGoBackend(modelData)
	if err != nil {
		t.Fatalf("NewGoBackend: %v", err)
	}

	d := &Detector{
		backend: b,
		enabled: true,
		config: config.DetectConfig{
			ScoreThreshold: 0.5,
			Motion:         config.MotionConfig{MinRegionScore: 0.02},
		},
	}
	defer d.Close()

	// All-black 320x240 image.
	img := image.NewRGBA(image.Rect(0, 0, 320, 240))
	detections := d.Detect(img)
	t.Logf("detections on black image: %d", len(detections))
}

func TestDetector_DetectRGB24(t *testing.T) {
	modelData := loadTestModel(t)
	b, err := NewGoBackend(modelData)
	if err != nil {
		t.Fatalf("NewGoBackend: %v", err)
	}

	d := &Detector{
		backend: b,
		enabled: true,
		config: config.DetectConfig{
			ScoreThreshold: 0.5,
			Motion:         config.MotionConfig{MinRegionScore: 0.02},
		},
	}
	defer d.Close()

	// All-black 320x240 RGB24 frame.
	data := make([]byte, 320*240*3)
	detections := d.DetectRGB24(data, 320, 240)
	t.Logf("detections on black RGB24 frame: %d", len(detections))
}

func TestDetector_DetectRGB24_Disabled(t *testing.T) {
	d := &Detector{enabled: false}
	if detections := d.DetectRGB24(make([]byte, 100), 10, 10); detections != nil {
		t.Fatalf("expected nil from disabled detector, got %d", len(detections))
	}
}

func TestDetector_Disabled(t *testing.T) {
	d := &Detector{enabled: false}
	img := image.NewRGBA(image.Rect(0, 0, 10, 10))
	if detections := d.Detect(img); detections != nil {
		t.Fatalf("expected nil from disabled detector, got %d", len(detections))
	}
}

func TestDetector_BackendError(t *testing.T) {
	mock := &mockBackend{
		name:   "failing",
		runErr: fmt.Errorf("simulated failure"),
	}
	d := &Detector{
		backend: mock,
		enabled: true,
		config: config.DetectConfig{
			ScoreThreshold: 0.5,
			Motion:         config.MotionConfig{MinRegionScore: 0.02},
		},
	}
	defer d.Close()

	img := image.NewRGBA(image.Rect(0, 0, 320, 240))
	if detections := d.Detect(img); detections != nil {
		t.Fatalf("expected nil on backend error, got %d", len(detections))
	}
	if mock.runCount != 1 {
		t.Fatalf("expected 1 run, got %d", mock.runCount)
	}
}

func TestDetector_DoubleClose(t *testing.T) {
	mock := &mockBackend{name: "mock"}
	d := &Detector{backend: mock, enabled: true}
	d.Close()
	d.Close()
	if mock.closed != 2 {
		t.Fatalf("expected 2 Close calls, got %d", mock.closed)
	}
}

func TestDetector_CloseNilBackend(t *testing.T) {
	d := &Detector{}
	d.Close() // must not panic
}

func TestDetector_ConcurrentDetect(t *testing.T) {
	modelData := loadTestModel(t)
	b, err := NewGoBackend(modelData)
	if err != nil {
		t.Fatalf("NewGoBackend: %v", err)
	}

	d := &Detector{
		backend: b,
		enabled: true,
		config: config.DetectConfig{
			ScoreThreshold: 0.5,
			Motion:         config.MotionConfig{MinRegionScore: 0.02},
		},
	}
	defer d.Close()

	// Simulate 3 cameras calling Detect concurrently on a shared Detector.
	var wg sync.WaitGroup
	for cam := range 3 {
		wg.Go(func() {
			img := image.NewRGBA(image.Rect(0, 0, 320, 240))
			for frame := range 5 {
				d.Detect(img)
				_ = cam
				_ = frame
			}
		})
	}
	wg.Wait()
}

// --- CAPIBackend stub ---

func TestCAPIBackendStub_ReturnsError(t *testing.T) {
	_, err := NewCAPIBackend([]byte{})
	if err == nil {
		t.Fatal("expected error from stub CAPIBackend")
	}
}

// --- benchmarks ---

func BenchmarkGoBackend_Run(b *testing.B) {
	benchmarkBackends(b, func(modelData []byte) (Backend, error) { return NewGoBackend(modelData) })
}

// benchmarkBackends times one inference of every model present.
func benchmarkBackends(b *testing.B, build func(modelData []byte) (Backend, error)) {
	for _, name := range []string{"yolov8n", "rtmdet-tiny", "dfine-nano", "rfdetr-nano"} {
		b.Run(name, func(b *testing.B) {
			modelData, err := os.ReadFile("models/" + name + ".onnx")
			if err != nil {
				b.Skipf("%s.onnx not found, skipping", name)
			}
			backend, err := build(modelData)
			if err != nil {
				b.Fatal(err)
			}
			defer backend.Close()
			benchmarkBackend(b, backend)
		})
	}
}

func benchmarkBackend(b *testing.B, backend Backend) {
	b.Helper()
	input := make([]float32, backend.format().inputLen())

	b.ReportAllocs()
	for b.Loop() {
		if _, err := backend.Run(input); err != nil {
			b.Fatalf("Run: %v", err)
		}
	}
}

func BenchmarkDetector_Detect(b *testing.B) {
	modelData := loadBenchModel(b)
	backend, err := NewGoBackend(modelData)
	if err != nil {
		b.Fatalf("NewGoBackend: %v", err)
	}

	d := &Detector{
		backend: backend,
		enabled: true,
		config: config.DetectConfig{
			ScoreThreshold: 0.5,
			Motion:         config.MotionConfig{MinRegionScore: 0.02},
		},
	}
	defer d.Close()

	img := image.NewRGBA(image.Rect(0, 0, 640, 480))

	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		d.Detect(img)
	}
}

// --- helpers ---

func loadTestModel(t *testing.T) []byte {
	t.Helper()
	data, err := tryLoadModel()
	if err != nil {
		t.Skip("yolov8n.onnx model not found, skipping")
	}
	return data
}

func loadBenchModel(b *testing.B) []byte {
	b.Helper()
	data, err := tryLoadModel()
	if err != nil {
		b.Skip("yolov8n.onnx model not found, skipping")
	}
	return data
}

func tryLoadModel() ([]byte, error) {
	for _, p := range []string{
		"models/yolov8n.onnx",
		"../../internal/detect/models/yolov8n.onnx",
	} {
		if data, err := os.ReadFile(p); err == nil {
			return data, nil
		}
	}
	return nil, fmt.Errorf("model not found")
}

// blockingBackend holds every Run until released and records whether Close
// arrived while one was in progress.
type blockingBackend struct {
	started          chan struct{}
	release          chan struct{}
	running          atomic.Bool
	closedDuringRun  atomic.Bool
	closed           atomic.Bool
	output           []float32
	startedSignalled sync.Once
}

func (b *blockingBackend) Run(_ []float32) ([]float32, error) {
	b.running.Store(true)
	b.startedSignalled.Do(func() { close(b.started) })
	<-b.release
	b.running.Store(false)
	return b.output, nil
}

func (b *blockingBackend) Close() {
	if b.running.Load() {
		b.closedDuringRun.Store(true)
	}
	b.closed.Store(true)
}

func (b *blockingBackend) Name() string { return "blocking" }

func (b *blockingBackend) format() *modelFormat { return yoloFormat }

// A native backend freed while a call is inside it is a use-after-free, and
// shutdown closes detectors without waiting for the cameras that use them. So
// Close has to wait for the inference in progress.
func TestDetector_CloseWaitsForInferenceInProgress(t *testing.T) {
	backend := &blockingBackend{
		started: make(chan struct{}),
		release: make(chan struct{}),
		output:  make([]float32, yoloOutputSize),
	}
	d := &Detector{backend: backend, enabled: true}

	detected := make(chan struct{})
	go func() {
		defer close(detected)
		d.Detect(image.NewRGBA(image.Rect(0, 0, 64, 64)))
	}()
	<-backend.started

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		d.Close()
	}()

	// Give a Close that does not wait the time to get through. One that waits
	// is still blocked when this expires, and that is the passing case.
	select {
	case <-closed:
	case <-time.After(100 * time.Millisecond):
	}
	close(backend.release)
	<-detected
	<-closed

	if backend.closedDuringRun.Load() {
		t.Fatal("the backend was closed while an inference was running")
	}
	if !backend.closed.Load() {
		t.Fatal("the backend was never closed")
	}
}
