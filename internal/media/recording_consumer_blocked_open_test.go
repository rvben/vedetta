package media

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rvben/vedetta/internal/aac"
	"github.com/rvben/vedetta/internal/rtsp"
)

// openGate stands between the consumer and the recording volume. It can hold
// every open, as macOS does while a volume permission prompt goes unanswered,
// slow them down, or refuse them.
type openGate struct {
	mu       sync.Mutex
	held     chan struct{}
	err      error
	delay    time.Duration
	attempts int
	waiting  int
	most     int // opens that were outstanding at the same time
}

func (g *openGate) open(open func() (*os.Root, error)) (*os.Root, error) {
	g.mu.Lock()
	g.attempts++
	g.waiting++
	g.most = max(g.most, g.waiting)
	held, err, delay := g.held, g.err, g.delay
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.waiting--
		g.mu.Unlock()
	}()
	if held != nil {
		<-held
	}
	time.Sleep(delay)
	if err != nil {
		return nil, err
	}
	return open()
}

func (g *openGate) hold() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.held = make(chan struct{})
}

func (g *openGate) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.held != nil {
		close(g.held)
		g.held = nil
	}
}

func (g *openGate) set(err error, delay time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.err, g.delay = err, delay
}

func (g *openGate) counts() (attempts, most int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.attempts, g.most
}

// blockedOpenRig is a camera and the consumer that records it, on the clock of
// a synctest bubble, so that hours of stream take seconds.
type blockedOpenRig struct {
	t     *testing.T
	rc    *RecordingConsumer
	gate  *openGate
	stub  *segmentRecorderStub
	disk  *DiskSpace
	cache HLSCache
	dir   string

	fps   int
	sent  uint32 // frames sent; each carries its number
	inGOP int    // frames sent since the last keyframe, that one included
	seq   uint16
	ts    uint32
	audio bool
}

const testSegLen = 10 * time.Minute // as in production

func newBlockedOpenRig(t *testing.T, fps int, audio *rtsp.TrackInfo) *blockedOpenRig {
	t.Helper()
	r := &blockedOpenRig{
		t: t, gate: &openGate{}, stub: newSegmentRecorderStub(), disk: testDiskNoFloor(t),
		dir: t.TempDir(), fps: fps, audio: audio != nil,
	}
	r.rc = NewRecordingConsumer(r.dir, "test-cam", testSegLen, recordingSource(reliabilityVideoTrack(), audio), r.disk, r.stub.save)
	r.rc.SetSegmentRemovedHook(r.stub.delete)
	r.rc.SetPlaybackCache(&r.cache)
	openDir := r.rc.openDir
	r.rc.openDir = func() (*os.Root, error) { return r.gate.open(openDir) }
	// The bubble has to end without goroutines, also when a test fails.
	t.Cleanup(func() {
		r.gate.release()
		r.rc.Close()
		time.Sleep(time.Minute)
	})
	return r
}

// play streams for d: a keyframe every two seconds, the rest delta frames.
func (r *blockedOpenRig) play(d time.Duration) {
	r.t.Helper()
	interval := time.Second / time.Duration(r.fps)
	for range int(d / interval) {
		nal := byte(deltaSlice)
		if r.inGOP%(2*r.fps) == 0 {
			nal, r.inGOP = idrSlice, 0
		}
		pkt := h264TestPacket(r.seq, r.ts, nal)
		pkt.Payload = numberedSlice(nal, r.sent)
		r.rc.OnVideoRTP(pkt)
		r.sent++
		r.inGOP++
		r.seq++
		r.ts += uint32(90000 / r.fps)
		if r.audio {
			r.sound(interval)
		} else {
			time.Sleep(interval)
		}
	}
}

// broken streams for d without the last packet of any frame.
func (r *blockedOpenRig) broken(d time.Duration) {
	interval := time.Second / time.Duration(r.fps)
	for range int(d / interval) {
		r.rc.OnVideoRTP(fragmentedFrame(r.seq, r.ts, deltaSlice, 0xEE)[0])
		r.seq += 2
		r.ts += uint32(90000 / r.fps)
		time.Sleep(interval)
	}
	r.inGOP = 0
}

// numberedSlice is a frame that carries its number, in bytes that cannot be
// taken for a start code.
func numberedSlice(nal byte, n uint32) []byte {
	b := []byte{nal, 0x88, 0x84}
	for shift := 28; shift >= 0; shift -= 7 {
		b = append(b, 0x80|byte(n>>shift))
	}
	return b
}

// sliceNumber returns the number a sample ends with.
func sliceNumber(sample []byte) (n uint32) {
	for _, b := range sample[len(sample)-5:] {
		n = n<<7 | uint32(b&0x7f)
	}
	return n
}

