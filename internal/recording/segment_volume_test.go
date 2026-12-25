package recording

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/media"
)

func TestSegmentIndexSurvivesRestartOnEmptyMount(t *testing.T) {
	for _, action := range []string{"scan", "retention", "emergency", "recompress", "delete camera", "free bytes"} {
		t.Run(action, func(t *testing.T) {
			rec, db := newTestRecorder(t)
			rec.config.RetainDays = 1
			path := seedEmergencySegment(t, rec, "old", 48*time.Hour)
			original, err := db.GetSegmentByPath(path)
			if err != nil || original == nil {
				t.Fatalf("seed segment: %v, %v", original, err)
			}
			root := rec.config.Path
			if err := os.Rename(root, root+".offline"); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			rec = New(rec.config, rec.eventConfig, nil, db, nil, "", "", nil)
			switch action {
			case "scan":
				rec.segments.ScanExistingSegments("cam", filepath.Dir(path))
			case "retention":
				rec.cleanSegments()
			case "emergency":
				disk := rec.segments.Disk()
				disk.SetThreshold(disk.Total()+1, nil)
				cfg := config.UrgentCleanupConfig{Enabled: true, MinRetention: time.Hour, BatchSize: 50}
				if n, err := rec.EmergencyDelete(t.Context(), cfg); n != 0 {
					t.Errorf("reported %d removals on empty mount, error %v", n, err)
				}
			case "recompress":
				if rec.recompressor.processTarget(&recompressTarget{kind: kindSegment, segID: original.ID, camera: "cam", path: path}) {
					t.Fatal("manual recompression would retry an unchanged candidate")
				}
			case "delete camera", "free bytes":
				req := DeleteRequest{Target: DeleteSegments, Camera: "cam", OlderThanDays: 1}
				if action == "free bytes" {
					req = DeleteRequest{Target: DeleteFreeBytes, FreeBytesTarget: 1}
				}
				if result, err := rec.DeleteStorage(req); !errors.Is(err, errVolumeUnavailable) {
					t.Errorf("delete on empty mount: result %v, error %v", result, err)
				}
			}
			if err := os.Rename(root, root+".empty"); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(root+".offline", root); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal(err)
			}
			if !rec.HasSegments("cam", original.StartTime.Add(time.Minute)) {
				t.Fatal("recording survived but disappeared from the timeline after remount")
			}
		})
	}
}

// Older indexes have no volume marker. A file recorded on the empty mount
// after upgrade must not make that directory authoritative on the next boot.
func TestSegmentIndexUpgradeWaitsForOriginalDisk(t *testing.T) {
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(t.TempDir())
	old := time.Now().Add(-48 * time.Hour)
	path := writeDummySegment(t, cfg.Path, "cam", old, 100)
	mustSaveSegmentRecord(t, db, "cam", path, old, 100)
	if err := os.Rename(cfg.Path, cfg.Path+".offline"); err != nil {
		t.Fatal(err)
	}
	start := func() *Recorder { return New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil) }
	rec := start()
	fallback := seedEmergencySegment(t, rec, "fallback", time.Hour)
	rec = start()
	rec.segments.ScanExistingSegments("cam", filepath.Dir(path))
	if !rec.HasSegments("cam", old) {
		t.Fatal("new recordings on the empty mount authorized removal of original footage")
	}

	// The extra row is a genuine orphan by the time the original disk returns.
	if err := os.Remove(fallback); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(cfg.Path, cfg.Path+".empty"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(cfg.Path+".offline", cfg.Path); err != nil {
		t.Fatal(err)
	}
	rec = start()
	rec.segments.ScanExistingSegments("cam", filepath.Dir(path))
	if !rec.HasSegments("cam", old) {
		t.Fatal("missing original footage after recovery")
	}
	if seg, err := db.GetSegmentByPath(fallback); err != nil || seg != nil {
		t.Fatalf("scan did not resume on the original disk: %v, %v", seg, err)
	}
}

