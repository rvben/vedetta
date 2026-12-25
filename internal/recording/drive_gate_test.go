package recording

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/snapshot"
)

func rootIsOpen(root *os.Root) bool {
	_, err := root.Stat(".")
	return err == nil
}

func TestStalledDriveHoldsUpOnlyTheFirstCaller(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		gate := driveGate{path: dir}
		release := make(chan struct{})
		var late *os.Root
		blocked := func() (*os.Root, error) {
			<-release
			root, err := os.OpenRoot(dir)
			late = root
			return root, err
		}
		for i, want := range []time.Duration{driveTimeout, 0, 0} {
			started := time.Now()
			root, err := gate.open(blocked)
			if root != nil || !isDriveStalled(err) || !errors.Is(err, errVolumeUnavailable) {
				t.Fatalf("open %d of a blocked drive = %v, %v", i, root, err)
			}
			if waited := time.Since(started); waited != want {
				t.Errorf("open %d waited %v, want %v", i, waited, want)
			}
		}

		_, err := gate.open(blocked)
		started := time.Now()
		time.AfterFunc(time.Second, func() { close(release) })
		if !WaitForDrive(t.Context(), fmt.Errorf("save: %w", err)) || time.Since(started) != time.Second {
			t.Errorf("the wait ended after %v, want it to end when the drive answered", time.Since(started))
		}
		synctest.Wait()
		if late == nil || rootIsOpen(late) {
			t.Error("the handle nobody waited for is still open")
		}
		root, err := gate.open(func() (*os.Root, error) { return os.OpenRoot(dir) })
		if err != nil || !rootIsOpen(root) {
			t.Fatalf("open after the drive answered = %v", err)
		}
		root.Close()
	})
}

func TestWaitForDriveOnlyWaitsForAStalledDrive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		for _, err := range []error{nil, os.ErrNotExist, errVolumeUnavailable} {
			if WaitForDrive(t.Context(), err) {
				t.Errorf("WaitForDrive(%v) asks for another attempt", err)
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if WaitForDrive(ctx, StalledDriveErrorForTest(nil)) {
			t.Error("asks for another attempt although the caller has to stop")
		}
		if waited := time.Since(started); waited != time.Second {
			t.Errorf("waited %v, want 1s", waited)
		}
	})
}

// An open can hang for good on a mount that is gone. The drive works again
// after it is mounted anew, although that open never returns.
func TestRemountedDriveIsFoundWhileAnOldOpenHangs(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		gate := driveGate{path: dir}
		release := make(chan struct{})
		defer close(release)
		var hanging atomic.Int32
		hang := func() (*os.Root, error) {
			hanging.Add(1)
			<-release
			return nil, os.ErrClosed
		}
		for range 6 * 60 {
			if _, err := gate.open(hang); !isDriveStalled(err) {
				t.Fatal(err)
			}
			time.Sleep(10 * time.Second)
		}
		// Every hanging open occupies a thread.
		if n := hanging.Load(); n < 2 || n > 20 {
			t.Errorf("%d opens hang after an hour of requests every 10 s, want a few", n)
		}

		works := func() (*os.Root, error) { return os.OpenRoot(dir) }
		remounted := time.Now()
		root, err := gate.open(works)
		for WaitForDrive(t.Context(), err) {
			root, err = gate.open(works)
		}
		if err != nil {
			t.Fatal(err)
		}
		root.Close()
		if waited := time.Since(remounted); waited > maxDriveRetry {
			t.Errorf("the remounted drive was found after %v, want at most %v", waited, maxDriveRetry)
		}
	})
}

// The drive can answer at the moment the time limit ends. Either way the handle
// has one owner, and the gate does not stay closed.
func TestAnswerAtTheTimeLimitIsNotLost(t *testing.T) {
	dir := t.TempDir()
	for range 200 {
		synctest.Test(t, func(t *testing.T) {
			gate := driveGate{path: dir}
			var opened *os.Root
			root, err := gate.open(func() (*os.Root, error) {
				time.Sleep(driveTimeout)
				var err error
				opened, err = os.OpenRoot(dir)
				return opened, err
			})
			synctest.Wait()
			if (err == nil) != (root != nil) || rootIsOpen(opened) != (root != nil) {
				t.Fatalf("open = %v, %v while the handle is open: %v", root, err, rootIsOpen(opened))
			}
			if root != nil {
				root.Close()
			}
			if gate.stall != nil {
				t.Fatal("the drive still counts as stalled after it answered")
			}
		})
	}
}

// answersWithin fails the test when f waits for a drive that does not answer.
func answersWithin(t *testing.T, limit time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("%s waits for a drive that does not answer", what)
	}
}

