package media

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/rtsp"
)

// diskPauseRetryInterval is how often a paused consumer retries the disk check.
const diskPauseRetryInterval = 30 * time.Second

// dropLogInterval rate-limits the warning about dropped packets. A volume slow
// enough to overrun the queue overruns it thousands of times a minute.
const dropLogInterval = time.Minute

// dropRotateInterval bounds how often a packet-drop gap may rotate the segment.
// The same slow volume that overruns the queue keeps overrunning it, so the
// discontinuity marker is raised again between consecutive packets; rotating on
// each one would create and immediately delete a segment (and its DB row) per
// packet, which costs far more than the hole it is trying to isolate. Beyond
// the first rotation the stream is understood to be degraded, and the drop
// counter is what reports it.
//
// The bound is on the rotation rate, not on one storm, so a second and
// unrelated gap inside the window is spliced into the open segment instead of
// being isolated. That is the accepted cost rather than an oversight: telling
// an unrelated gap from a continuing one means rotating on drops that arrive
// after a quiet run, which is precisely a rotation sooner than this interval,
// and the rate bound is the only thing stopping a degraded volume from
// producing a file and a DB row per packet. A splice costs artifacts until the
// next keyframe; unbounded rotation costs the recording.
const dropRotateInterval = 5 * time.Second

// segmentWriterCreateTimeout bounds segment-file creation. A stalled storage
// volume makes os.Create block forever in the kernel; without this bound the
// single processLoop goroutine wedges under rc.mu and recording never
// recovers, even after the volume comes back. On timeout the create is
// abandoned and surfaced as a write error so the existing pause/resume path
// takes over and recording self-heals once I/O succeeds again.
const segmentWriterCreateTimeout = 5 * time.Second

// SegmentInfo is passed to the OnSegmentDone callback when a segment is completed.
type SegmentInfo struct {
	Camera    string
	Path      string
	StartTime time.Time
	EndTime   time.Time
	SizeBytes int64
}

// recordingQueueDepth bounds the packets waiting for processLoop. A full queue
// drops; a half-full one wakes the loop without waiting for the next frame.
const recordingQueueDepth = 512

// recordingBackstopInterval is how long after its last wake-up processLoop
// looks at the queue again, and so the longest a queued packet waits. A variable so tests can take the
// backstop out of the picture; each consumer reads it once, when it is built.
// rotationKeyframeGrace bounds how far a segment outlasts its configured
// length while it waits for a keyframe to end on. Camera keyframe intervals
// are a few seconds at most; a stream that exceeds this is cut mid-GOP, which
// loses the frames up to its next keyframe.
const rotationKeyframeGrace = 10 * time.Second

var recordingBackstopInterval = 100 * time.Millisecond

type rtpMsg struct {
	received time.Time
	pkt      *rtp.Packet
	video    bool
}