// sound sends audio for d, on the clock the video would have.
func (r *blockedOpenRig) sound(d time.Duration) {
	base := uint32((time.Since(rigEpoch)) * 8000 / time.Second)
	for i := range int(d / (20 * time.Millisecond)) {
		at := base + uint32(i*160)
		r.rc.OnAudioRTP(audioTestPacket(uint16(at/160), at))
		time.Sleep(20 * time.Millisecond)
	}
}

// rigEpoch is when a synctest bubble's clock starts.
var rigEpoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// stall sends nothing for d while the camera's clock runs on.
func (r *blockedOpenRig) stall(d time.Duration) {
	time.Sleep(d)
	r.ts += uint32(d * 90000 / time.Second)
}

// disconnect ends the connection a while after the camera's last packet. The
// consumer is idle by then, which it has to be: it would wait for a lock that
// OnDisconnect holds, and the bubble's clock stands still during such a wait.
func (r *blockedOpenRig) disconnect() {
	time.Sleep(time.Second)
	r.settle()
	r.rc.OnDisconnect()
}

// settle waits until the consumer waits for the next packet, so that its state
// can be read. An open it gives up on takes a while.
func (r *blockedOpenRig) settle() {
	for !r.rc.mu.TryLock() {
		time.Sleep(time.Millisecond)
	}
	r.rc.mu.Unlock()
}

func (r *blockedOpenRig) currentPath() string {
	r.settle()
	return r.rc.CurrentSegmentPath()
}

// segments returns the registered segments, oldest first, and fails if the
// directory holds anything else.
func (r *blockedOpenRig) segments() []SegmentInfo {
	r.t.Helper()
	r.stub.mu.Lock()
	var out []SegmentInfo
	for _, info := range r.stub.latest {
		out = append(out, info)
	}
	r.stub.mu.Unlock()
	slices.SortFunc(out, func(a, b SegmentInfo) int { return a.StartTime.Compare(b.StartTime) })
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	var files, rows []string
	for _, e := range entries {
		files = append(files, e.Name())
	}
	for _, info := range out {
		rows = append(rows, filepath.Base(info.Path))
	}
	slices.Sort(files)
	slices.Sort(rows)
	if !slices.Equal(files, rows) {
		r.t.Errorf("the directory holds %v, registered are %v", files, rows)
	}
	return out
}

// recordedFrames returns the numbers of the frames in a segment file, and how
// long its video lasts.
func recordedFrames(t *testing.T, path string) ([]uint32, time.Duration) {
	t.Helper()
	_, parts := recordingParts(t, path)
	var frames []uint32
	var end uint64
	for _, part := range parts {
		for _, tr := range part.Tracks {
			if tr.ID != 1 {
				continue
			}
			end = tr.BaseTime
			for _, s := range tr.Samples {
				frames = append(frames, sliceNumber(s.Payload))
				end += uint64(s.Duration)
			}
		}
	}
	return frames, time.Duration(end) * time.Second / 90000
}

// checkComplete closes the consumer and checks that every frame sent is in
// exactly one segment, in order, that the segments cover the wall time they
// claim, and that each can be played. It returns the segments.
func (r *blockedOpenRig) checkComplete() []SegmentInfo {
	r.t.Helper()
	r.settle()
	r.rc.Close()
	segments := r.segments()
	var next uint32
	for _, info := range segments {
		frames, lasts := recordedFrames(r.t, info.Path)
		for _, n := range frames {
			if n != next {
				r.t.Fatalf("frame %d follows frame %d in %s", n, int(next)-1, filepath.Base(info.Path))
			}
			next++
		}
		if got := info.EndTime.Sub(info.StartTime); (got - lasts).Abs() > time.Millisecond {
			r.t.Errorf("%s is registered for %v and holds %v", filepath.Base(info.Path), got, lasts)
		}
		if info.SizeBytes == 0 {
			r.t.Errorf("%s is registered without a size", filepath.Base(info.Path))
		}
		idx, err := r.cache.playlistIndex(info.Path)
		if err != nil || idx == nil {
			r.t.Fatalf("%s cannot be played: %v", filepath.Base(info.Path), err)
		}
		var played uint64
		for _, frag := range idx.fragments {
			for _, traf := range frag.trafs {
				if traf.trackID == idx.videoID {
					played += uint64(traf.duration)
				}
			}
		}
		if got := time.Duration(played) * time.Second / 90000; got != lasts {
			r.t.Errorf("playback finds %v in %s, which holds %v", got, filepath.Base(info.Path), lasts)
		}
		// The writer leaves the index of a longer file to its readers.
		if len(idx.fragments) <= maxWriterIndexFragments {
			checkPublishedIndex(r.t, &r.cache, info.Path)
		}
	}
	if next != r.sent {
		r.t.Errorf("%d of %d frames were recorded", next, r.sent)
	}
	return segments
}