func newStallTestRecorder(t *testing.T, recordings, snapshots string) *Recorder {
	t.Helper()
	for _, dir := range []string{recordings, snapshots} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := newTestRecConfig("")
	cfg.Path = recordings
	cfg.PostCapture = 5 * time.Second
	r := newRecorder(cfg, config.EventConfig{}, nil, openTestStorageDB(t), nil, snapshots, "", snapshot.NewSaver(snapshots, "", 85))
	r.segments.drive.timeout = 100 * time.Millisecond
	if r.external != nil {
		r.external.drive.timeout = 100 * time.Millisecond
	}
	r.prepareDrives()
	return r
}

func saveStallTestEvent(t *testing.T, r *Recorder, id string) camera.Event {
	t.Helper()
	ev := camera.Event{
		ID: id, CameraName: "front", Label: "person", Timestamp: time.Now().Add(-time.Hour),
		SnapshotPath: filepath.Join(r.snapshotPath, "front", id+".jpg"),
	}
	if err := r.db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestBlockedRecordingDriveDoesNotHoldUpEvents(t *testing.T) {
	const limit = 5 * time.Second
	tmp := t.TempDir()
	recordings := filepath.Join(tmp, "recordings")
	r := newStallTestRecorder(t, recordings, filepath.Join(tmp, "snapshots"))
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	ev := saveStallTestEvent(t, r, "event")
	segment := filepath.Join(recordings, "segment.mp4")
	writeProbeableSegment(t, segment)
	info, err := os.Stat(segment)
	if err != nil {
		t.Fatal(err)
	}
	mustSaveSegmentRecord(t, r.db, ev.CameraName, segment, ev.Timestamp, info.Size())
	release := blockDrive(t, recordings)

	var clipErr error
	answersWithin(t, limit, "a clip", func() { _, clipErr = r.SaveClip(t.Context(), ev) })
	if !isDriveStalled(clipErr) {
		t.Fatalf("SaveClip = %v, want the drive that does not answer", clipErr)
	}
	answersWithin(t, limit, "an event picture on another drive", func() {
		path, err := r.SaveEventSnapshot(ev, img, ev.SnapshotPath)
		if err != nil {
			t.Error(err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
	})
	answersWithin(t, limit, "a page with events", func() {
		filter, online := r.EventMediaFilter()
		if online || filter == nil {
			t.Fatal("the blocked drive is reported as available")
		}
		got := camera.Event{
			SnapshotPath: ev.SnapshotPath, SnapshotAvailable: true,
			ClipPath: filepath.Join(recordings, "front", "clips", "clip.mp4"), ClipAvailable: true,
		}
		filter(&got)
		if got.ClipAvailable || !got.SnapshotAvailable {
			t.Errorf("clip available %v, picture available %v, want only the picture", got.ClipAvailable, got.SnapshotAvailable)
		}
	})

	release()
	var stats ClipStats
	answersWithin(t, limit, "a clip after the drive answered", func() {
		for WaitForDrive(t.Context(), clipErr) {
			stats, clipErr = r.SaveClip(t.Context(), ev)
		}
	})
	if clipErr != nil || stats.SegmentCount != 1 {
		t.Errorf("the clip after the drive answered: %+v, %v", stats, clipErr)
	}
}

// Recognition runs in the detection loop, so a crop cannot wait for the drive.
func TestBlockedSnapshotDriveDoesNotHoldUpDetection(t *testing.T) {
	const limit = 5 * time.Second
	tmp := t.TempDir()
	recordings := filepath.Join(tmp, "recordings")
	r := newStallTestRecorder(t, recordings, filepath.Join(recordings, "snapshots"))
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	ev := saveStallTestEvent(t, r, "event")
	release := blockDrive(t, recordings)

	answersWithin(t, limit, "a face crop", func() {
		if path := r.SaveFaceCrop(img); path != "" {
			t.Errorf("saved %q on a drive that does not answer", path)
		}
	})
	var err error
	answersWithin(t, limit, "an event picture", func() { _, err = r.SaveEventSnapshot(ev, img, ev.SnapshotPath) })
	if !isDriveStalled(err) {
		t.Fatalf("SaveEventSnapshot = %v, want the drive that does not answer", err)
	}

	release()
	answersWithin(t, limit, "an event picture after the drive answered", func() {
		for WaitForDrive(t.Context(), err) {
			_, err = r.SaveEventSnapshot(ev, img, ev.SnapshotPath)
		}
	})
	if err != nil {
		t.Errorf("the picture is lost after the drive answered: %v", err)
	}
	if r.SaveFaceCrop(img) == "" {
		t.Error("no face crop after the drive answered")
	}
}