// RecordingConsumer implements rtsp.Consumer and writes RTP packets to fMP4 segments.
// Packets are buffered via a channel so the RTSP reader goroutine is never blocked.
type RecordingConsumer struct {
	written   atomic.Pointer[SegmentInfo]
	camera    string
	segLen    time.Duration
	source    *rtsp.Source
	hasVideo  bool
	onSegment func(SegmentInfo)
	segDir    string
	disk      *DiskSpace
	playback  *HLSCache

	// onSegmentRemoved retracts the DB row written when a segment file was
	// created, for the paths that delete the file again.
	onSegmentRemoved func(path string)

	// pktCh is never closed. rtsp.Source fans out synchronously on its
	// connection goroutine, so a sender can already be past the closed check
	// when Close runs; closing the channel under it would crash the process
	// with "send on closed channel". processLoop is stopped via stop instead,
	// and late sends land harmlessly in the buffer.
	pktCh chan rtpMsg
	// wake tells processLoop that the queue is worth draining. A frame's
	// packets arrive within a millisecond of each other and the frame cannot
	// be written before the next one starts, so the loop is woken once per
	// frame instead of once per packet.
	wake chan struct{}
	// lastVideoTS is one more than the RTP timestamp of the last queued video
	// packet, zero before the first. A packet with another timestamp starts a
	// new frame.
	lastVideoTS atomic.Uint64
	// idle is set while processLoop waits with its backstop timer stopped,
	// which it does once the queue has stayed empty for a whole interval.
	// Any packet queued then wakes the loop, which arms the timer again.
	idle atomic.Bool
	// drainMu is held while the queue is emptied, so packets are dispatched
	// in arrival order whichever goroutine drains. Taken before mu.
	drainMu sync.Mutex
	stop    chan struct{}
	done    chan struct{}
	closed  atomic.Bool

	// The directory stays open until finalization so a changed mount
	// cannot redirect the writer's stat or removal to an unrelated file.
	openDir   func() (*os.Root, error)
	writerDir *os.Root
	newWriter func(*os.Root, string, *rtsp.TrackInfo, *rtsp.TrackInfo) (*SegmentWriter, error)
	// keyframeGrace is how long past its length a segment waits for a
	// keyframe to end on.
	keyframeGrace time.Duration
	// createTimeout bounds one newWriter call. Defaults to
	// segmentWriterCreateTimeout; lowered by tests.
	createTimeout time.Duration
	// createPending is true while a newWriter call is still outstanding after
	// its timeout. Only one may be in flight per consumer.
	createPending  atomic.Bool
	createTimedOut bool

	// droppedPackets counts packets the nonblocking queue could not accept.
	droppedPackets atomic.Int64
	// discontinuous is set when a packet was dropped and cleared once the
	// segment has been closed at that discontinuity.
	discontinuous atomic.Bool
	// lastDropLog is the unix nano timestamp of the last drop warning.
	lastDropLog atomic.Int64
	// lastDropRotate is when a drop last rotated the segment. Guarded by mu.
	lastDropRotate time.Time

	mu          sync.Mutex
	writer      *SegmentWriter
	segPath     string
	currentPath string // path of the segment currently being written; "" when closed
	segStart    time.Time
	// videoTS is the RTP timestamp of the last video packet processed, and
	// haveVideoTS whether there is one.
	videoTS         uint32
	haveVideoTS     bool
	lastSegBase     string // timestamp base of the last segment filename
	segDupCount     int    // disambiguates same-second rotations (gap rotation is instant)
	paused          bool
	audioError      atomic.Pointer[string]
	pausedAtomic    atomic.Bool // lock-free read for external status checks
	pausedSince     time.Time
	lastDiskWarning time.Time
	writeErrors     int
	outage          writeOutage
	// outageFlushed is how much media the open segment had taken when its
	// last write failed. Media beyond it is a write that succeeded since.
	outageFlushed time.Duration
}

// NewRecordingConsumer creates a consumer that records to rotating fMP4 segments.
// onSegment is called when each segment completes (for DB registration).
func NewRecordingConsumer(segDir, camera string, segLen time.Duration, source *rtsp.Source, disk *DiskSpace, onSegment func(SegmentInfo)) *RecordingConsumer {
	if err := os.MkdirAll(segDir, 0o755); err != nil {
		slog.Error("failed to create segment directory", "camera", camera, "error", err)
	}

	rc := &RecordingConsumer{
		camera:    camera,
		segLen:    segLen,
		source:    source,
		hasVideo:  source.VideoTrack() != nil,
		onSegment: onSegment,
		segDir:    segDir,
		disk:      disk,
		pktCh:     make(chan rtpMsg, recordingQueueDepth),
		wake:      make(chan struct{}, 1),
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
		openDir:   func() (*os.Root, error) { return os.OpenRoot(segDir) },
		newWriter: func(dir *os.Root, path string, video, audio *rtsp.TrackInfo) (*SegmentWriter, error) {
			f, err := dir.Create(filepath.Base(path))
			if err != nil {
				return nil, err
			}
			return newSegmentWriter(dir, f, path, video, audio)
		},
		keyframeGrace: rotationKeyframeGrace,

		createTimeout: segmentWriterCreateTimeout,
	}

	go rc.processLoop(recordingBackstopInterval)

	return rc
}

// Paused returns true if recording is paused due to low disk space.
// Uses an atomic load to avoid blocking on the processing mutex.
func (rc *RecordingConsumer) Paused() bool {
	return rc.pausedAtomic.Load()
}

// SetSegmentDirectory supplies the verified directory for each new file.
// Set it before attaching the consumer to its source. Opening the directory
// shares the writer's timeout and limit of one outstanding create.
func (rc *RecordingConsumer) SetSegmentDirectory(open func() (*os.Root, error)) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.openDir = open
}