func TestSegmentIndexRemountResumesMaintenanceWithoutRestart(t *testing.T) {
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(t.TempDir())
	old := time.Now().Add(-48 * time.Hour)
	path := writeDummySegment(t, cfg.Path, "cam", old, 100)
	mustSaveSegmentRecord(t, db, "cam", path, old, 100)
	orphan := filepath.Join(filepath.Dir(path), "gone.mp4")
	mustSaveSegmentRecord(t, db, "cam", orphan, old.Add(time.Hour), 100)
	if err := os.Rename(cfg.Path, cfg.Path+".offline"); err != nil {
		t.Fatal(err)
	}
	for i := range 70 {
		mustSaveSegmentRecord(t, db, "cam", fmt.Sprintf("%s-%d.mp4", orphan, i), old, 100)
	}
	rec := New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
	if err := os.Rename(cfg.Path, cfg.Path+".empty"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(cfg.Path+".offline", cfg.Path); err != nil {
		t.Fatal(err)
	}
	rec.segments.ScanExistingSegments("cam", filepath.Dir(path))
	if seg, err := db.GetSegmentByPath(orphan); err != nil || seg != nil {
		t.Fatalf("genuine orphan after volume recovery: %v, %v", seg, err)
	}
	if !rec.HasSegments("cam", old) {
		t.Fatal("lost original footage")
	}
}

func TestSegmentIndexRestartWaitsForMarkedVolume(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rig := newSessionTestRig(t, ctx)
	root := rig.sr.baseDir
	if _, err := rig.sr.volumeMarker(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+".offline"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	sr := NewSegmentRecorder(rig.sr.config, rig.sr.db, rig.sr.hub)
	sr.StartRecording(ctx, "front", rig.url)
	defer func() { sr.StopRecording("front"); sr.Wait() }()
	deadline := time.Now().Add(2 * time.Second)
	for !sr.AnyPaused() && rig.src.ConsumerCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !sr.AnyPaused() || rig.src.ConsumerCount() != 0 {
		t.Fatalf("wrong volume: paused %v, consumers %d", sr.AnyPaused(), rig.src.ConsumerCount())
	}
	if err := os.Rename(root, root+".empty"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root+".offline", root); err != nil {
		t.Fatal(err)
	}
	if !rig.waitConsumers(t, 1, 8*time.Second) || sr.AnyPaused() {
		t.Fatal("recording did not resume on remount")
	}
}

func TestSegmentIndexRejectsForeignFile(t *testing.T) {
	rec, db := newTestRecorder(t)
	path := seedEmergencySegment(t, rec, "old", 48*time.Hour)
	seg, err := db.GetSegmentByPath(path)
	if err != nil || seg == nil {
		t.Fatalf("seed segment: %v, %v", seg, err)
	}
	root := rec.config.Path
	if err := os.Rename(root, root+".offline"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec = New(rec.config, rec.eventConfig, nil, db, nil, "", "", nil)
	target := &recompressTarget{kind: kindSegment, segID: seg.ID, camera: "cam", path: path}
	if ok, err := rec.recompressor.revalidate(target); ok || err == nil {
		t.Error("recompression accepted a different file on the wrong disk")
	}
	if _, err := rec.DeleteStorage(DeleteRequest{Target: DeleteSegments, Camera: "cam", OlderThanDays: 1}); err == nil {
		t.Error("manual delete did not report the wrong disk")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "other" {
		t.Fatal("modified file on wrong disk")
	}
}

func TestSegmentIndexChecksVolumeAfterCameraAttachment(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rig := newSessionTestRig(t, ctx)
	sr := rig.sr
	sr.StartRecording(ctx, "front", rig.url)
	defer func() { sr.StopRecording("front"); sr.Wait() }()
	if !rig.waitConsumers(t, 1, 2*time.Second) {
		t.Fatal("camera not attached")
	}
	if err := os.Rename(sr.baseDir, sr.baseDir+".offline"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(sr.baseDir, "front", "segments")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		rig.src.SimulateVideoRTPForTest(&rtp.Packet{
			Header:  rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: uint16(i + 1), Marker: true, Timestamp: uint32(i * 3000), SSRC: 1},
			Payload: []byte{0x65, 0x88, 0x84, 0, 1},
		})
	}
	deadline := time.Now().Add(2 * time.Second)
	for !sr.AnyPaused() && len(sr.CurrentSegmentPaths()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 || !sr.AnyPaused() {
		t.Fatalf("unverified disk: files %v, paused %v, error %v", entries, sr.AnyPaused(), err)
	}
}

func TestSegmentIndexPreservesOpenRecordingAcrossUnmount(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rig := newSessionTestRig(t, ctx)
	sr := rig.sr
	sr.StartRecording(ctx, "front", rig.url)
	defer func() { sr.StopRecording("front"); sr.Wait() }()
	if !rig.waitConsumers(t, 1, 2*time.Second) {
		t.Fatal("camera not attached")
	}
	for i := range 3 {
		rig.src.SimulateVideoRTPForTest(&rtp.Packet{
			Header:  rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: uint16(i + 1), Marker: true, Timestamp: uint32(i * 3000), SSRC: 1},
			Payload: []byte{0x65, 0x88, 0x84, 0, 1},
		})
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(sr.CurrentSegmentPaths()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(sr.CurrentSegmentPaths()) == 0 {
		t.Fatal("no open file")
	}
	if err := os.Rename(sr.baseDir, sr.baseDir+".offline"); err != nil {
		t.Fatal(err)
	}
	sr.StopRecording("front")
	sr.Wait()
	if err := os.Rename(sr.baseDir+".offline", sr.baseDir); err != nil {
		t.Fatal(err)
	}
	if rows := sr.AllSegments("front"); len(rows) != 1 {
		t.Fatalf("got %d rows after closing on an unavailable mount", len(rows))
	} else if d, err := media.ProbeDuration(rows[0].Path); err != nil || d <= 0 {
		t.Fatalf("recorded duration %v, error %v", d, err)
	}
}

func TestSegmentIndexUpgradeFindsRecordingBeyondOrphanBatch(t *testing.T) {
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(t.TempDir())
	old := time.Now().Add(-48 * time.Hour)
	path := writeDummySegment(t, cfg.Path, "cam", old, 100)
	for i := range 260 {
		mustSaveSegmentRecord(t, db, "cam", fmt.Sprintf("%s-%d.mp4", path, i), old, 100)
	}
	mustSaveSegmentRecord(t, db, "cam", path, old, 100)
	rec := New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
	rec.segments.ScanExistingSegments("cam", filepath.Dir(path))
	if rows := rec.segments.AllSegments("cam"); len(rows) != 1 || rows[0].Path != path {
		t.Fatalf("got %d rows, want only the original recording", len(rows))
	}
}

func TestSegmentIndexUpgradeRecognizesInterruptedRecording(t *testing.T) {
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(t.TempDir())
	path := filepath.Join(cfg.Path, "cam", "segments", "interrupted.mp4")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProbeableSegment(t, path)
	// The initial registration has no final size until the writer closes.
	mustSaveSegmentRecord(t, db, "cam", path, time.Now(), 0)
	rec := New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
	extra := filepath.Join(filepath.Dir(path), "additional.mp4")
	writeProbeableSegment(t, extra)
	rec.segments.ScanExistingSegments("cam", filepath.Dir(path))
	if rows := rec.segments.AllSegments("cam"); len(rows) != 2 {
		t.Fatalf("got %d recordings, want interrupted and newly imported footage", len(rows))
	}
}

func TestSegmentIndexUpgradeWaitsForCompleteVideo(t *testing.T) {
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(t.TempDir())
	dir := filepath.Join(cfg.Path, "cam", "segments")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "interrupted.mp4")
	writeProbeableSegment(t, path)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, int64(len(data)-1)); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(-time.Hour)
	mustSaveSegmentRecord(t, db, "cam", path, start, 0)
	missing := filepath.Join(dir, "other.mp4")
	mustSaveSegmentRecord(t, db, "cam", missing, start.Add(-time.Hour), 100)

	rec := New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
	rec.segments.ScanExistingSegments("cam", dir)
	if row, err := db.GetSegmentByPath(missing); err != nil || row == nil {
		t.Fatalf("scan removed another recording based on an incomplete first fragment: %v", err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	rec.segments.ScanExistingSegments("cam", dir)
	if row, err := db.GetSegmentByPath(missing); err != nil || row != nil {
		t.Fatalf("scan did not resume after video became available: %+v, %v", row, err)
	}
}

func TestSegmentIndexMoveDoesNotCountFootageTwice(t *testing.T) {
	rec, db := newTestRecorder(t)
	cfg := rec.config
	path := filepath.Join(cfg.Path, "cam", "segments", "old.mp4")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProbeableSegment(t, path)
	rec.segments.ScanExistingSegments("cam", filepath.Dir(path))
	total, err := db.TotalStorageBytes()
	if err != nil || total <= 0 {
		t.Fatalf("initial bytes: %d, error %v", total, err)
	}
	cfg.Path += ".moved"
	if err := os.Rename(rec.config.Path, cfg.Path); err != nil {
		t.Fatal(err)
	}
	rec = New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
	dir := filepath.Join(cfg.Path, "cam", "segments")
	rec.segments.ScanExistingSegments("cam", dir)
	if got, err := db.TotalStorageBytes(); err != nil || got != total {
		t.Fatalf("after moving recording directory got %d bytes, want %d, error %v", got, total, err)
	}
	if seg, err := db.GetSegmentByPath(filepath.Join(dir, "old.mp4")); err != nil || seg == nil {
		t.Fatalf("recording missing at new path: %v, %v", seg, err)
	}
}

func TestSegmentIndexLegacyReplacementRequiresExplicitPairing(t *testing.T) {
	db := openTestStorageDB(t)
	cfg := newTestRecConfig(t.TempDir())
	path := filepath.Join(cfg.Path, "cam", "segments", "gone.mp4")
	mustSaveSegmentRecord(t, db, "cam", path, time.Now(), 100)
	rec := New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
	req := DeleteRequest{Target: DeleteFreeBytes, FreeBytesTarget: 1}
	if _, err := rec.DeleteStorage(req); !errors.Is(err, errVolumeUnavailable) {
		t.Fatalf("unpaired volume: %v", err)
	}
	pending, ok, err := db.GetKV(volumeKey)
	if err != nil || !ok || !strings.HasPrefix(pending, "pending:"+markerPrefix) {
		t.Fatalf("missing stable pairing filename: %q, error %v", pending, err)
	}
	marker := filepath.Join(cfg.Path, strings.TrimPrefix(pending, "pending:"))
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	rec = New(cfg, config.EventConfig{}, nil, db, nil, "", "", nil)
	if res, err := rec.DeleteStorage(req); err != nil || res.Segments != 0 {
		t.Fatalf("cleanup after explicit pairing: %v, %v", res, err)
	}
	if left, err := db.GetAllSegments("cam"); err != nil || len(left) != 0 {
		t.Fatalf("%d entries left for a file that is gone, error %v", len(left), err)
	}
}