// checkSoundFollowsVideo checks that sound and picture of a segment resume
// together after every pause, and that the segment has one.
func checkSoundFollowsVideo(t *testing.T, path string) {
	t.Helper()
	enc, err := aac.New(48000, 1)
	if err != nil {
		if os.Getenv("VEDETTA_REQUIRE_AAC") == "1" {
			t.Fatal(err)
		}
		t.Logf("sound not checked: %v", err)
		return
	}
	enc.Close()
	init, parts := recordingParts(t, path)
	scale := make(map[int]float64)
	for _, tr := range init.Tracks {
		scale[tr.ID] = float64(tr.TimeScale)
	}
	resumes := make(map[int][]time.Duration)
	ends := make(map[int]float64)
	for _, part := range parts {
		for _, tr := range part.Tracks {
			start := float64(tr.BaseTime) / scale[tr.ID]
			var lasts float64
			for _, s := range tr.Samples {
				d := float64(s.Duration) / scale[tr.ID]
				if lasts += d; d > 1 {
					resumes[tr.ID] = append(resumes[tr.ID], time.Duration((start+lasts)*float64(time.Second)))
				}
			}
			if end, ok := ends[tr.ID]; ok && start-end > 1 {
				resumes[tr.ID] = append(resumes[tr.ID], time.Duration(start*float64(time.Second)))
			}
			ends[tr.ID] = start + lasts
		}
	}
	if len(resumes) != 2 {
		t.Fatalf("tracks resume at %v; want sound and picture to pause", resumes)
	}
	video, audio := resumes[1], resumes[2]
	if !slices.EqualFunc(video, audio, func(v, a time.Duration) bool { return (v - a).Abs() < 250*time.Millisecond }) {
		t.Errorf("the picture resumes at %v, the sound at %v", video, audio)
	}
	if d := ends[1] - ends[2]; d > 0.25 || d < -0.25 {
		t.Errorf("the picture ends at %.2f s, the sound at %.2f s", ends[1], ends[2])
	}
}

// checkCovered checks that the open segment's row covers the present, which is
// what makes footage of the last minutes findable.
func (r *blockedOpenRig) checkCovered(path string) {
	r.t.Helper()
	if row, ok := r.stub.get(path); !ok || row.EndTime.Before(time.Now()) {
		r.t.Fatalf("at %v the open segment is registered until %v (registered: %v)", time.Now(), row.EndTime, ok)
	}
}

// macOS holds every open on an external volume while a permission prompt goes
// unanswered, and lets files that are already open be written. The recording
// then goes on in the open segment, and segments rotate again afterwards.
func TestRecordingConsumer_BlockedOpenKeepsRecording(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(testSegLen - 5*time.Second)
		first := r.currentPath()
		if first == "" || r.rc.NextFileBlocked() {
			t.Fatalf("before the block: segment %q, blocked %v", first, r.rc.NextFileBlocked())
		}
		r.gate.hold()
		for range 35 {
			r.play(time.Minute)
			if got := r.currentPath(); got != first {
				t.Fatalf("recording went from %s to %q while no file could be opened", first, got)
			}
			if r.rc.Paused() {
				t.Fatal("recording is paused although the open file takes writes")
			}
			if !r.rc.NextFileBlocked() {
				t.Fatal("the blocked open is not reported")
			}
			r.checkCovered(first)
			if written, ok := r.rc.WrittenVideo(); !ok || time.Since(written.EndTime) > 5*time.Second {
				t.Fatalf("the last written video is from %v, now %v", written.EndTime, time.Now())
			}
		}
		if attempts, most := r.gate.counts(); attempts != 2 || most != 1 {
			t.Errorf("%d opens in all and %d at once, want the first segment's and one that waits", attempts, most)
		}

		r.gate.release()
		r.play(10 * time.Second)
		second := r.currentPath()
		if second == first {
			t.Fatal("the segment did not rotate once files could be opened")
		}
		if r.rc.NextFileBlocked() {
			t.Error("the block is still reported after a file was opened")
		}
		r.play(testSegLen + 5*time.Second)
		if got := r.currentPath(); got == second {
			t.Error("the segment after the block did not rotate after its own length")
		}
		if segments := r.checkComplete(); len(segments) != 3 {
			t.Errorf("%d segments, want 3", len(segments))
		}
	})
}

// A timestamp gap ends a segment at once, whatever its length. A camera on
// weak Wi-Fi has one every few minutes, and cannot lose its recording to the
// first of them during a block.
func TestRecordingConsumer_GapWhileOpensAreBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(time.Minute)
		first := r.currentPath()
		r.gate.hold()
		for range 5 {
			r.stall(3 * time.Second)
			r.play(17 * time.Second)
			if got := r.currentPath(); got != first {
				t.Fatalf("recording went from %s to %q at a gap", first, got)
			}
			r.checkCovered(first)
		}
		if attempts, most := r.gate.counts(); attempts != 2 || most != 1 {
			t.Errorf("%d opens in all and %d at once, want the first segment's and one that waits", attempts, most)
		}
		r.gate.release()
		r.play(10 * time.Second)
		if r.currentPath() == first {
			t.Fatal("the segment did not rotate once files could be opened")
		}
		segments := r.checkComplete()
		// The gaps are part of the segment, so its end is where the next starts.
		if len(segments) != 2 || (segments[1].StartTime.Sub(segments[0].EndTime)).Abs() > 100*time.Millisecond {
			t.Errorf("segments %+v, want two that follow each other", segments)
		}
	})
}

