package camera

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// testFrame returns a small frame the camera can encode.
func testFrame(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 0x40, A: 255})
		}
	}
	return img
}

// blockedSnapshotCamera returns a camera whose cached-snapshot destination
// cannot be written, because a directory occupies the path. A rename onto a
// directory fails, which is the failure this camera has to survive without
// losing state or leaving debris.
func blockedSnapshotCamera(t *testing.T) (*Camera, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "snap.jpg")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cam := NewTestCamera("front")
	cam.SetTestFrame(testFrame(48, 32))
	cam.SetTestLastFrameTime(time.Now())
	cam.latestSnapshotPath = path
	return cam, dir
}

func saveAndWait(t *testing.T, cam *Camera) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		cam.saveCachedSnapshot()
		synctest.Wait()
	})
}

// TestSaveCachedSnapshotKeepsRetryingAfterAFailedWrite is the case an unchecked
// rename used to hide: the write fails, nothing reports it, and the throttle
// timestamp advances anyway, so the camera waits a full interval before trying
// again and the on-disk snapshot silently ages.
func TestSaveCachedSnapshotKeepsRetryingAfterAFailedWrite(t *testing.T) {
	cam, _ := blockedSnapshotCamera(t)

	saveAndWait(t, cam)

	cam.mu.RLock()
	saved := cam.lastSnapshotSave
	cam.mu.RUnlock()
	if !saved.IsZero() {
		t.Fatalf("the throttle advanced to %v after a failed write, so the next capture is suppressed", saved)
	}
}

// TestSaveCachedSnapshotLeavesNoTemporaryFile keeps a failed write from
// accumulating debris beside the snapshot it could not replace.
func TestSaveCachedSnapshotLeavesNoTemporaryFile(t *testing.T) {
	cam, dir := blockedSnapshotCamera(t)

	saveAndWait(t, cam)

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 1 || names[0] != "snap.jpg" {
		t.Fatalf("directory holds %v after a failed write, want only the blocked snapshot path", names)
	}
}

// TestSaveCachedSnapshotWritesTheFrameAndThrottles is the positive control for
// the two failure tests: without it, a saveCachedSnapshot that did nothing at
// all would pass both.
func TestSaveCachedSnapshotWritesTheFrameAndThrottles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "snap.jpg")
	cam := NewTestCamera("front")
	cam.SetTestFrame(testFrame(48, 32))
	cam.SetTestLastFrameTime(time.Now())
	cam.latestSnapshotPath = path

	saveAndWait(t, cam)

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat snapshot: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("the snapshot is empty")
	}
	cam.mu.RLock()
	saved := cam.lastSnapshotSave
	cam.mu.RUnlock()
	if saved.IsZero() {
		t.Fatal("a successful write did not advance the throttle")
	}
}

// A blocked open on the recordings volume must not prevent the next decoded
// frame from reaching detection or let an active stream age into Offline.
func TestProcessFrameDuringStalledSnapshotWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cam := lazyTestCamera()
		cam.latestSnapshotPath = "latest.jpg"
		release := make(chan struct{})
		var writes atomic.Int32
		cam.writeCache = func(*image.RGBA, string, int, time.Time) error {
			writes.Add(1)
			<-release
			return nil
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for i := range 40 {
				cam.processFrame(colourFrame(16, 16, byte(i)))
				time.Sleep(time.Second)
			}
		}()
		time.Sleep(39*time.Second + time.Millisecond)
		synctest.Wait()
		st := cam.Status()
		if !st.Online || time.Since(st.LastFrame) > time.Second {
			t.Errorf("camera receiving frames every second: online=%t, frame age=%v", st.Online, time.Since(st.LastFrame))
		}
		if writes := writes.Load(); writes != 1 {
			t.Errorf("got %d outstanding snapshot writes, want one", writes)
		}
		close(release)
		<-done
		synctest.Wait()
		cam.processFrame(colourFrame(16, 16, 40))
		synctest.Wait()
		if writes := writes.Load(); writes != 2 {
			t.Errorf("got %d writes after the stall cleared, want a fresh snapshot", writes)
		}
		time.Sleep(onlineFreshness)
		if cam.Status().Online {
			t.Error("camera stayed online after the stream stopped")
		}
	})
}

// A restart dates the last known image by its mtime. A slow write must
// preserve the frame time even if the camera goes offline before it finishes.
func TestCachedSnapshotKeepsCaptureTimeAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "latest.jpg")
	var captured time.Time
	synctest.Test(t, func(t *testing.T) {
		cam := lazyTestCamera()
		cam.latestSnapshotPath = path
		captured = time.Now()
		cam.processFrame(colourFrame(16, 16, 3))
		synctest.Wait()
	})
	restarted := NewTestCamera("front")
	restarted.latestSnapshotPath = path
	restarted.loadCachedSnapshot()
	if got := restarted.LastSnapshotTime(); !got.Equal(captured) {
		t.Errorf("last seen %v, want capture time %v", got, captured)
	}
}
