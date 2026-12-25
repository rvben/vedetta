package recording

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/storage"
)

// blockDrive makes every open of dir block until released, the way a disk does
// that neither answers nor fails: opening a FIFO waits for a writer. The
// release puts the original directory back.
func blockDrive(t *testing.T, dir string) (release func()) {
	t.Helper()
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(dir, 0o600); err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(func() {
		if err := os.Rename(dir, dir+".fifo"); err != nil {
			t.Error(err)
			return
		}
		if err := os.Rename(dir+".offline", dir); err != nil {
			t.Error(err)
		}
		writer, err := os.OpenFile(dir+".fifo", os.O_RDWR|syscall.O_NONBLOCK, 0)
		if err != nil {
			t.Error(err)
			return
		}
		t.Cleanup(func() { writer.Close() })
	})
	t.Cleanup(release)
	return release
}

func TestStartGoesOnWhileTheRecordingDriveBlocks(t *testing.T) {
	for _, paired := range []bool{true, false} {
		t.Run(map[bool]string{true: "paired drive", false: "first start"}[paired], func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			rig := newSessionTestRig(t, ctx)
			db := openTestStorageDB(t)
			if paired {
				db = rig.sr.db
				if _, err := rig.sr.volumeMarker(); err != nil {
					t.Fatal(err)
				}
			}
			missing := storage.SegmentRecord{
				Camera: "front", Path: filepath.Join(rig.sr.baseDir, "front", "segments", "missing.mp4"),
				StartTime: time.Now().Add(-time.Hour), EndTime: time.Now().Add(-time.Hour + time.Minute),
			}
			if paired {
				if err := os.MkdirAll(filepath.Dir(missing.Path), 0o755); err != nil {
					t.Fatal(err)
				}
				seedSegments(t, rig.sr, []storage.SegmentRecord{missing})
			}
			release := blockDrive(t, rig.sr.baseDir)

			cfg := rig.sr.config
			cfg.Continuous = true
			cfg.TieredStorage = config.TieredStorageConfig{Enabled: true, Interval: time.Hour}
			started := make(chan *Recorder, 1)
			go func() {
				r := New(cfg, config.EventConfig{}, nil, db, rig.sr.hub, "", "", nil)
				r.segments.Disk().SetThreshold(1, nil)
				r.RegisterCamera("front", rig.url)
				r.StartRecompressionJob(ctx)
				r.StartContinuousRecording(ctx, nil)
				started <- r
			}()
			var r *Recorder
			select {
			case r = <-started:
			case <-time.After(driveTimeout + 10*time.Second):
				t.Fatal("the start waits for a recording drive that does not answer")
			}
			defer func() { release(); r.StopCameraRecording("front"); r.segments.Wait() }()

			deadline := time.Now().Add(5 * time.Second)
			for !r.StorageStats().RecordingPaused && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if !r.StorageStats().RecordingPaused || rig.src.ConsumerCount() != 0 {
				t.Fatalf("while the drive blocks: paused %v, consumers %d", r.StorageStats().RecordingPaused, rig.src.ConsumerCount())
			}
			if paired && len(r.segments.FindSegments("front", missing.StartTime, missing.EndTime)) != 1 {
				t.Error("an index entry is gone although nobody could look at the drive")
			}

			release()
			if !rig.waitConsumers(t, 1, 10*time.Second) {
				t.Fatal("recording did not begin once the drive answered")
			}
			if r.StorageStats().RecordingPaused {
				t.Error("the pause is still reported after recording began")
			}
			deadline = time.Now().Add(5 * time.Second)
			for len(r.segments.FindSegments("front", missing.StartTime, missing.EndTime)) != 0 {
				if time.Now().After(deadline) {
					t.Fatal("the scan at startup did not run once the drive answered")
				}
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
}

func TestStartGoesOnWhileTheSnapshotDriveBlocks(t *testing.T) {
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "snapshots")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	release := blockDrive(t, dir)
	db := openTestStorageDB(t)
	r := newRecorder(newTestRecConfig(tmp), config.EventConfig{}, nil, db, nil, dir, "", nil)
	r.external.drive.timeout = 50 * time.Millisecond
	prepared := make(chan struct{})
	go func() {
		defer close(prepared)
		r.prepareDrives()
	}()
	select {
	case <-prepared:
	case <-time.After(5 * time.Second):
		t.Fatal("the start waits for a snapshot drive that does not answer")
	}
	root, err := r.segments.openVolume()
	if err != nil {
		t.Fatalf("the recording drive depends on the snapshot drive: %v", err)
	}
	root.Close()
	ev := camera.Event{ID: "first", CameraName: "front", Timestamp: time.Now(), SnapshotPath: filepath.Join(dir, "front", "first.jpg")}
	if err := db.SaveEvent(ev); err != nil {
		t.Fatal(err)
	}

	_, err = r.openSnapshotDrive(r.external, true)
	release()
	for WaitForDrive(t.Context(), err) {
		root, err = r.openSnapshotDrive(r.external, true)
	}
	if err != nil {
		t.Fatalf("the snapshot drive stays unpaired after it answered: %v", err)
	}
	root.Close()
}

// A first start can fail to reach the directory, for example when it belongs
// to another user. Events saved in the meantime do not turn the empty
// directory into one that lost its recordings.
func TestFirstStartWithoutAccessPairsLater(t *testing.T) {
	for _, mode := range []os.FileMode{0o555, 0} {
		t.Run(mode.String(), func(t *testing.T) {
			db := openTestStorageDB(t)
			cfg := newTestRecConfig(t.TempDir())
			if err := os.Mkdir(cfg.Path, mode); err != nil {
				t.Fatal(err)
			}
			r := New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
			if root, err := r.segments.openVolume(); err == nil {
				root.Close()
				t.Fatal("paired a directory without write access, run this test unprivileged")
			}
			ev := camera.Event{ID: "first", CameraName: "front", Timestamp: time.Now(), SnapshotPath: filepath.Join(cfg.Path, "front", "first.jpg")}
			if err := db.SaveEvent(ev); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(cfg.Path, 0o755); err != nil {
				t.Fatal(err)
			}
			for name, r := range map[string]*Recorder{
				"same process": r,
				"restart":      New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil),
			} {
				root, err := r.segments.openVolume()
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				root.Close()
			}
		})
	}
}

// The recording drive can answer after the first export has begun.
func TestLateStartKeepsARunningExport(t *testing.T) {
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(t.TempDir())
	New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
	r := newRecorder(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
	seedEmergencySegment(t, r, "segment", time.Minute)
	stale := filepath.Join(cfg.Path, ".exports", "stale.mp4")
	writeEventMedia(t, stale, "stale", time.Now())

	r.exportProcess = func(_ context.Context, out io.Writer, _ []media.ClipInput) error {
		if _, err := os.Stat(stale); !os.IsNotExist(err) {
			t.Errorf("the export of an earlier process is still there: %v", err)
		}
		r.prepareDrives()
		_, err := out.Write([]byte("export"))
		return err
	}
	export, err := r.PrepareExport(t.Context(), "cam", time.Now().Add(-5*time.Minute), time.Now())
	if err != nil {
		t.Fatalf("the late start removed a running export: %v", err)
	}
	export.Close()
}