// SetPlaybackCache shares completed fragment metadata with playback and
// timeline previews. Set it before attaching the consumer to its source.
func (rc *RecordingConsumer) SetPlaybackCache(cache *HLSCache) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.playback = cache
}

// SetSegmentRemovedHook registers a callback invoked with the path of a segment
// file the consumer deletes after having registered it. The segment row is
// written as soon as the file is created, so every removal path has to retract
// it or the DB keeps pointing at a file that no longer exists.
func (rc *RecordingConsumer) SetSegmentRemovedHook(fn func(path string)) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.onSegmentRemoved = fn
}

// DroppedPackets returns the number of RTP packets this consumer could not
// queue. The queue is deliberately nonblocking, so a slow volume drops packets
// rather than stalling the RTSP reader; a nonzero and growing count is the
// signal that recorded video has holes.
func (rc *RecordingConsumer) DroppedPackets() int64 {
	return rc.droppedPackets.Load()
}

// SegmentCreatePending reports whether a segment-file creation is still
// outstanding after having timed out, which means the storage volume is wedged
// in the kernel. Recording stays paused and skips further create attempts while
// this holds.
func (rc *RecordingConsumer) SegmentCreatePending() bool {
	return rc.createPending.Load()
}

// OnVideoRTP enqueues a video RTP packet for async processing. The first
// packet of a frame wakes processLoop, which then writes the frame before it.
func (rc *RecordingConsumer) OnVideoRTP(pkt *rtp.Packet) {
	if rc.closed.Load() {
		return
	}
	select {
	case rc.pktCh <- rtpMsg{pkt: pkt, video: true, received: time.Now()}:
	default:
		rc.noteDrop()
		return
	}
	newFrame := true
	if pkt != nil {
		ts := uint64(pkt.Timestamp) + 1
		newFrame = rc.lastVideoTS.Swap(ts) != ts
	}
	if newFrame || len(rc.pktCh) >= recordingQueueDepth/2 || rc.idle.Load() {
		rc.signal()
	}
}

// OnAudioRTP enqueues an audio RTP packet for async processing. Audio rides
// along with the next video frame; without a video track every packet wakes
// processLoop.
func (rc *RecordingConsumer) OnAudioRTP(pkt *rtp.Packet) {
	if rc.closed.Load() {
		return
	}
	select {
	case rc.pktCh <- rtpMsg{pkt: pkt, video: false}:
	default:
		rc.noteDrop()
		return
	}
	if !rc.hasVideo || len(rc.pktCh) >= recordingQueueDepth/2 || rc.idle.Load() {
		rc.signal()
	}
}

// signal wakes processLoop without blocking. One pending wake is enough: the
// loop drains the whole queue each time.
func (rc *RecordingConsumer) signal() {
	select {
	case rc.wake <- struct{}{}:
	default:
	}
}

// noteDrop records a packet the queue could not accept. The queue stays
// nonblocking on purpose: rtsp.Source fans out synchronously on its connection
// goroutine, so blocking here would stall the reader for every consumer on that
// source. The drop is therefore not preventable at this point, but it must not
// be silent. It is counted, warned about at a bounded rate, and marked so the
// segment is closed at the discontinuity instead of writing a hole into the
// middle of a file that still claims to be continuous (the decode errors that
// follow a hole are swallowed by the writer, so the gap has no other tell).
func (rc *RecordingConsumer) noteDrop() {
	total := rc.droppedPackets.Add(1)
	rc.discontinuous.Store(true)

	now := time.Now().UnixNano()
	last := rc.lastDropLog.Load()
	if now-last >= int64(dropLogInterval) && rc.lastDropLog.CompareAndSwap(last, now) {
		slog.Warn("recording queue full, dropping packets",
			"camera", rc.camera, "dropped_total", total)
	}
}

// OnDisconnect is called when the RTSP source disconnects. The packets still
// queued belong to the segment being closed (the rest of its last frame and
// the audio beside it), so they are written first; left for processLoop they
// would open a new segment that starts in the middle of a frame.
func (rc *RecordingConsumer) OnDisconnect() {
	rc.drainMu.Lock()
	defer rc.drainMu.Unlock()
	rc.drainLocked()

	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.closeCurrentSegment()
}

