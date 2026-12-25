package recording

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/rtsp"
	"github.com/rvben/vedetta/internal/storage"
)

// writeProbeableSegment writes a real fMP4 segment with the production writer,
// so the scan has a positive control that must be imported.
func writeProbeableSegment(t *testing.T, path string) {
	t.Helper()
	video := &rtsp.TrackInfo{
		Codec: "H264", ClockRate: 90000, IsVideo: true,
		SPS: []byte{0x67, 0x42, 0x00, 0x0a, 0xf8, 0x41, 0xa2},
		PPS: []byte{0x68, 0xce, 0x38, 0x80},
	}
	sw, err := media.NewSegmentWriter(path, video, nil)
	if err != nil {
		t.Fatalf("NewSegmentWriter: %v", err)
	}
	for i := 0; i < 6; i++ {
		nal := byte(0x41)
		if i == 0 {
			nal = 0x65
		}
		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version: 2, PayloadType: 96, Marker: true,
				SequenceNumber: uint16(i + 1), Timestamp: uint32(i * 3000), SSRC: 0xABCD,
			},
			Payload: []byte{nal, 0x88, 0x84, 0x00, 0x01},
		}
		if err := sw.WriteVideo(pkt); err != nil {
			t.Fatalf("write packet %d: %v", i, err)
		}
	}
	if _, err := sw.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
}

func TestScanImportsOnlyCompleteVideo(t *testing.T) {
	sr := newTestSegmentRecorder(t)
	dir := filepath.Join(sr.baseDir, "front", "segments")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2026, 1, 3, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, source string
		cut          int
		want         time.Duration
	}{
		{"ordinary", "../../e2e/fixtures/clip.mp4", 0, 2 * time.Second},
		{"complete", "../media/testdata/sample_segment.mp4", 0, 197800 * time.Millisecond},
		// The last GOP begins at 195.1s. Its trun survives the cut but
		// the payload is incomplete, so playback ends at the prior GOP.
		{"truncated", "../media/testdata/sample_segment.mp4", 1, 195100 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".mp4")
			data, err := os.ReadFile(tc.source)
			if err != nil {
				t.Fatal(err)
			}
			data = data[:len(data)-tc.cut]
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, stamp, stamp); err != nil {
				t.Fatal(err)
			}
			sr.ScanExistingSegments("front", dir)
			row, err := sr.db.GetSegmentByPath(path)
			if err != nil || row == nil {
				t.Fatalf("missing import: %v", err)
			}
			if !row.EndTime.Equal(stamp) || !row.StartTime.Equal(stamp.Add(-tc.want)) || row.SizeBytes != int64(len(data)) {
				t.Errorf("imported %v ending at %v, %d bytes, want %v ending at %v, %d bytes", row.EndTime.Sub(row.StartTime), row.EndTime, row.SizeBytes, tc.want, stamp, len(data))
			}
		})
	}
}