// A camera that reconnects during a block finds its segment still open.
func TestRecordingConsumer_ReconnectWhileOpensAreBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(testSegLen - 5*time.Second)
		first := r.currentPath()
		r.gate.hold()
		r.play(time.Minute)
		for range 3 {
			r.settle()
			r.disconnect()
			time.Sleep(8 * time.Second)
			// A new session starts at a keyframe, and at any timestamp.
			r.ts, r.seq, r.inGOP = r.ts+1_234_567_890, r.seq+4321, 0
			r.play(20 * time.Second)
			if got := r.currentPath(); got != first {
				t.Fatalf("recording went from %s to %q at a reconnect", first, got)
			}
		}
		r.gate.release()
		r.play(10 * time.Second)
		if r.currentPath() == first {
			t.Fatal("the segment did not rotate once files could be opened")
		}
		r.checkComplete()
	})
}

// A camera can reconnect before the recorder has found out that no file can be
// opened, up to a segment length after the block started.
func TestRecordingConsumer_ReconnectBeforeTheNextFileIsDue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(time.Minute)
		first := r.currentPath()
		r.gate.hold()
		r.play(time.Minute)
		r.disconnect()
		time.Sleep(8 * time.Second)
		r.ts, r.seq, r.inGOP = r.ts+1_234_567_890, r.seq+4321, 0
		r.play(30 * time.Minute)
		if got := r.currentPath(); got != first {
			t.Fatalf("recording went from %s to %q at a reconnect", first, got)
		}
		r.checkCovered(first)
		if !r.rc.NextFileBlocked() {
			t.Error("the block is not reported")
		}
		r.gate.release()
		r.play(10 * time.Second)
		if r.currentPath() == first {
			t.Fatal("the segment did not rotate once files could be opened")
		}
		if segments := r.checkComplete(); len(segments) != 2 {
			t.Errorf("%d segments, want 2", len(segments))
		}
	})
}

// A disconnect closes the segment at once on a volume that opens files, and
// soon after on one that is slow to.
func TestRecordingConsumer_DisconnectClosesTheSegment(t *testing.T) {
	for name, delay := range map[string]time.Duration{"at once": 0, "slow": 2 * time.Second} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newBlockedOpenRig(t, 10, nil)
				r.play(time.Minute)
				r.gate.set(nil, delay)
				r.disconnect()
				time.Sleep(delay)
				synctest.Wait()
				if got := r.currentPath(); got != "" {
					t.Errorf("%s is still open with the camera gone", got)
				}
				if r.rc.SegmentCreatePending() {
					t.Error("the volume is still waited for")
				}
				if segments := r.checkComplete(); len(segments) != 1 {
					t.Errorf("%d segments, want 1", len(segments))
				}
			})
		})
	}
}

// A camera that is gone when the block ends has nothing more to write, so its
// segment is finished then.
func TestRecordingConsumer_BlockEndsWhileCameraIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(testSegLen - 5*time.Second)
		first := r.currentPath()
		r.gate.hold()
		r.play(time.Minute)
		r.disconnect()
		time.Sleep(time.Hour)
		if r.currentPath() != first {
			t.Fatal("the segment was closed while no other could be opened")
		}
		r.gate.release()
		time.Sleep(time.Second)
		if got := r.currentPath(); got != "" {
			t.Errorf("%s is still open with the camera gone", got)
		}
		if r.rc.NextFileBlocked() {
			t.Error("the block is still reported after it ended")
		}
		if segments := r.checkComplete(); len(segments) != 1 {
			t.Errorf("%d segments, want 1", len(segments))
		}
	})
}

// A volume that refuses to open files at once is asked again now and then.
func TestRecordingConsumer_RefusedOpenKeepsRecording(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(testSegLen - 5*time.Second)
		first := r.currentPath()
		r.gate.set(fs.ErrPermission, 0)
		r.play(5 * time.Minute)
		if got := r.currentPath(); got != first {
			t.Fatalf("recording went from %s to %q while opens were refused", first, got)
		}
		if !r.rc.NextFileBlocked() || r.rc.Paused() {
			t.Errorf("blocked %v, paused %v; want the refusal reported and recording on", r.rc.NextFileBlocked(), r.rc.Paused())
		}
		if attempts, _ := r.gate.counts(); attempts < 10 || attempts > 62 {
			t.Errorf("%d opens in 5 minutes, want one every few seconds", attempts)
		}
		r.gate.set(nil, 0)
		r.play(10 * time.Second)
		if r.currentPath() == first || r.rc.NextFileBlocked() {
			t.Error("the segment did not rotate once files could be opened")
		}
		r.checkComplete()
	})
}