// Close finalizes the current segment and stops the processing goroutine.
// It is idempotent: repeated calls (teardown plus an OnDisconnect-driven path)
// return without touching the already-finalized state.
func (rc *RecordingConsumer) Close() {
	if !rc.closed.CompareAndSwap(false, true) {
		return
	}
	close(rc.stop)
	<-rc.done // wait for processLoop to finish

	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.closeCurrentSegment()
}

func (rc *RecordingConsumer) processLoop(backstopInterval time.Duration) {
	defer close(rc.done)

	// The backstop bounds how long a queued packet waits when no new frame
	// arrives to wake the loop: audio while the video has stalled, or the
	// tail of the last frame before a stream stops. Each wake-up pushes it
	// back, so it stays silent while frames keep arriving, and it fires only
	// once after the last wake-up, so a camera that sends nothing costs
	// nothing.
	backstop := time.NewTimer(backstopInterval)
	defer backstop.Stop()

	for {
		select {
		case <-rc.wake:
			rc.idle.Store(false)
			rc.drain()
			backstop.Reset(backstopInterval)
		case <-backstop.C:
			rc.goIdle()
		case <-rc.stop:
			// Drain what is already queued so the final GOP is written
			// before the segment is finalized, then stop.
			rc.drain()
			return
		}
	}
}

// goIdle marks the loop idle, so that from here on any packet wakes it. A
// packet queued before the mark did not see it, so the loop wakes itself for
// whatever is waiting now.
func (rc *RecordingConsumer) goIdle() {
	rc.drainMu.Lock()
	defer rc.drainMu.Unlock()
	rc.idle.Store(true)
	if len(rc.pktCh) > 0 {
		rc.signal()
	}
}

// drain processes every queued packet.
func (rc *RecordingConsumer) drain() {
	rc.drainMu.Lock()
	defer rc.drainMu.Unlock()
	rc.drainLocked()
}

// drainLocked is drain for a caller that holds drainMu.
func (rc *RecordingConsumer) drainLocked() {
	for {
		select {
		case msg := <-rc.pktCh:
			rc.dispatch(msg)
		default:
			return
		}
	}
}

// dispatch processes a single packet. A corrupt or malformed stream can make
// the H264 depacketize/decode/mux path panic; recovering per-packet keeps the
// processLoop goroutine alive so one bad packet degrades this camera's
// recording instead of taking the whole process down. The recover runs while
// rc.mu is still held (its deferred Unlock is registered first, so it runs
// last), allowing the poisoned segment writer to be discarded safely; the next
// packet then starts a fresh segment.
func (rc *RecordingConsumer) dispatch(msg rtpMsg) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("recovered from panic while processing packet",
				"camera", rc.camera,
				"panic", r,
				"stack", string(debug.Stack()),
			)
			rc.discardWriterAfterPanic()
		}
	}()

	if rc.paused {
		rc.handlePaused()
		if rc.paused {
			return
		}
	}
	if rc.discontinuous.Swap(false) {
		rc.rotateAtDiscontinuity()
	}
	if msg.video {
		if msg.received.IsZero() {
			msg.received = time.Now()
		}
		rc.processVideo(msg.pkt, msg.received)
	} else {
		rc.processAudio(msg.pkt)
	}
}

// rotateAtDiscontinuity closes the open segment at a packet-drop gap so the
// file ends at the last frame actually written and the next one starts from a
// keyframe, rather than splicing post-gap frames onto a reference frame they
// were not coded against. Two conditions bound it, because the marker is
// raised once per dropped packet and cleared once per processed packet: a
// segment holding no media yet has nothing to splice onto and is already where
// the next one would start, and beyond dropRotateInterval the rotation buys
// less than the churn it costs. Called with rc.mu held.
func (rc *RecordingConsumer) rotateAtDiscontinuity() {
	if rc.writer == nil || !rc.writer.HasMedia() {
		return
	}
	if !rc.lastDropRotate.IsZero() && time.Since(rc.lastDropRotate) < dropRotateInterval {
		return
	}
	rc.lastDropRotate = time.Now()
	slog.Warn("closing segment at a packet-drop discontinuity",
		"camera", rc.camera, "path", rc.segPath,
		"dropped_total", rc.droppedPackets.Load())
	rc.closeCurrentSegment()
}

// discardWriterAfterPanic drops the current segment writer after a panic so a
// half-updated GOP buffer can't trigger repeated panics. Called with rc.mu
// held. The partial segment file is best-effort closed and removed.
func (rc *RecordingConsumer) discardWriterAfterPanic() {
	if rc.writer == nil {
		return
	}
	defer rc.writerDir.Close()
	_, _ = rc.writer.Close()
	rc.removeSegment()
	rc.writer = nil
	rc.currentPath = ""
}

