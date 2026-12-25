package media

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Hold both opens until the other enters. File order in the playlist
// must still follow the request, independent of which index finishes first.
func TestPlaylistOverlapsTwoFilesInOrder(t *testing.T) {
	dir := t.TempDir()
	paths := []string{filepath.Join(dir, "one"), filepath.Join(dir, "two"), filepath.Join(dir, "three")}
	for _, p := range paths {
		writeSyntheticFMP4(t, p, 3, 90000)
	}
	var active atomic.Int32
	both := make(chan struct{})
	c := HLSCache{OpenFile: func(path string) (*os.File, error) {
		n := active.Add(1)
		defer active.Add(-1)
		if n > 2 {
			return nil, errors.New("more than two concurrent opens")
		}
		if path != paths[2] {
			if n == 2 {
				close(both)
			}
			select {
			case <-both:
			case <-time.After(2 * time.Second):
				return nil, errors.New("recordings did not open concurrently")
			}
		}
		return os.Open(path)
	}}
	list, err := c.Playlist(paths, []string{"/one", "/two", "/three"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	at := -1
	for _, uri := range []string{"/one/hls/", "/two/hls/", "/three/hls/"} {
		pos := strings.Index(list, uri)
		if pos <= at {
			t.Fatalf("missing or misplaced %s in %s", uri, list)
		}
		at = pos
	}
}

// Compare an already published index against an independent scan. Calling
// cache.index here would hide a missing publication by filling it on demand.
func checkPublishedIndex(t *testing.T, c *HLSCache, path string) *recordingIndex {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	var got *recordingIndex
	versions := 0
	for _, idx := range c.files {
		if idx != nil && os.SameFile(info, idx.info) {
			versions++
			if sameRecordingVersion(info, idx.info) {
				got = idx
			}
		}
	}
	c.mu.Unlock()
	if got == nil || versions != 1 {
		t.Fatalf("writer did not publish exactly one current index (%d versions, size %d)", versions, info.Size())
	}
	want, err := indexRecording(f, info.Size())
	if err != nil {
		t.Fatal(err)
	}
	want.info = got.info
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("writer and disk indexes differ (%d and %d fragments)", len(got.fragments), len(want.fragments))
	}
	return got
}

func TestPlaybackIndexLateScanCannotHideCompletedFragment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "late.mp4")
	writeSyntheticFMP4(t, path, 2, 90000)
	var cache HLSCache
	full, err := cache.playlistIndex(path)
	if err != nil || full == nil {
		t.Fatal("index complete recording", err)
	}
	// A scan began before the final data offset was patched. Both stats
	// can have the same size and timestamp on a coarse-grained filesystem.
	partial := *full
	partial.fragments = partial.fragments[:1]
	cache.storeIndex(&partial)
	checkPublishedIndex(t, &cache, path)
}