// No open is outstanding when the volume refuses files, so nothing would finish
// the segment of a camera that leaves: that happens at the disconnect.
func TestRecordingConsumer_DisconnectWhileOpensAreRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(testSegLen - 5*time.Second)
		r.gate.set(fs.ErrPermission, 0)
		r.play(time.Minute)
		r.disconnect()
		if got := r.currentPath(); got != "" {
			t.Errorf("%s is still open with the camera gone", got)
		}
		if r.rc.NextFileBlocked() {
			t.Error("the block is still reported without a segment that runs on")
		}
		if segments := r.checkComplete(); len(segments) != 1 {
			t.Errorf("%d segments, want 1", len(segments))
		}
	})
}

// The open file is no recording once its directory is gone.
func TestRecordingConsumer_MissingDirectoryStopsRecording(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(testSegLen - 5*time.Second)
		if err := os.RemoveAll(r.dir); err != nil {
			t.Fatal(err)
		}
		r.play(20 * time.Second)
		r.settle()
		if !r.rc.Paused() || r.rc.NextFileBlocked() {
			t.Errorf("paused %v, blocked %v; want recording paused", r.rc.Paused(), r.rc.NextFileBlocked())
		}
		r.rc.Close()
	})
}

// A volume that is slow to open files, such as a disk that has to spin up,
// gets the time it needs at the second attempt. The recording is complete.
func TestRecordingConsumer_SlowOpenRotatesOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(testSegLen - 5*time.Second)
		first := r.currentPath()
		r.gate.set(nil, 2*time.Second)
		r.play(30 * time.Second)
		if r.currentPath() == first {
			t.Fatal("the segment did not rotate on a slow volume")
		}
		if r.rc.NextFileBlocked() {
			t.Error("a slow volume is reported as blocked")
		}
		if attempts, most := r.gate.counts(); attempts != 3 || most != 1 {
			t.Errorf("%d opens in all and %d at once, want 3 and 1", attempts, most)
		}
		if segments := r.checkComplete(); len(segments) != 2 {
			t.Errorf("%d segments, want 2", len(segments))
		}
	})
}

// A segment that cannot be replaced still leaves the free space the recorder
// keeps. The space can return before the volume does, when another program
// frees some, and recording then goes on in the same file.
func TestRecordingConsumer_LowDiskPausesTheRunOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, &rtsp.TrackInfo{Codec: "PCMA", ClockRate: 8000, ChannelCount: 1, PayloadType: 8})
		r.play(testSegLen - 5*time.Second)
		first := r.currentPath()
		r.gate.hold()
		r.play(time.Minute)
		full := r.sent
		r.disk.SetThreshold(1<<62, nil)
		r.play(5 * time.Second)
		r.settle()
		if !r.rc.Paused() {
			t.Fatal("recording goes on with the disk full")
		}
		size := fileSize(t, first)
		r.play(time.Minute)
		if grown := fileSize(t, first) - size; grown != 0 {
			t.Errorf("the segment grew by %d bytes with the disk full", grown)
		}
		r.disk.SetThreshold(1, nil)
		r.play(diskPauseRetryInterval)
		back := r.sent
		r.play(testSegLen)
		if got := r.currentPath(); got != first || r.rc.Paused() {
			t.Fatalf("segment %q, paused %v; want recording in %s", got, r.rc.Paused(), first)
		}
		r.checkCovered(first)
		r.gate.release()
		r.play(20 * time.Second)
		if got := r.currentPath(); got == "" || got == first {
			t.Errorf("segment %q; want a new one after the block", got)
		}
		r.rc.Close()
		segments := r.segments()
		if len(segments) != 2 {
			t.Fatalf("%d segments, want 2", len(segments))
		}
		before, _ := recordedFrames(t, segments[0].Path)
		after, _ := recordedFrames(t, segments[1].Path)
		frames := append(before, after...)
		var missing int
		for i, n := range frames {
			if want := uint32(i + missing); n != want {
				if missing != 0 || want < full || n > back {
					t.Fatalf("frame %d follows frame %d; the disk was full from %d to %d at the latest", n, int(want)-1, full, back)
				}
				missing = int(n - want)
			}
		}
		if missing == 0 || len(frames)+missing != int(r.sent) {
			t.Errorf("%d frames recorded and %d missing in between, of %d", len(frames), missing, r.sent)
		}
		// The file keeps wall time, so the footage after the pause is found
		// where it happened, and the sound stays with it.
		if got, want := segments[0].EndTime, segments[1].StartTime; got.Sub(want).Abs() > 200*time.Millisecond {
			t.Errorf("the segment ends at %v and the next starts at %v", got, want)
		}
		checkSoundFollowsVideo(t, first)
	})
}