// A file whose duration cannot be read is not a file of zero duration. Importing
// it with duration 0 writes StartTime == EndTime, which is indistinguishable
// from a genuine zero-length segment: the row overlaps no query range, so clip
// extraction silently skips the footage while retention keeps counting it.
func TestSegmentRecorder_UnreadableDurationIsNotImportedAsZero(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rig := newSessionTestRig(t, ctx)

	segDir := filepath.Join(rig.sr.baseDir, "front_door", "segments")
	if err := os.MkdirAll(segDir, 0o755); err != nil {
		t.Fatalf("create segment dir: %v", err)
	}

	goodPath := filepath.Join(segDir, "2026-01-01_00-00-00.mp4")
	writeProbeableSegment(t, goodPath)

	// A truncated file, which is what a segment left behind by a crash or a
	// full volume looks like. ProbeDuration cannot read a duration from it.
	badPath := filepath.Join(segDir, "2026-01-01_00-01-00.mp4")
	if err := os.WriteFile(badPath, []byte("not an mp4 at all"), 0o644); err != nil {
		t.Fatalf("write truncated segment: %v", err)
	}
	partial := filepath.Join(segDir, "2026-01-01_00-02-00.mp4")
	writeProbeableSegment(t, partial)
	info, err := os.Stat(partial)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(partial, info.Size()-1); err != nil {
		t.Fatal(err)
	}

	rig.sr.ScanExistingSegments("front_door", segDir)

	recs, err := rig.sr.db.GetAllSegments("front_door")
	if err != nil {
		t.Fatalf("query segments: %v", err)
	}
	byPath := make(map[string]storage.SegmentRecord, len(recs))
	for _, rec := range recs {
		byPath[rec.Path] = rec
	}

	// Positive control: without this the whole assertion below is vacuous.
	good, ok := byPath[goodPath]
	if !ok {
		t.Fatalf("readable segment %s was not imported: the scan did not run", goodPath)
	}
	if d := good.EndTime.Sub(good.StartTime); d <= 0 {
		t.Fatalf("readable segment imported with a %v duration, want > 0", d)
	}

	if bad, ok := byPath[badPath]; ok {
		t.Fatalf("segment %s whose duration could not be read was imported with a %v duration: a missing duration is recorded as a real zero-length segment",
			badPath, bad.EndTime.Sub(bad.StartTime))
	}
	if _, ok := byPath[partial]; ok {
		t.Error("imported an incomplete first fragment")
	}
	if remaining, err := os.Stat(partial); err != nil || remaining.Size() != info.Size()-1 {
		t.Errorf("incomplete file changed during scan: %v, %v", remaining, err)
	}
}

// Capture the actual registration while a complete GOP is on disk and
// the consumer is still waiting to flush the next one.
func interruptedSegment(t *testing.T) (*SegmentRecorder, storage.SegmentRecord) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	rig := newSessionTestRig(t, ctx)
	sr := rig.sr
	sr.StartRecording(ctx, "front", rig.url)
	defer func() {
		cancel()
		sr.Wait()
	}()
	if !rig.waitConsumers(t, 1, 2*time.Second) {
		t.Fatal("recorder never attached")
	}
	for i := range 6 {
		nal := byte(0x41)
		if i%3 == 0 {
			nal = 0x65
		}
		rig.src.SimulateVideoRTPForTest(&rtp.Packet{
			Header:  rtp.Header{Version: 2, PayloadType: 96, Marker: true, SequenceNumber: uint16(i + 1), Timestamp: uint32(i * 3000), SSRC: 1},
			Payload: []byte{nal, 0x88, 0x84, 0, 1},
		})
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		open := sr.CurrentSegmentPaths()
		if len(open) != 1 {
			continue
		}
		path := open[0].Path
		if d, err := media.ProbeDuration(path); err != nil || d != 100*time.Millisecond {
			continue
		}
		rec, err := sr.db.GetSegmentByPath(path)
		if err != nil || rec == nil || rec.SizeBytes != 0 || rec.EndTime.Sub(rec.StartTime) != 70*time.Second {
			t.Fatalf("unexpected open registration: %+v, %v", rec, err)
		}
		sr.ScanExistingSegments("front", filepath.Dir(path))
		if live, err := sr.db.GetSegmentByID(rec.ID); err != nil || live == nil || live.SizeBytes != 0 || !live.EndTime.Equal(rec.EndTime) {
			t.Fatalf("scan finalized an active writer: %+v, %v", live, err)
		}
		return sr, *rec
	}
	t.Fatal("recording never flushed its first GOP")
	return nil, storage.SegmentRecord{}
}

