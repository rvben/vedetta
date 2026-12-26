package recording

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/rtp"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/rtsp"
	"github.com/rvben/vedetta/internal/storage"
)

// sessionTestRig wires a SegmentRecorder to a hub source whose tracks are
// preset, so recordLoop proceeds without a live RTSP server.
type sessionTestRig struct {
	sr  *SegmentRecorder
	src *rtsp.Source
	url string
}

func newSessionTestRig(t *testing.T, ctx context.Context) *sessionTestRig {
	t.Helper()
	base := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := storage.New(dbPath)
	if err != nil {
		t.Fatalf("create db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	hub := rtsp.NewHub(ctx)
	sr := NewSegmentRecorder(config.RecordingConfig{Path: base, SegmentLength: time.Minute}, db, hub)
	// The default 256 MiB floor would pause recording on a nearly-full dev
	// volume and make this test measure free space instead of session
	// bookkeeping.
	sr.Disk().SetThreshold(1, nil)

	url := "rtsp://camera.invalid/session-test"
	src := rtsp.NewSource(url)
	hub.SetSourceForTest(url, src)
	src.SetVideoTrack(&rtsp.TrackInfo{
		Codec:     "H264",
		ClockRate: 90000,
		IsVideo:   true,
		SPS:       []byte{0x67, 0x42, 0x00, 0x0a, 0xf8, 0x41, 0xa2},
		PPS:       []byte{0x68, 0xce, 0x38, 0x80},
	})
	return &sessionTestRig{sr: sr, src: src, url: url}
}

// holdVolume makes every open of the recording volume block until released,
// the way a disk does that neither answers nor fails.
func holdVolume(sr *SegmentRecorder) (release func()) {
	sr.volumeMu.Lock()
	return sync.OnceFunc(sr.volumeMu.Unlock)
}

func TestPauseIsReportedWhileStorageRefreshIsStuck(t *testing.T) {
	rec, _ := newTestRecorder(t)
	rec.RefreshStats()
	if stats := rec.StorageStats(); !stats.Refreshed || stats.RecordingPaused {
		t.Fatalf("before the outage: %+v", stats)
	}

	release := holdVolume(rec.segments)
	defer release()
	refreshed := make(chan struct{})
	go func() {
		defer close(refreshed)
		rec.RefreshStats()
	}()
	rec.segments.mu.Lock()
	rec.segments.waiting++
	rec.segments.mu.Unlock()

	if !rec.StorageStats().RecordingPaused {
		t.Error("a paused recording is hidden while the storage refresh waits for the disk")
	}
	select {
	case <-refreshed:
		t.Fatal("the refresh finished, so this test did not cover a stuck disk")
	default:
	}

	release()
	<-refreshed
	rec.segments.mu.Lock()
	rec.segments.waiting--
	rec.segments.mu.Unlock()
	if rec.StorageStats().RecordingPaused {
		t.Error("the pause is still reported after recording resumed")
	}
}

func TestCachedStorageBreakdownReportsCurrentPause(t *testing.T) {
	rec, _ := newTestRecorder(t)
	rec.RefreshStats()
	if page, err := rec.StorageBreakdown(); err != nil || page.RecordingPaused {
		t.Fatalf("before the outage: %+v, %v", page, err)
	}
	rec.segments.mu.Lock()
	rec.segments.waiting++
	rec.segments.mu.Unlock()
	if page, err := rec.StorageBreakdown(); err != nil || !page.RecordingPaused {
		t.Fatalf("cached page hides the pause: %+v, %v", page, err)
	}
}

func TestFirstVolumeOpenThatNeverReturnsIsAPause(t *testing.T) {
	rig := newSessionTestRig(t, t.Context())
	sr := rig.sr
	sr.drive.timeout = 200 * time.Millisecond
	release := holdVolume(sr)
	defer release()

	sr.StartRecording(t.Context(), "front", rig.url)
	defer func() { release(); sr.StopRecording("front"); sr.Wait() }()
	if sr.AnyPaused() {
		t.Fatal("an open that has only just started is reported as a pause")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !sr.AnyPaused() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !sr.AnyPaused() {
		t.Fatal("a camera whose first open never returns is not reported as paused")
	}

	release()
	if !rig.waitConsumers(t, 1, 5*time.Second) {
		t.Fatal("recording did not start once the disk answered")
	}
	if sr.AnyPaused() {
		t.Fatal("still paused after the disk answered")
	}
}

func TestStoppedCameraIsNotPausedByBlockedOpen(t *testing.T) {
	rig := newSessionTestRig(t, t.Context())
	sr := rig.sr
	sr.drive.timeout = 50 * time.Millisecond
	release := holdVolume(sr)
	defer func() { release(); sr.Wait() }()

	waitPaused := func(want bool) bool {
		deadline := time.Now().Add(5 * time.Second)
		for sr.AnyPaused() != want && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		return sr.AnyPaused() == want
	}
	sr.StartRecording(t.Context(), "front", rig.url)
	if !waitPaused(true) {
		t.Fatal("the blocked open was not reported")
	}
	sr.StopRecording("front")
	if !waitPaused(false) {
		t.Fatal("a stopped camera is still reported as paused")
	}

}

func TestCameraStoppedBeforeTheTimeoutIsNotPaused(t *testing.T) {
	var logged bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(original) })

	rig := newSessionTestRig(t, t.Context())
	sr := rig.sr
	sr.drive.timeout = 200 * time.Millisecond
	release := holdVolume(sr)
	defer release()

	sr.StartRecording(t.Context(), "front", rig.url)
	sr.StopRecording("front")
	sr.Wait()
	if !strings.Contains(logged.String(), "media drive does not answer") {
		t.Fatalf("the camera stopped without waiting for the drive:\n%s", &logged)
	}
	if strings.Contains(logged.String(), "recording paused") || sr.AnyPaused() {
		t.Errorf("a camera stopped before the timeout is reported as paused:\n%s", &logged)
	}
}

func TestRecorderAttachesAsSoonAsVideoIsDescribed(t *testing.T) {
	rig := newSessionTestRig(t, t.Context())
	rig.src.SetVideoTrack(nil)
	synctest.Test(t, func(t *testing.T) {
		rig.sr.StartRecording(t.Context(), "front", rig.url)
		defer func() {
			rig.sr.StopRecording("front")
			rig.sr.Wait()
		}()
		synctest.Wait()
		if rig.src.ConsumerCount() != 0 {
			t.Fatal("recorder attached before the video track was known")
		}
		// A camera can deliver SPS and PPS with the first picture after PLAY.
		// No timer or in-band packet should be needed to attach the writer.
		rig.src.SetVideoTrack(&rtsp.TrackInfo{Codec: "H264", ClockRate: 90000, IsVideo: true})
		synctest.Wait()
		if rig.src.ConsumerCount() != 1 {
			t.Fatal("recorder would miss the first video packet after DESCRIBE")
		}
	})
}

func TestSegmentRecorderKeepsLearnedParametersAcrossGap(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rig := newSessionTestRig(t, ctx)
	params := rig.src.VideoTrack()
	rig.src.SetVideoTrack(&rtsp.TrackInfo{Codec: "H264", ClockRate: 90000, IsVideo: true})
	rig.sr.StartRecording(ctx, "front", rig.url)
	if !rig.waitConsumers(t, 1, 2*time.Second) {
		t.Fatal("recorder never attached")
	}

	var seq uint16
	send := func(ts uint32, payload []byte, marker bool) {
		seq++
		rig.src.SimulateVideoRTPForTest(&rtp.Packet{
			Header:  rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: seq, Timestamp: ts, Marker: marker, SSRC: 1},
			Payload: payload,
		})
	}
	// Only the first keyframe carries parameters. The gap opens a second
	// file that must be playable starting with a bare keyframe.
	send(0, params.SPS, false)
	send(0, params.PPS, false)
	for _, start := range []uint32{0, 60 * 90000} {
		send(start, []byte{0x65, 0x88, 0x84, 0, 1}, true)
		send(start+3000, []byte{0x41, 0x88, 0x84, 0, 1}, true)
		send(start+6000, []byte{0x41, 0x88, 0x84, 0, 1}, true)
	}
	rig.src.SimulateReconnectForTest()
	rig.sr.StopRecording("front")
	rig.sr.Wait()
	files := rig.sr.AllSegments("front")
	if len(files) != 2 {
		t.Fatalf("got %d indexed segments, want both sides of the gap", len(files))
	}
	// A write-only descriptor permits Stat but fails any attempt to rebuild
	// the index from disk. Both recordings must already be in the cache.
	open := func(path string) (*os.File, error) { return os.OpenFile(path, os.O_WRONLY, 0) }
	rig.sr.playback.OpenFile = open
	for _, f := range files {
		if _, err := rig.sr.playback.Playlist([]string{f.Path}, []string{"/file"}, nil, 0); err != nil {
			t.Fatalf("recorder did not supply the playback index: %v", err)
		}
		cold := media.HLSCache{OpenFile: open}
		if _, err := cold.Playlist([]string{f.Path}, []string{"/file"}, nil, 0); err == nil {
			t.Fatal("cold cache unexpectedly read a write-only file")
		}
		if d, err := media.ProbeDuration(f.Path); err != nil || d <= 0 {
			t.Errorf("segment %s has duration %s, error %v", f.Path, d, err)
		}
	}
}