// removeSegment deletes a segment file and retracts the row registered for it
// when the file was created. Both have to go together: the row is written at
// creation time so the segment is queryable before it rotates, so a removal
// that only unlinks the file leaves the DB pointing at a path that no longer
// exists, which fails every clip extraction over that range and is never
// reclaimed by retention. Called with rc.mu held.
func (rc *RecordingConsumer) removeSegment() {
	if rc.segPath == "" {
		return
	}
	if err := rc.writerDir.Remove(filepath.Base(rc.segPath)); err != nil && !os.IsNotExist(err) {
		slog.Warn("failed to remove segment file",
			"camera", rc.camera, "path", rc.segPath, "error", err)
		return
	}
	if rc.onSegmentRemoved != nil {
		rc.onSegmentRemoved(rc.segPath)
	}
}

// handlePaused checks if disk space has recovered. Called with mu held.
func (rc *RecordingConsumer) handlePaused() {
	// A completed late open is an immediate reason to recheck the drive.
	// While the syscall is blocked, leave the recorder visibly paused.
	if rc.createTimedOut {
		if rc.createPending.Load() {
			return
		}
		rc.createTimedOut = false
	} else if time.Since(rc.pausedSince) < diskPauseRetryInterval {
		return
	}

	avail := rc.disk.Available()
	threshold := rc.disk.MinRequired()
	if avail < threshold {
		rc.pausedSince = time.Now()
		if time.Since(rc.lastDiskWarning) > time.Minute {
			slog.Warn("recording still paused, disk space low",
				"camera", rc.camera,
				"available_mb", avail/(1024*1024),
				"required_mb", threshold/(1024*1024),
			)
			rc.lastDiskWarning = time.Now()
		}
		return
	}

	// After a pause for write failures this is a retry, and whether recording
	// resumed is known only once a write succeeds.
	if !rc.outage.paused {
		slog.Info("recording resumed, disk space recovered",
			"camera", rc.camera,
			"available_mb", avail/(1024*1024),
		)
	}
	rc.paused = false
	rc.pausedAtomic.Store(false)
	rc.writeErrors = 0
}

func (rc *RecordingConsumer) processVideo(pkt *rtp.Packet, received time.Time) {
	defer rc.updateAudioError()

	// A segment that has run its length is ended on a frame boundary, where
	// the first packet of the next frame arrives, so no frame is split
	// between two files.
	if pkt != nil {
		if rc.haveVideoTS && pkt.Timestamp != rc.videoTS {
			rc.maybeRotate()
		}
		rc.videoTS, rc.haveVideoTS = pkt.Timestamp, true
	}
	if err := rc.ensureSegment(); err != nil {
		rc.handleWriteError(err)
		return
	}

	err := rc.writer.writeVideoAt(pkt, received)
	if errors.Is(err, ErrSegmentSplit) {
		// The writer ended the segment because it has run its length, and
		// withheld the keyframe it ended on. That keyframe opens the next
		// file, so the two segments are contiguous and each starts decodable.
		// The new segment starts when that keyframe arrived, and the carry
		// brings pkt along.
		carry := rc.writer.TakeCarry()
		if rc.closeCurrentSegment() {
			rc.mediaWritten()
		}
		if err := rc.openSegment(carry.Received()); err != nil {
			rc.handleWriteError(err)
			return
		}
		err = rc.writer.WriteCarry(carry)
	}
	if errors.Is(err, ErrTimestampGap) {
		// The stream stalled (or its clock jumped) mid-segment without an
		// RTSP disconnect. Close the segment at its honest end and start a
		// fresh file so wall time and media time stay 1:1 within every
		// segment; the DB then records the coverage gap instead of papering
		// over it. The fresh writer takes over the depacketizer, which holds
		// every packet so far of the first frame after the gap, and waits
		// for a keyframe as usual. The last frame before the gap may have
		// failed to reach the old file; that failure is a write error like any
		// other and is handled once the new segment is open.
		slog.Warn("video timestamp gap, rotating segment",
			"camera", rc.camera, "path", rc.segPath)
		writeErr := errorsOtherThan(err, ErrTimestampGap)
		carry := rc.writer.TakeCarry()
		if rc.closeCurrentSegment() {
			rc.mediaWritten()
		}
		if err := rc.openSegment(carry.Received()); err != nil {
			rc.handleWriteError(err)
			return
		}
		err = errors.Join(writeErr, rc.writer.WriteCarry(carry))
	}
	if err != nil {
		rc.handleWriteError(err)
		return
	}

	// The writer buffers a GOP before it writes one, so during an outage a
	// packet it accepted says nothing about the volume. The outage is over
	// once the file holds more media than when the last write failed.
	if rc.outage.ongoing() && rc.writer.FlushedDuration() <= rc.outageFlushed {
		return
	}
	rc.mediaWritten()
}

