package recording

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/storage"
)

type mediaWrite struct {
	id   string
	snap bool
	clip bool
}

// fakeMediaStore records every availability write so tests can assert that
// reconciliation skips rows whose availability did not change.
type fakeMediaStore struct {
	refs   []storage.EventMediaRef
	writes []mediaWrite
}

func (f *fakeMediaStore) EventMediaRefs() ([]storage.EventMediaRef, error) {
	return f.refs, nil
}

func (f *fakeMediaStore) UpdateEventMediaAvailability(ref storage.EventMediaRef, snapshotAvailable, clipAvailable bool) error {
	f.writes = append(f.writes, mediaWrite{id: ref.ID, snap: snapshotAvailable, clip: clipAvailable})
	return nil
}

// TestReconcile_SkipsUnchanged verifies the dominant steady-state path: when the
// on-disk availability matches the stored flags, no UPDATE is issued. This is
// the fix for write amplification — every media-bearing event was rewritten
// twice on every pass regardless of whether anything changed.
func TestReconcile_SkipsUnchanged(t *testing.T) {
	dir := t.TempDir()
	snap := filepath.Join(dir, "snap.jpg")
	if err := os.WriteFile(snap, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	store := &fakeMediaStore{refs: []storage.EventMediaRef{
		{ID: "e1", SnapshotPath: snap, SnapshotAvailable: true, ClipPath: "", ClipAvailable: false},
	}}

	reconcileEventMediaAvailability(store, os.Stat)

	if len(store.writes) != 0 {
		t.Errorf("expected no writes when availability is unchanged, got %v", store.writes)
	}
}

// TestReconcile_WritesWhenSnapshotMissing verifies a single combined write when
// a snapshot file has been deleted out from under a still-available row.
func TestReconcile_WritesWhenSnapshotMissing(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "gone.jpg")

	store := &fakeMediaStore{refs: []storage.EventMediaRef{
		{ID: "e1", SnapshotPath: missing, SnapshotAvailable: true, ClipPath: "", ClipAvailable: false},
	}}

	reconcileEventMediaAvailability(store, os.Stat)

	want := []mediaWrite{{id: "e1", snap: false, clip: false}}
	if len(store.writes) != 1 || store.writes[0] != want[0] {
		t.Errorf("writes = %v, want %v", store.writes, want)
	}
}

// TestReconcile_WritesWhenClipMissing verifies the clip flag is corrected while
// a present snapshot stays available, in one combined write.
func TestReconcile_WritesWhenClipMissing(t *testing.T) {
	dir := t.TempDir()
	snap := filepath.Join(dir, "snap.jpg")
	if err := os.WriteFile(snap, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	missingClip := filepath.Join(dir, "gone.mp4")

	store := &fakeMediaStore{refs: []storage.EventMediaRef{
		{ID: "e1", SnapshotPath: snap, SnapshotAvailable: true, ClipPath: missingClip, ClipAvailable: true},
	}}

	reconcileEventMediaAvailability(store, os.Stat)

	want := mediaWrite{id: "e1", snap: true, clip: false}
	if len(store.writes) != 1 || store.writes[0] != want {
		t.Errorf("writes = %v, want %v", store.writes, want)
	}
}

// TestReconcile_SkipsAlreadyUnavailable verifies a row already flagged
// unavailable for a missing file is not rewritten.
func TestReconcile_SkipsAlreadyUnavailable(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "gone.jpg")

	store := &fakeMediaStore{refs: []storage.EventMediaRef{
		{ID: "e1", SnapshotPath: missing, SnapshotAvailable: false, ClipPath: "", ClipAvailable: false},
	}}

	reconcileEventMediaAvailability(store, os.Stat)

	if len(store.writes) != 0 {
		t.Errorf("expected no writes for an already-unavailable row, got %v", store.writes)
	}
}

func TestEmptyClipsLeaveBackfillAndStayUnavailable(t *testing.T) {
	_, db := newTestRecorder(t)
	dir := t.TempDir()
	// Fill an entire startup batch. The recompressor keeps requesting
	// batches until the number examined is smaller than the limit.
	const batch = 200
	for i := range batch {
		id := strconv.Itoa(i)
		path := filepath.Join(dir, id+".mp4")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := db.SaveEvent(camera.Event{ID: id, CameraName: "front", Label: "person", Timestamp: time.Now(), ClipPath: path, ClipAvailable: true}); err != nil {
			t.Fatal(err)
		}
	}
	if n, _, err := db.BackfillClipSizes(batch, "", os.Stat); err != nil || n != batch {
		t.Fatalf("first batch = %d, %v", n, err)
	}
	if n, _, err := db.BackfillClipSizes(batch, "", os.Stat); err != nil || n != 0 {
		t.Errorf("second batch = %d, %v, want no remaining candidates", n, err)
	}
	reconcileEventMediaAvailability(db, os.Stat)
	event, err := db.GetEventByID("0")
	if err != nil || event == nil || event.ClipAvailable {
		t.Fatalf("empty clip after reconciliation: %+v, %v", event, err)
	}
	if err := os.WriteFile(event.ClipPath, []byte("restored"), 0o600); err != nil {
		t.Fatal(err)
	}
	reconcileEventMediaAvailability(db, os.Stat)
	if n, _, err := db.BackfillClipSizes(batch, "", os.Stat); err != nil || n != 1 {
		t.Errorf("restored clip: batch = %d, %v, want one", n, err)
	}
}

// A startup scan can hold references from before a replacement committed.
type staleMediaRefs struct {
	*storage.DB
	refs []storage.EventMediaRef
}

func (s staleMediaRefs) EventMediaRefs() ([]storage.EventMediaRef, error) { return s.refs, nil }

func TestReconcileDoesNotHideReplacement(t *testing.T) {
	_, db := newTestRecorder(t)
	dir := t.TempDir()
	event := camera.Event{ID: "replaced", CameraName: "front", Label: "person", Timestamp: time.Now(), ClipPath: filepath.Join(dir, "old.mp4"), ClipAvailable: true}
	if err := db.SaveEvent(event); err != nil {
		t.Fatal(err)
	}
	refs, err := db.EventMediaRefs()
	if err != nil || len(refs) != 1 {
		t.Fatalf("refs %+v, %v", refs, err)
	}
	path := filepath.Join(dir, "new.mp4")
	writeProbeableSegment(t, path)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetEventClip(event.ID, path, fi.Size()); err != nil {
		t.Fatal(err)
	}
	reconcileEventMediaAvailability(staleMediaRefs{db, refs}, os.Stat)
	got, err := db.GetEventByID(event.ID)
	if err != nil || got == nil || !got.ClipAvailable || got.ClipPath != path {
		t.Fatalf("replacement after stale scan: %+v, %v", got, err)
	}
}