func TestPlaybackIndexAfterFailedInit(t *testing.T) {
	sw := newTestVideoWriter(t, "retry.mp4")
	sw.playback = new(HLSCache)
	sps := sw.videoSPS
	sw.videoSPS = []byte{0x67}
	if err := sw.writeInit(); err == nil || fileSize(t, sw.path) != 0 {
		t.Fatal("a failed init must be reported and leave nothing in the file")
	}
	sw.videoSPS = sps
	if err := sw.writeInit(); err != nil {
		t.Fatal(err)
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	if sw.index != nil {
		t.Fatal("writer kept its index after a failed init")
	}
}

func TestPlaybackIndexLimitFallsBackToDisk(t *testing.T) {
	sw := newTestVideoWriter(t, "long.mp4")
	sw.playback = new(HLSCache)
	if err := sw.writeInit(); err != nil {
		t.Fatal(err)
	}
	sw.initWritten = true
	// Advance the count to one before the limit without writing thousands
	// of fragments. Only the disk reader should see the final version.
	sw.index.fragments = make([]fragment, maxWriterIndexFragments-1)
	for i := range 3 {
		if err := sw.writeVideoAccessUnit([][]byte{{idrSlice, 1}}, 90000, pictureArrival{}); err != nil {
			t.Fatal(err)
		}
		if i == 1 && (sw.index == nil || len(sw.index.fragments) != maxWriterIndexFragments) {
			t.Fatal("index stopped before the limit")
		}
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	if sw.index != nil {
		t.Fatal("writer retained an oversized index")
	}
	idx, err := sw.playback.playlistIndex(sw.path)
	if err != nil || idx == nil || len(idx.fragments) != 3 {
		t.Fatalf("disk fallback did not recover all three fragments: %v", err)
	}
}

func TestPlaybackIndexServesThumbnailsAcrossReplacement(t *testing.T) {
	ensureOpenH264ForTest(t)
	units := fixtureKeyframes(t)
	var cache HLSCache
	write := func(name string, unit []byte) string {
		t.Helper()
		sw := newTestVideoWriter(t, name)
		sw.playback = &cache
		if err := sw.writeVideoAccessUnit(splitAnnexB(unit), 90000, pictureArrival{}); err != nil {
			t.Fatal(err)
		}
		if _, err := sw.Close(); err != nil {
			t.Fatal(err)
		}
		checkPublishedIndex(t, &cache, sw.path)
		return sw.path
	}
	first := write("first.mp4", units[0])
	before := thumbnailAt(t, &cache, first, 0)
	if !bytes.Equal(before, thumbnailAt(t, new(HLSCache), first, 0)) {
		t.Fatal("thumbnail from writer metadata differs from a fresh scan")
	}
	second := write("second.mp4", units[1])
	if err := os.Rename(second, first); err != nil {
		t.Fatal(err)
	}
	after := thumbnailAt(t, &cache, first, 0)
	if bytes.Equal(before, after) || !bytes.Equal(after, thumbnailAt(t, new(HLSCache), first, 0)) {
		t.Fatal("replacement did not return its own keyframe")
	}
}

func TestRecordingConsumerPublishesPlaybackIndex(t *testing.T) {
	var c HLSCache
	rc := NewRecordingConsumer(t.TempDir(), "camera", time.Hour, recordingSource(reliabilityVideoTrack(), nil), testDiskNoFloor(t), nil)
	rc.SetPlaybackCache(&c)
	defer rc.Close()
	for i := range 5 {
		sendFrame(t, rc, markedFrame(uint16(i+1), uint32(i)*9000, idrSlice, byte(i+1)))
	}
	path := waitOpenSegment(t, rc)
	first := checkPublishedIndex(t, &c, path)
	before := len(first.fragments)
	for i := 5; i < 10; i++ {
		sendFrame(t, rc, markedFrame(uint16(i+1), uint32(i)*9000, idrSlice, byte(i+1)))
	}
	next := checkPublishedIndex(t, &c, path)
	if before == 0 || len(first.fragments) != before || len(next.fragments) <= before {
		t.Fatal("append changed a published snapshot or lost a fragment")
	}
	rc.Close()
	closed := checkPublishedIndex(t, &c, path)
	if len(closed.fragments) != 10 {
		t.Fatalf("closed index has %d fragments", len(closed.fragments))
	}
}

func TestPlaylistAcrossCacheRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "recording.mp4")
	writeSyntheticFMP4(t, path, 3, 90000)
	cache := filepath.Join(dir, "indexes")
	playlist := func(c *HLSCache) (string, error) { return c.Playlist([]string{path}, []string{"/one"}, nil, 0) }
	want, err := playlist(&HLSCache{IndexDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	statOnly := func(p string) (*os.File, error) { return os.OpenFile(p, os.O_WRONLY, 0) }
	if _, err := playlist(&HLSCache{OpenFile: statOnly}); err == nil {
		t.Fatal("cold control unexpectedly read a write-only file")
	}
	restart := func() (string, error) { return playlist(&HLSCache{IndexDir: cache, OpenFile: statOnly}) }
	if got, err := restart(); err != nil || got != want {
		t.Fatalf("restart needed a rescan: %v", err)
	}
	files, err := os.ReadDir(cache)
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one cache entry: %v", err)
	}
	p := filepath.Join(cache, files[0].Name())
	b, err := os.ReadFile(p)
	if err != nil || len(b) == 0 {
		t.Fatal("missing cached index")
	}
	b[len(b)/2] ^= 1
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := restart(); err == nil {
		t.Fatal("used damaged cache")
	}
	if got, err := playlist(&HLSCache{IndexDir: cache}); err != nil || got != want {
		t.Fatal("damaged index prevented fallback")
	}
	if _, err := restart(); err != nil {
		t.Fatal("index not repaired")
	}
	replacement := filepath.Join(dir, "new.mp4")
	writeSyntheticFMP4(t, replacement, 3, 90000)
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	if _, err := restart(); err == nil {
		t.Fatal("reused a replaced recording")
	}
}

func TestClosedRecordingCanSkipFirstScanAfterRestart(t *testing.T) {
	dir := t.TempDir()
	cache := &HLSCache{IndexDir: dir}
	sw := newTestVideoWriter(t, "first.mp4")
	sw.playback = cache
	for i := range 5 {
		if err := sw.WriteVideo(markedFrame(uint16(i+1), uint32(i)*9000, idrSlice, byte(i+1))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 1 && filepath.Ext(entries[0].Name()) == ".idx" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("writer never saved the completed index")
		}
		time.Sleep(time.Millisecond)
	}
	restart := &HLSCache{IndexDir: dir, OpenFile: func(p string) (*os.File, error) { return os.OpenFile(p, os.O_WRONLY, 0) }}
	if _, err := restart.Playlist([]string{sw.path}, []string{"/one"}, nil, 0); err != nil {
		t.Fatal(err)
	}
	checkPublishedIndex(t, restart, sw.path)
}
