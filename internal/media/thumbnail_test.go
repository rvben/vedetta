package media

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func thumbnailAt(t *testing.T, cache *HLSCache, path string, offset time.Duration) []byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := cache.ExtractThumbnail(f, offset)
	if err != nil {
		t.Fatalf("thumbnail at %s in %s: %v", offset, filepath.Base(path), err)
	}
	return data
}

func TestThumbnailAfterRecompression(t *testing.T) {
	ensureOpenH264ForTest(t)
	var cache HLSCache
	dir := t.TempDir()
	path := filepath.Join(dir, "segment.mp4")
	src, err := os.ReadFile("testdata/sample_segment.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, src, 0600); err != nil {
		t.Fatal(err)
	}
	const offset = 2 * time.Second
	before := thumbnailAt(t, &cache, path, offset)
	result, err := isolatedTranscodeSegment(t, path, 1280, 720)
	if err != nil || result.Skipped {
		t.Fatalf("recompression: %+v, %v", result, err)
	}

	// A separate copy decodes with no cached parameters from the original.
	compressed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(dir, "fresh.mp4")
	if err := os.WriteFile(fresh, compressed, 0600); err != nil {
		t.Fatal(err)
	}
	want := thumbnailAt(t, &cache, fresh, offset)
	if bytes.Equal(want, before) {
		t.Fatal("fixture recompression did not change the preview")
	}
	if !bytes.Equal(thumbnailAt(t, &cache, path, offset), want) {
		t.Fatal("preview differs from a fresh decode of the recompressed recording")
	}
}

func TestThumbnailStaysWithinRequestedGOP(t *testing.T) {
	ensureOpenH264ForTest(t)
	var cache HLSCache
	const sample = "testdata/sample_segment.mp4"
	// The first GOP lasts 237000 ticks at 90 kHz. A one-second clip
	// contains only that GOP, so it cannot return the next picture.
	var first bytes.Buffer
	if err := WriteClip(t.Context(), &first, []ClipInput{{Path: sample, End: time.Second}}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "first.mp4")
	if err := os.WriteFile(path, first.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	want := thumbnailAt(t, &cache, path, 0)
	if bytes.Equal(thumbnailAt(t, &cache, sample, 3*time.Second), want) {
		t.Fatal("expected a different preview in the second GOP")
	}
	if !bytes.Equal(thumbnailAt(t, &cache, sample, 0), want) {
		t.Fatal("segment start does not show the first keyframe")
	}
}

func TestThumbnailAtExactKeyframeTime(t *testing.T) {
	ensureOpenH264ForTest(t)
	var cache HLSCache
	const sample = "testdata/sample_segment.mp4"
	// The fragment starts at tick 14215500 in the 90 kHz video track.
	const boundary = 157950 * time.Millisecond
	before := thumbnailAt(t, &cache, sample, boundary-time.Nanosecond)
	at := thumbnailAt(t, &cache, sample, boundary)
	after := thumbnailAt(t, &cache, sample, boundary+time.Nanosecond)
	if !bytes.Equal(at, after) || bytes.Equal(at, before) {
		t.Fatalf("preview at keyframe boundary matches previous=%t next=%t", bytes.Equal(at, before), bytes.Equal(at, after))
	}
}