// mediaWritten records that media reached a segment file, which ends a write
// outage. Called with mu held.
func (rc *RecordingConsumer) mediaWritten() {
	rc.writeErrors = 0
	if lasted, wasPaused := rc.outage.recovered(time.Now()); wasPaused {
		slog.Info("recording resumed, writes succeed again",
			"camera", rc.camera, "outage", lasted.Round(time.Second))
	}
}

// errorsOtherThan returns what err reports besides sentinel: nil when err is
// the sentinel alone, and the remaining errors when it joins the sentinel with
// others.
func errorsOtherThan(err, sentinel error) error {
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return nil
	}
	var rest []error
	for _, e := range joined.Unwrap() {
		if !errors.Is(e, sentinel) {
			rest = append(rest, e)
		}
	}
	return errors.Join(rest...)
}

func (rc *RecordingConsumer) processAudio(pkt *rtp.Packet) {
	if rc.writer == nil {
		return
	}
	// A segment is ended where a video frame starts. One that is still open
	// two grace periods past its length has had no such frame, so the video
	// has stopped, and audio alone must not keep the file growing. The next
	// video packet opens a new segment.
	if time.Since(rc.segStart) >= rc.segLen+2*rc.keyframeGrace {
		rc.closeCurrentSegment()
		return
	}

	if err := rc.writer.WriteAudio(pkt); err != nil {
		rc.handleWriteError(err)
	}
	rc.updateAudioError()
}

// handleWriteError handles write failures. On repeated errors (likely disk full),
// it closes the segment and pauses recording. An outage that outlasts its
// first pause is logged at intervals, not at every retry. Called with mu held.
func (rc *RecordingConsumer) handleWriteError(err error) {
	rc.writeErrors++
	now := time.Now()
	rc.outageFlushed = 0
	if rc.writer != nil {
		rc.outageFlushed = rc.writer.FlushedDuration()
	}

	if rc.writeErrors >= 3 {
		if report, unreported := rc.outage.pause(now); report {
			slog.Error("repeated write failures, pausing recording",
				"camera", rc.camera,
				"error", err,
				"consecutive_errors", rc.writeErrors,
				"failing_for", now.Sub(rc.outage.since).Round(time.Second),
				"retries_since_last_report", unreported,
			)
		}
		rc.closeCurrentSegment()
		rc.outageFlushed = 0
		rc.paused = true
		rc.pausedAtomic.Store(true)
		rc.pausedSince = time.Now()
		rc.lastDiskWarning = time.Now()
		return
	}

	if rc.outage.failure(now) {
		slog.Error("write failed", "camera", rc.camera, "error", err)
	}
}

func (rc *RecordingConsumer) ensureSegment() error {
	if rc.writer != nil {
		return nil
	}
	return rc.openSegment(time.Now())
}