func (r *sessionTestRig) waitConsumers(t *testing.T, want int, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if r.src.ConsumerCount() == want {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// Two events that overlap on one camera each call StartTemporaryRecording, which
// lands in StartRecording. Without a per-camera session that reference counts
// its callers, the second call attaches a second RecordingConsumer to the same
// source. Both consumers derive the same second-resolution filename, both
// os.Create it (truncating each other), and the path-keyed DB upsert collapses
// them into a single row describing a file that two writers are interleaving.
func TestSegmentRecorder_OverlappingEventsRecordOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rig := newSessionTestRig(t, ctx)

	ctxA, cancelA := context.WithCancel(ctx)
	defer cancelA()
	ctxB, cancelB := context.WithCancel(ctx)
	defer cancelB()

	// Two events on the same camera within the same second.
	rig.sr.StartRecording(ctxA, "front_door", rig.url)
	rig.sr.StartRecording(ctxB, "front_door", rig.url)

	if !rig.waitConsumers(t, 1, 2*time.Second) {
		t.Fatalf("recording never attached exactly one consumer: source has %d", rig.src.ConsumerCount())
	}
	// Give a second consumer time to attach if the bug is present.
	time.Sleep(300 * time.Millisecond)

	if n := rig.src.ConsumerCount(); n != 1 {
		t.Fatalf("source has %d recording consumers for one camera, want 1: two writers share one segment file and truncate each other", n)
	}
	rig.sr.mu.Lock()
	n := len(rig.sr.consumers)
	rig.sr.mu.Unlock()
	if n != 1 {
		t.Fatalf("recorder tracks %d consumers for one camera, want 1", n)
	}

	// Open a segment and confirm exactly one file is being written.
	rig.src.SimulateVideoRTPForTest(&rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: 96, Marker: true, Timestamp: 0, SSRC: 0xABCD},
		Payload: []byte{0x65, 0x88, 0x84, 0x00, 0x01},
	})
	deadline := time.Now().Add(2 * time.Second)
	var open []CurrentSegment
	for time.Now().Before(deadline) {
		open = rig.sr.CurrentSegmentPaths()
		if len(open) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(open) != 1 {
		t.Fatalf("%d open segment files for one camera, want 1: %v", len(open), open)
	}
}