func TestScanRecoversMovedInterruptedRecording(t *testing.T) {
	sr, reg := interruptedSegment(t)
	db := sr.db
	// Restore the registration from before close and interrupt the last
	// payload. The first 100ms survived. The second GOP is incomplete.
	info, err := os.Stat(reg.Path)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := media.ProbeDuration(reg.Path); err != nil || d != 200*time.Millisecond {
		t.Fatalf("closed fixture: %v, %v", d, err)
	}
	if err := os.Truncate(reg.Path, info.Size()-1); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveSegment(reg); err != nil {
		t.Fatal(err)
	}
	cfg := sr.config
	cfg.Path += ".moved"
	if err := os.Rename(sr.baseDir, cfg.Path); err != nil {
		t.Fatal(err)
	}
	sr = NewSegmentRecorder(cfg, db, nil)
	dir := filepath.Join(cfg.Path, "front", "segments")
	path := filepath.Join(dir, filepath.Base(reg.Path))
	sr.ScanExistingSegments("front", dir)
	sr.ScanExistingSegments("front", dir)
	rows, err := db.GetAllSegments("front")
	if err != nil || len(rows) != 1 {
		t.Fatalf("want one recording, got %+v, %v", rows, err)
	}
	got := rows[0]
	if got.ID != reg.ID || got.Path != path || got.SizeBytes != info.Size()-1 || !got.StartTime.Equal(reg.StartTime) || !got.EndTime.Equal(reg.StartTime.Add(100*time.Millisecond)) {
		t.Errorf("recovered %+v, want ID %d at %v for 100ms with %d bytes", got, reg.ID, reg.StartTime, info.Size()-1)
	}
	if total, err := db.TotalStorageBytes(); err != nil || total != info.Size()-1 {
		t.Errorf("storage %d, want %d, error %v", total, info.Size()-1, err)
	}
}

func TestScanRepairsPreviouslyImportedInterruption(t *testing.T) {
	for _, scenario := range []string{"imported", "moved again", "recompressed", "independent", "partial legacy import", "partial import", "partial unrelated"} {
		t.Run(scenario, func(t *testing.T) {
			sr, reg := interruptedSegment(t)
			db := sr.db
			if err := db.SaveSegment(reg); err != nil {
				t.Fatal(err)
			}
			cfg := sr.config
			cfg.Path += ".moved"
			if err := os.Rename(sr.baseDir, cfg.Path); err != nil {
				t.Fatal(err)
			}
			sr = NewSegmentRecorder(cfg, db, nil)
			dir := filepath.Join(cfg.Path, "front", "segments")
			path := filepath.Join(dir, filepath.Base(reg.Path))
			want := 200 * time.Millisecond
			if strings.HasPrefix(scenario, "partial ") {
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Truncate(path, info.Size()-1); err != nil {
					t.Fatal(err)
				}
				want = 100 * time.Millisecond
			}
			mtime := reg.StartTime.Add(time.Minute)
			if err := os.Chtimes(path, mtime, mtime); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			duration := want
			switch scenario {
			case "partial legacy import":
				// The importer counted both declared GOPs even if the
				// second payload was incomplete.
				duration = 200 * time.Millisecond
			case "partial unrelated":
				duration = 150 * time.Millisecond
			}
			imported := storage.SegmentRecord{Camera: reg.Camera, Path: path, StartTime: info.ModTime().Add(-duration), EndTime: info.ModTime(), SizeBytes: info.Size()}
			if err := db.SaveSegment(imported); err != nil {
				t.Fatal(err)
			}
			current, err := db.GetSegmentByPath(path)
			if err != nil || current == nil {
				t.Fatal(err)
			}
			if err := db.IncrementSegmentRecompressFailures(current.ID, ""); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "recompressed", "independent":
				// Replacing a file during encoding changes mtime. The index
				// retains the original interval and records the new size.
				if err := os.Chtimes(path, reg.StartTime, reg.StartTime); err != nil {
					t.Fatal(err)
				}
				if scenario == "recompressed" {
					if err := db.MarkSegmentRecompressed(current.ID, info.Size()); err != nil {
						t.Fatal(err)
					}
				}
			case "moved again":
				cfg.Path += ".again"
				if err := os.Rename(sr.baseDir, cfg.Path); err != nil {
					t.Fatal(err)
				}
				sr = NewSegmentRecorder(cfg, db, nil)
				dir = filepath.Join(cfg.Path, "front", "segments")
				path = filepath.Join(dir, filepath.Base(reg.Path))
			}
			sr.ScanExistingSegments("front", dir)
			if total, err := db.TotalStorageBytes(); err != nil || total != info.Size() {
				t.Errorf("storage %d, want %d, error %v", total, info.Size(), err)
			}
			rows, err := db.GetAllSegments("front")
			if scenario == "independent" || scenario == "partial unrelated" {
				if err != nil || len(rows) != 2 || !rows[1].StartTime.Equal(imported.StartTime) {
					t.Fatalf("unconfirmed match changed: %+v, %v", rows, err)
				}
				return
			}
			if err != nil || len(rows) != 1 {
				t.Fatalf("got %d rows for one file, error %v", len(rows), err)
			}
			got := rows[0]
			if got.Path != path || got.SizeBytes != info.Size() || !got.StartTime.Equal(reg.StartTime) || !got.EndTime.Equal(reg.StartTime.Add(want)) || got.RecompressFailures != 1 || got.Recompressed != (scenario == "recompressed") {
				t.Fatalf("lost original timing or import metadata: %+v", got)
			}
		})
	}
}