// openSegment starts a segment whose first frame arrived at start. Called
// with mu held and no segment open.
func (rc *RecordingConsumer) openSegment(start time.Time) error {
	// A create that timed out is still wedged in the kernel, holding two
	// goroutines: the one blocked in os.Create and the one waiting to reap it.
	// Recording retries every diskPauseRetryInterval for as long as the volume
	// is out, so starting a fresh attempt each time makes that leak unbounded.
	// One outstanding create is enough to tell whether the volume has come
	// back.
	if rc.createPending.Load() {
		return fmt.Errorf("segment writer creation still outstanding after %s (stalled volume)", rc.createTimeout)
	}
	rc.createTimedOut = false

	// Check disk space before creating a new segment
	avail := rc.disk.Available()
	threshold := rc.disk.MinRequired()
	if avail < threshold {
		if time.Since(rc.lastDiskWarning) > time.Minute {
			slog.Warn("recording paused, insufficient disk space",
				"camera", rc.camera,
				"available_mb", avail/(1024*1024),
				"required_mb", threshold/(1024*1024),
			)
			rc.lastDiskWarning = time.Now()
		}
		rc.paused = true
		rc.pausedAtomic.Store(true)
		rc.pausedSince = time.Now()
		return fmt.Errorf("insufficient disk space: %d MB available", avail/(1024*1024))
	}

	rc.segStart = start
	// Filenames have second resolution; a gap rotation can open the next
	// segment within the same second, which would silently truncate the file
	// just closed. Suffix same-second names with a counter (no Stat: a probe
	// on a stalled volume would hang the processLoop, see
	// segmentWriterCreateTimeout).
	base := start.Format("2006-01-02_15-04-05")
	if base == rc.lastSegBase {
		rc.segDupCount++
		base = fmt.Sprintf("%s_%d", base, rc.segDupCount)
	} else {
		rc.lastSegBase = base
		rc.segDupCount = 0
	}
	rc.segPath = filepath.Join(rc.segDir, base+".mp4")

	type writerResult struct {
		dir *os.Root
		w   *SegmentWriter
		err error
	}
	path := rc.segPath
	resultCh := make(chan writerResult, 1)
	rc.createPending.Store(true)
	// A writer can open long after attachment, across a reconnect or a
	// timestamp gap. Include parameters learned since the previous file.
	video, audio := rc.source.Tracks()
	openDir := rc.openDir
	go func() {
		dir, err := openDir()
		if err != nil {
			resultCh <- writerResult{err: err}
			return
		}
		w, err := rc.newWriter(dir, path, video, audio)
		if err != nil || w == nil {
			dir.Close()
			if err == nil {
				err = errors.New("no segment writer")
			}
			resultCh <- writerResult{err: err}
			return
		}
		resultCh <- writerResult{dir: dir, w: w}
	}()

	select {
	case res := <-resultCh:
		rc.createPending.Store(false)
		if res.err != nil {
			return fmt.Errorf("create segment writer: %w", res.err)
		}
		rc.writerDir = res.dir
		rc.writer = res.w
		rc.writer.playback = rc.playback
		rc.writer.onVideoFlush = func(start, end time.Time) {
			rc.written.Store(&SegmentInfo{Camera: rc.camera, Path: path, StartTime: start, EndTime: end})
		}
		rc.updateAudioError()
	case <-time.After(rc.createTimeout):
		rc.createTimedOut = true
		// Stalled volume: os.Create is wedged in the kernel and will not
		// return until the device errors or recovers. Abandon it (one
		// orphaned goroutine, freed when the syscall finally fails) and
		// surface a write error so handleWriteError pauses recording; the
		// pause/resume path then retries and self-heals once I/O works.
		// createPending stays set until this reaper runs, so the retries do
		// not stack up more stranded goroutines behind the same wedge.
		go func() {
			defer rc.createPending.Store(false)
			res := <-resultCh
			if res.err == nil && res.w != nil {
				_, _ = res.w.Close()
				_ = res.dir.Remove(filepath.Base(path))
				res.dir.Close()
			}
		}()
		return fmt.Errorf("segment writer creation timed out after %s (stalled volume)", rc.createTimeout)
	}
	rc.currentPath = rc.segPath

	slog.Debug("started new segment", "camera", rc.camera, "path", rc.segPath)

	// Register segment in DB immediately so it's queryable before rotation.
	// The projected end is the latest the segment can run: its length plus the
	// wait for a keyframe. closeCurrentSegment replaces it with actual values.
	if rc.onSegment != nil {
		rc.onSegment(SegmentInfo{
			Camera:    rc.camera,
			Path:      rc.segPath,
			StartTime: rc.segStart,
			EndTime:   rc.segStart.Add(rc.segLen + rc.keyframeGrace),
			SizeBytes: 0,
		})
	}

	return nil
}