// The disk can be full when the end of the segment comes, or when dropped
// packets end it early, before an open has shown that the volume is blocked.
func TestRecordingConsumer_DiskFullWhenTheNextFileIsDue(t *testing.T) {
	for _, dropped := range []bool{false, true} {
		t.Run(map[bool]string{false: "segment has run its length", true: "packets dropped"}[dropped], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newBlockedOpenRig(t, 10, nil)
				r.play(testSegLen - 5*time.Second)
				first := r.currentPath()
				r.gate.hold()
				r.disk.SetThreshold(1<<62, nil)
				if dropped {
					r.settle()
					r.rc.discontinuous.Store(true)
				}
				r.play(10 * time.Second)
				if got := r.currentPath(); got != first || !r.rc.Paused() {
					t.Fatalf("segment %q, paused %v; want recording paused in %s", got, r.rc.Paused(), first)
				}
				r.disk.SetThreshold(1, nil)
				r.play(diskPauseRetryInterval)
				back := r.sent
				r.play(30 * time.Minute)
				if got := r.currentPath(); got != first || r.rc.Paused() {
					t.Fatalf("segment %q, paused %v; want recording in %s", got, r.rc.Paused(), first)
				}
				r.gate.release()
				r.settle()
				r.rc.Close()
				frames, lasts := recordedFrames(t, first)
				if after := len(frames) - slices.IndexFunc(frames, func(n uint32) bool { return n >= back }); after != int(r.sent-back) {
					t.Errorf("%d frames recorded since the space returned, want %d", after, r.sent-back)
				}
				if want := time.Duration(r.sent) * time.Second / 10; lasts != want {
					t.Errorf("the segment lasts %v after %v", lasts, want)
				}
			})
		})
	}
}

// With the space still short when the volume opens files again, the segment is
// closed, so that it can be cleaned up to make room.
func TestRecordingConsumer_BlockEndsWithTheDiskFull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(testSegLen - 5*time.Second)
		first := r.currentPath()
		r.gate.hold()
		r.play(time.Minute)
		sent := r.sent
		r.disk.SetThreshold(1<<62, nil)
		r.play(5 * time.Second)
		if r.currentPath() != first {
			t.Fatal("the segment was closed while no other could be opened")
		}
		r.gate.release()
		r.play(5 * time.Second)
		if got := r.currentPath(); got != "" {
			t.Fatalf("%s is still open with the disk full", got)
		}
		if !r.rc.Paused() || r.rc.NextFileBlocked() {
			t.Errorf("paused %v, blocked %v; want recording paused", r.rc.Paused(), r.rc.NextFileBlocked())
		}
		r.disk.SetThreshold(1, nil)
		r.play(time.Minute)
		if got := r.currentPath(); got == "" || got == first || r.rc.Paused() {
			t.Errorf("segment %q, paused %v; want a new segment", got, r.rc.Paused())
		}
		r.rc.Close()
		segments := r.segments()
		if len(segments) != 2 {
			t.Fatalf("%d segments, want 2", len(segments))
		}
		if frames, _ := recordedFrames(t, segments[0].Path); len(frames) < int(sent) {
			t.Errorf("the segment holds %d frames, want at least the %d from before the disk was full", len(frames), sent)
		}
	})
}

// A volume that refuses to open files gives no sign when it stops, so a full
// disk ends the segment.
func TestRecordingConsumer_LowDiskWhileOpensAreRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(testSegLen - 5*time.Second)
		r.gate.set(fs.ErrPermission, 0)
		r.play(time.Minute)
		r.disk.SetThreshold(1<<62, nil)
		r.play(5 * time.Second)
		if got := r.currentPath(); got != "" || !r.rc.Paused() || r.rc.NextFileBlocked() {
			t.Errorf("segment %q, paused %v, blocked %v; want recording paused", got, r.rc.Paused(), r.rc.NextFileBlocked())
		}
		r.settle()
		if n := r.rc.writeErrors; n != 0 {
			t.Errorf("the full disk counts as %d write errors", n)
		}
	})
}

// Writes that fail during a block end the recording as they do at any time.
func TestRecordingConsumer_WriteFailureEndsTheRunOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(testSegLen - 5*time.Second)
		first := r.currentPath()
		r.gate.hold()
		r.play(time.Minute)
		r.settle()
		if r.currentPath() != first {
			t.Fatal("the segment did not run on")
		}
		breakWriterFile(t, r.rc.writer)
		r.play(20 * time.Second)
		r.settle()
		if !r.rc.Paused() || r.rc.NextFileBlocked() {
			t.Errorf("paused %v, blocked %v; want recording paused", r.rc.Paused(), r.rc.NextFileBlocked())
		}
		row, ok := r.stub.get(first)
		if _, holds := recordedFrames(t, first); !ok || (row.EndTime.Sub(row.StartTime)-holds).Abs() > time.Millisecond {
			t.Errorf("the segment is registered for %v and holds %v", row.EndTime.Sub(row.StartTime), holds)
		}
		r.gate.release()
		r.play(time.Minute)
		if got := r.currentPath(); got == "" || got == first {
			t.Errorf("recording did not start again after the block: %q", got)
		}
		r.rc.Close()
	})
}