func TestScanAccountsForInterruptedFirstFragmentWithoutAdvertisingVideo(t *testing.T) {
	r, db := newTestRecorder(t)
	start := time.Now().UTC().Add(-time.Hour)
	dir := filepath.Join(r.config.Path, "cam", "segments")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "first.mp4")
	writeProbeableSegment(t, path)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, info.Size()-1); err != nil {
		t.Fatal(err)
	}
	mustSaveSegmentRecord(t, db, "cam", path, start, 0)
	r.segments.ScanExistingSegments("cam", dir)
	if total, err := db.TotalStorageBytes(); err != nil || total != info.Size()-1 {
		t.Errorf("storage %d, want %d, error %v", total, info.Size()-1, err)
	}
	for _, cam := range []string{"cam", ""} {
		rows, err := db.GetSegmentsOverlapping(cam, start.Add(-time.Second), start.Add(time.Minute))
		if err != nil || len(rows) != 0 {
			t.Errorf("advertised incomplete first fragment: %+v, %v", rows, err)
		}
	}
	if rows, err := db.GetSegmentsForRecompression("cam", time.Now()); err != nil || len(rows) != 0 {
		t.Errorf("incomplete transcode candidates: %v, %v", rows, err)
	}
	res, err := r.DeleteStorage(DeleteRequest{Target: DeleteFreeBytes, FreeBytesTarget: 1})
	if err != nil || res.Segments != 1 || res.Bytes != info.Size()-1 {
		t.Fatalf("unreclaimed incomplete file: %+v, %v", res, err)
	}
}

func TestStartupScanWaitsForRetention(t *testing.T) {
	r, db := newTestRecorder(t)
	r.RegisterCamera("porch", "rtsp://camera.invalid/main")
	dir := filepath.Join(r.config.Path, "porch", "segments")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(dir, "keep.mp4")
	expired := filepath.Join(dir, "expired.mp4")
	writeProbeableSegment(t, keep)
	writeProbeableSegment(t, expired)
	info, err := os.Stat(expired)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveSegment(storage.SegmentRecord{Camera: "porch", Path: expired,
		StartTime: time.Now().Add(-241 * time.Hour), EndTime: time.Now().Add(-240 * time.Hour), SizeBytes: info.Size()}); err != nil {
		t.Fatal(err)
	}
	// Hold the same critical section used by retention. A stopped camera
	// still needs its files reconciled but must not start a new writer.
	r.segmentOpMu.Lock()
	r.StartContinuousRecording(t.Context(), map[string]bool{"porch": true})
	defer r.Close()
	// Check a separate file to detect a scan overlapping the deletion.
	deadline := time.Now().Add(150 * time.Millisecond)
	var early bool
	for time.Now().Before(deadline) {
		row, err := db.GetSegmentByPath(keep)
		if err != nil {
			r.segmentOpMu.Unlock()
			t.Fatal(err)
		}
		if row != nil {
			early = true
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	_, err = r.segments.RemoveSegment(storage.SegmentRecord{Camera: "porch", Path: expired})
	r.segmentOpMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if early {
		t.Fatal("scan imported footage during retention")
	}
	r.segments.Wait()
	if row, err := db.GetSegmentByPath(keep); err != nil || row == nil {
		t.Fatalf("missing retained footage after scan: %v", err)
	}
	if row, err := db.GetSegmentByPath(expired); err != nil || row != nil {
		t.Fatalf("expired footage still indexed: %v", err)
	}
}