// When the first of two overlapping events ends, recording must continue for
// the second and remain stoppable. The unfixed code overwrote the camera's
// cancel func with the second recorder's, then had the first recorder's
// deferred cleanup delete that entry, so StopRecording silently became a no-op
// and the surviving recorder ran until process exit.
func TestSegmentRecorder_SecondEventKeepsRecordingAndStopStillWorks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rig := newSessionTestRig(t, ctx)

	ctxA, cancelA := context.WithCancel(ctx)
	defer cancelA()
	ctxB, cancelB := context.WithCancel(ctx)
	defer cancelB()

	rig.sr.StartRecording(ctxA, "front_door", rig.url)
	rig.sr.StartRecording(ctxB, "front_door", rig.url)
	if !rig.waitConsumers(t, 1, 2*time.Second) {
		t.Fatalf("recording never attached exactly one consumer: source has %d", rig.src.ConsumerCount())
	}

	// First event ends; the second still holds the camera.
	cancelA()
	time.Sleep(300 * time.Millisecond)
	if n := rig.src.ConsumerCount(); n != 1 {
		t.Fatalf("after the first event ended the camera has %d consumers, want 1 (recording must continue for the second event)", n)
	}

	// The camera must still be stoppable: the API stop path and the retention
	// paths both go through StopRecording.
	rig.sr.StopRecording("front_door")
	if !rig.waitConsumers(t, 0, 3*time.Second) {
		t.Fatalf("StopRecording did not stop the camera: source still has %d consumers", rig.src.ConsumerCount())
	}
}

func TestVideoProgressRestartsGraceOnResume(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	rig := newSessionTestRig(t, ctx)
	defer rig.sr.Wait()
	defer cancel()
	r := &Recorder{segments: rig.sr}
	rig.sr.StartRecording(ctx, "front", rig.url)
	first := r.WrittenVideo()["front"]
	rig.sr.StopRecording("front")
	rig.sr.Wait()
	resume := time.Now()
	rig.sr.StartRecording(ctx, "front", rig.url)
	next := r.WrittenVideo()["front"]
	if first.SessionStart.IsZero() || next.SessionStart.Before(resume) || !next.EndTime.IsZero() {
		t.Fatalf("invalid session boundary %+v -> %+v", first, next)
	}
}

func TestContinuousRecordingStartsActiveSessionsTogether(t *testing.T) {
	rig := newSessionTestRig(t, t.Context())
	defer rig.sr.Wait()
	// Runs from here, so that a slow test disk does not use up the time.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	r := &Recorder{config: config.RecordingConfig{Continuous: true, Path: rig.sr.baseDir}, segments: rig.sr, cameraURLs: map[string]string{"porch": rig.url, "drive": rig.url, "stopped": rig.url}}
	r.StartContinuousRecording(ctx, map[string]bool{"stopped": true})
	active := r.WrittenVideo()
	if len(active) != 2 || active["porch"].SessionStart.IsZero() || active["drive"].SessionStart.IsZero() {
		t.Fatal("expected both active recording sessions before the deadline")
	}
}