// A segment that ran on can hold hours. A packet that crashes the recorder
// costs the frames in memory, not the file.
func TestRecordingConsumer_PanicKeepsWhatIsOnDisk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, &rtsp.TrackInfo{Codec: "PCMA", ClockRate: 8000, ChannelCount: 1, PayloadType: 8})
		r.play(time.Minute)
		first, sent := r.currentPath(), int(r.sent)
		r.rc.OnVideoRTP(nil)
		synctest.Wait()
		if got := r.currentPath(); got != "" {
			t.Fatalf("%s is still open after a panic", got)
		}
		frames, holds := recordedFrames(t, first)
		if len(frames) < sent-2*2*r.fps || len(frames) >= sent {
			t.Errorf("the file holds %d of %d frames, want all but the last seconds", len(frames), sent)
		}
		row, ok := r.stub.get(first)
		if !ok || r.stub.wasRemoved(first) {
			t.Fatal("the file has no row")
		}
		if got := row.EndTime.Sub(row.StartTime); (got - holds).Abs() > time.Millisecond {
			t.Errorf("the segment is registered for %v and holds %v", got, holds)
		}
		r.play(10 * time.Second)
		if got := r.currentPath(); got == "" || got == first {
			t.Errorf("recording did not go on in a new segment: %q", got)
		}
	})
}

// The next file is open before the segment closes, so a panic during that close
// leaves it with nothing recorded to it. It has to go, or it stays on disk
// without a row.
func TestRecordingConsumer_PanicWhileSwitchingLeavesNoUnknownFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		var opened []*SegmentWriter
		newWriter := r.rc.newWriter
		r.rc.newWriter = func(dir *os.Root, path string, video, audio *rtsp.TrackInfo) (*SegmentWriter, error) {
			w, err := newWriter(dir, path, video, audio)
			opened = append(opened, w)
			return w, err
		}
		panics := 1
		r.rc.onSegment = func(info SegmentInfo) {
			if info.SizeBytes > 0 && panics > 0 {
				panics--
				panic("the segment cannot be registered")
			}
			r.stub.save(info)
		}
		r.play(testSegLen - time.Second)
		first := r.currentPath()
		r.play(time.Minute)
		if panics != 0 || len(opened) != 3 {
			t.Fatalf("%d panics to go and %d files opened, want the panic during the first switch and three files", panics, len(opened))
		}
		if err := opened[1].f.Close(); !errors.Is(err, os.ErrClosed) {
			t.Errorf("the unused file was left open: %v", err)
		}
		if got := r.currentPath(); got == "" || got == first {
			t.Errorf("recording did not go on in a new segment: %q", got)
		}
		r.rc.Close()
		if got := r.segments(); len(got) != 2 {
			t.Errorf("registered are %d segments, want the first and the one after the panic", len(got))
		}
	})
}

// A panic while the finished segment is registered must not leave its row
// without the real end.
func TestRecordingConsumer_PanicWhileRegisteringIsMadeGood(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		panics := 1
		r.rc.onSegment = func(info SegmentInfo) {
			if info.SizeBytes > 0 && panics > 0 {
				panics--
				panic("the segment cannot be registered")
			}
			r.stub.save(info)
		}
		r.play(testSegLen - time.Second)
		first := r.currentPath()
		r.play(time.Minute)
		if got := r.currentPath(); panics != 0 || got == "" || got == first {
			t.Fatalf("%d panics to go, open is %q, want the panic and a new segment", panics, got)
		}
		_, holds := recordedFrames(t, first)
		row, _ := r.stub.get(first)
		if got := row.EndTime.Sub(row.StartTime); row.SizeBytes == 0 || (got-holds).Abs() > time.Millisecond {
			t.Errorf("the segment is registered for %v with %d bytes and holds %v", got, row.SizeBytes, holds)
		}
	})
}

// The end of the segment is registered while a panic is being handled. A panic
// in there as well must not take the process down.
func TestRecordingConsumer_PanicWhileHandlingAPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.rc.onSegment = func(info SegmentInfo) {
			if info.SizeBytes > 0 {
				panic("the segment cannot be registered")
			}
			r.stub.save(info)
		}
		r.play(time.Minute)
		first := r.currentPath()
		r.rc.OnVideoRTP(nil)
		synctest.Wait()
		if got := r.currentPath(); got != "" {
			t.Fatalf("%s is still open after a panic", got)
		}
		r.play(10 * time.Second)
		if got := r.currentPath(); got == "" || got == first {
			t.Errorf("recording did not go on in a new segment: %q", got)
		}
		r.rc.mu.Lock()
		r.rc.onSegment = r.stub.save
		r.rc.mu.Unlock()
	})
}