// maybeRotate ends a segment that has run its length. A new file can only
// start at a keyframe, so the segment runs on until the stream's next one and
// the writer splits there (ErrSegmentSplit); closing at once would lose every
// frame up to that keyframe. A stream that sends none within
// rotationKeyframeGrace is split at its next frame instead. A writer that
// cannot split is closed here, and so is one that was asked to and has not
// completed a frame in a second grace period: its video no longer decodes,
// and audio alone would keep the file growing.
func (rc *RecordingConsumer) maybeRotate() {
	if rc.writer == nil {
		return
	}
	over := time.Since(rc.segStart) - rc.segLen
	if over < 0 {
		return
	}
	switch {
	case over < rc.keyframeGrace:
		if rc.writer.SplitAtNextKeyframe() {
			return
		}
	case over < 2*rc.keyframeGrace:
		if rc.writer.SplitAtNextFrame() {
			return
		}
	}
	rc.closeCurrentSegment()
}

// closeCurrentSegment ends the open segment and registers what it holds. It
// reports whether the segment closed cleanly with media in it, which is proof
// that the volume takes writes: the close flushes the frames the writer still
// buffered.
func (rc *RecordingConsumer) closeCurrentSegment() (wroteMedia bool) {
	if rc.writer == nil {
		return false
	}

	defer rc.writerDir.Close()
	duration, closeErr := rc.writer.Close()
	rc.updateAudioError()
	// Honest times: the writer's first sample (the keyframe that opened the
	// file, media tick 0) plus the media duration actually written. The
	// projected record from ensureSegment used file-creation time and the
	// nominal segment length; this upsert corrects both.
	start := rc.writer.StartTime()
	if closeErr != nil {
		// The final flush failed, so every sample since the last successful
		// flush is gone. Trim the segment to the media that actually reached
		// the file instead of registering coverage this file does not have:
		// playback of the tail would run off the end, and the gap would be
		// invisible to every query.
		durable := rc.writer.FlushedDuration()
		slog.Error("close segment failed, trimming to the last durable part",
			"camera", rc.camera, "path", rc.segPath, "error", closeErr,
			"written", duration.Round(time.Millisecond),
			"durable", durable.Round(time.Millisecond))
		duration = durable
	}

	info, statErr := rc.writerDir.Stat(filepath.Base(rc.segPath))
	switch {
	case statErr != nil && !errors.Is(statErr, os.ErrNotExist):
		slog.Warn("cannot verify closed segment", "camera", rc.camera, "path", rc.segPath, "error", statErr)
	case statErr != nil || info.Size() == 0:
		rc.removeSegment()
	case closeErr != nil && duration == 0:
		// Nothing survived the failed flush: the file holds at most an init
		// segment, which carries no media.
		rc.removeSegment()
	default:
		if rc.onSegment != nil {
			rc.onSegment(SegmentInfo{
				Camera:    rc.camera,
				Path:      rc.segPath,
				StartTime: start,
				EndTime:   start.Add(duration),
				SizeBytes: info.Size(),
			})
		}
		slog.Debug("segment completed", "camera", rc.camera, "path", rc.segPath,
			"duration", duration.Round(time.Second), "size", info.Size())
		wroteMedia = closeErr == nil && duration > 0
	}

	rc.writer = nil
	rc.currentPath = ""
	return wroteMedia
}

// WrittenVideo returns the last successfully flushed video interval, even
// while the next file is waiting for a keyframe or a disk write is blocked.
func (rc *RecordingConsumer) WrittenVideo() (SegmentInfo, bool) {
	if v := rc.written.Load(); v != nil {
		return *v, true
	}
	return SegmentInfo{}, false
}

// Camera returns the camera name this consumer records for.
func (rc *RecordingConsumer) Camera() string {
	return rc.camera
}

// CurrentSegmentPath returns the absolute path of the segment currently
// being written, or "" if no segment is open. Safe for concurrent use.
func (rc *RecordingConsumer) CurrentSegmentPath() string {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.currentPath
}

// SetTestState seeds the consumer's identity and open-path fields for
// tests. Do not call from production code.
func (rc *RecordingConsumer) SetTestState(camera, path string) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.camera = camera
	rc.currentPath = path
}

// AudioError is a lock-free snapshot, safe even when the recording volume stalls.
func (rc *RecordingConsumer) AudioError() string {
	if p := rc.audioError.Load(); p != nil {
		return *p
	}
	return ""
}

func (rc *RecordingConsumer) updateAudioError() {
	if rc.writer == nil {
		return
	}
	if err := rc.writer.AudioError(); err != nil {
		reason := err.Error()
		rc.audioError.Store(&reason)
	} else {
		rc.audioError.Store(nil)
	}
}
