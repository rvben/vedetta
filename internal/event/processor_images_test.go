package event

import (
	"image"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/recording"
	"github.com/rvben/vedetta/internal/snapshot"
	"github.com/rvben/vedetta/internal/storage"
)

type imageNotification struct {
	path string
}

func (n *imageNotification) Enqueue(ev camera.Event) {
	if ev.SnapshotAvailable && ev.AnnotatedImage != nil && len(ev.NotificationJPEG) != 0 {
		n.path = ev.SnapshotPath
	}
}

func TestProcessorReleasesImagesWhileEventIsOpen(t *testing.T) {
	for _, kind := range []string{camera.EventKindObject, camera.EventKindDoorbell} {
		t.Run(kind, func(t *testing.T) {
			cfg := config.Defaults()
			cfg.Recording.MaxEventDuration = time.Hour
			cfg.Recording.Path = t.TempDir()
			cfg.Doorbell.ClipSeconds = 60
			p := newLoopProcessor(t, cfg)
			root, fallback := cfg.Recording.Path, t.TempDir()
			p.options.Recorder = recording.New(cfg.Recording, cfg.Events, nil, p.options.DB, nil,
				root, fallback, snapshot.NewSaver(root, fallback, 85))
			notification := &imageNotification{}
			p.options.Notifier = notification
			buffers := submitEventImages(t, p, kind)
			p.background.Wait()
			if notification.path == "" {
				t.Fatal("notification did not receive the saved snapshot, annotation and preview")
			}
			data, err := os.ReadFile(notification.path)
			if err != nil {
				t.Fatal(err)
			}
			if w, h := decodeSize(t, data); w != 64 || h != 64 {
				t.Fatalf("saved snapshot size = %dx%d, want 64x64", w, h)
			}

			// Check reachability through both the event and any pending timers.
			runtime.GC()
			for name, ptr := range buffers {
				if ptr.Value() != nil {
					t.Errorf("%s still reachable after image workers finished", name)
				}
			}
			if p.active["open"] == nil {
				t.Fatal("event closed before the memory check")
			}
		})
	}
}

type slowImageEmbedder struct {
	started chan weak.Pointer[byte]
	release chan struct{}
}

func (e *slowImageEmbedder) Embed(frame *image.RGBA, _ [4]int) ([]float32, error) {
	e.started <- weak.Make(&frame.Pix[0])
	<-e.release
	runtime.KeepAlive(frame)
	return []float32{1, 0}, nil
}

func TestRecognitionKeepsOnlyTheCleanFrame(t *testing.T) {
	cfg := config.Defaults()
	cfg.Recording.MaxEventDuration = time.Hour
	p := newLoopProcessor(t, cfg)
	embedder := &slowImageEmbedder{make(chan weak.Pointer[byte], 1), make(chan struct{})}
	defer close(embedder.release)
	p.options.ObjectEmbedder = embedder
	if _, err := p.options.DB.SaveKnownObject(storage.KnownObject{
		Name: "visitor", Label: "person", Centroid: detect.Float32ToBytes([]float32{1, 0}),
	}); err != nil {
		t.Fatal(err)
	}
	buffers := submitEventImages(t, p, camera.EventKindObject)
	select {
	case frame := <-embedder.started:
		if frame != buffers["snapshot"] {
			t.Fatal("recognition did not receive the clean frame")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("recognition never started")
	}
	select {
	case <-p.active["open"].emitDone:
	case <-time.After(5 * time.Second):
		t.Fatal("artifact worker did not finish")
	}
	runtime.GC()
	if buffers["snapshot"].Value() == nil {
		t.Fatal("lost frame during recognition")
	}
	if buffers["annotation"].Value() != nil || buffers["preview"].Value() != nil {
		t.Error("recognition retained unrelated image buffers")
	}
}

func submitEventImages(t *testing.T, p *Processor, kind string) map[string]weak.Pointer[byte] {
	t.Helper()
	ev := camera.Event{
		ID: "open", CameraName: "front", Label: "person", Kind: kind, Timestamp: time.Now(),
		SnapshotPath:     filepath.Join(p.options.Config.Recording.Path, "open.jpg"),
		SnapshotImage:    image.NewRGBA(image.Rect(0, 0, 64, 64)),
		AnnotatedImage:   image.NewRGBA(image.Rect(0, 0, 64, 64)),
		NotificationJPEG: make([]byte, 1024),
	}
	buffers := map[string]weak.Pointer[byte]{
		"snapshot":   weak.Make(&ev.SnapshotImage.Pix[0]),
		"annotation": weak.Make(&ev.AnnotatedImage.Pix[0]),
		"preview":    weak.Make(&ev.NotificationJPEG[0]),
	}
	p.acceptEvent(t.Context(), ev)
	return buffers
}