// Sound alone ends a segment that has run its length, but not while the next
// one cannot be opened.
func TestRecordingConsumer_SoundWithoutVideoWhileOpensAreBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, &rtsp.TrackInfo{Codec: "PCMA", ClockRate: 8000, ChannelCount: 1, PayloadType: 8})
		r.audio = false // the long start needs no sound
		r.play(testSegLen - time.Minute)
		r.audio = true
		r.play(55 * time.Second)
		first := r.currentPath()
		r.gate.hold()
		r.play(time.Minute)
		r.sound(2 * time.Minute)
		r.ts += 120 * 90000
		if got := r.currentPath(); got != first {
			t.Fatalf("recording went from %s to %q while no file could be opened", first, got)
		}
		r.checkCovered(first)
		r.play(20 * time.Second)
		if got := r.currentPath(); got != first {
			t.Fatalf("recording went from %s to %q when the video came back", first, got)
		}
		r.gate.release()
		r.sound(30 * time.Second)
		if got := r.currentPath(); got != "" {
			t.Errorf("sound alone keeps %s open after the block", got)
		}
		r.checkComplete()
	})
}

// The video can stop just before the block starts. The end of the segment is
// then due without a frame that could have opened the next file.
func TestRecordingConsumer_VideoStopsBeforeOpensAreBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, &rtsp.TrackInfo{Codec: "PCMA", ClockRate: 8000, ChannelCount: 1, PayloadType: 8})
		r.play(testSegLen - 5*time.Second)
		first := r.currentPath()
		r.gate.hold()
		r.sound(2 * time.Minute)
		r.ts += 120 * 90000
		if got := r.currentPath(); got != first {
			t.Fatalf("recording went from %s to %q while no file could be opened", first, got)
		}
		r.checkCovered(first)
		r.play(time.Minute)
		if got := r.currentPath(); got != first {
			t.Fatalf("recording went from %s to %q when the video came back", first, got)
		}
		r.gate.release()
		r.play(20 * time.Second)
		if segments := r.checkComplete(); len(segments) != 2 {
			t.Errorf("%d segments, want 2", len(segments))
		}
	})
}

// Pictures can go on without one that decodes. The end of the segment is then
// due, and asked for in vain, without an open that could have shown the block.
func TestRecordingConsumer_NoWholePictureWhileOpensAreBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(testSegLen - 5*time.Second)
		first := r.currentPath()
		r.gate.hold()
		r.broken(2 * time.Minute)
		if got := r.currentPath(); got != first {
			t.Fatalf("recording went from %s to %q while no file could be opened", first, got)
		}
		r.checkCovered(first)
		r.play(time.Minute)
		if got := r.currentPath(); got != first {
			t.Fatalf("recording went from %s to %q when whole pictures came back", first, got)
		}
		r.gate.release()
		r.play(20 * time.Second)
		if segments := r.checkComplete(); len(segments) != 2 {
			t.Errorf("%d segments, want 2", len(segments))
		}
	})
}

// A full queue leaves a hole that a segment is ended at. During a block the
// frames after the hole are worth more than the clean end.
func TestRecordingConsumer_DroppedPacketsWhileOpensAreBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 10, nil)
		r.play(time.Minute)
		first := r.currentPath()
		r.gate.hold()
		for range 3 {
			r.rc.noteDrop()
			r.play(20 * time.Second)
			if got := r.currentPath(); got != first {
				t.Fatalf("recording went from %s to %q at a hole", first, got)
			}
		}
		r.gate.release()
		r.play(10 * time.Second)
		if r.currentPath() == first {
			t.Fatal("the segment did not rotate once files could be opened")
		}
		r.checkComplete()
	})
}

// A prompt can go unanswered for a night. One segment can hold that, and it
// can be played.
func TestRecordingConsumer_BlockForHours(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBlockedOpenRig(t, 1, nil)
		r.play(testSegLen - 5*time.Second)
		r.gate.hold()
		r.play(9*time.Hour + 36*time.Minute)
		r.gate.release()
		r.play(10 * time.Second)
		segments := r.checkComplete()
		if len(segments) != 2 {
			t.Fatalf("%d segments, want 2", len(segments))
		}
		if got := segments[0].EndTime.Sub(segments[0].StartTime); got < 9*time.Hour+45*time.Minute {
			t.Errorf("the segment covers %v", got)
		}
		if segments[1].StartTime.Sub(segments[0].EndTime).Abs() > 100*time.Millisecond {
			t.Errorf("the segment ends at %v and the next starts at %v", segments[0].EndTime, segments[1].StartTime)
		}
	})
}
