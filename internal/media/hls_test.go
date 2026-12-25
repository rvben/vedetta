package media

import (
	"bytes"
	"encoding/binary"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
)

// Read the advertised URLs through a cold cache, as after a restart.
func readPlaylistChunks(t *testing.T, path, playlist string) [][]byte {
	t.Helper()
	var cache HLSCache
	var chunks [][]byte
	for line := range strings.Lines(playlist) {
		if !strings.HasPrefix(line, "/") {
			continue
		}
		u, err := url.Parse(strings.TrimSpace(line))
		if err != nil {
			t.Fatal(err)
		}
		number, err := strconv.Atoi(filepath.Base(u.Path))
		if err != nil {
			t.Fatal(err)
		}
		version := u.Query().Get("v")
		data, err := cache.ReadSegment(path, number, &version)
		if err != nil {
			t.Fatal(err)
		}
		chunks = append(chunks, data)
	}
	if len(chunks) == 0 {
		t.Fatal("no media URLs")
	}
	return chunks
}

func TestHLSSeekWithinSplitGOP(t *testing.T) {
	path := filepath.Join(t.TempDir(), "split.mp4")
	writeGOPFMP4(t, path, 8, 90000, map[int]bool{0: true, 4: true})
	playlist, err := new(HLSCache).Playlist([]string{path}, []string{"/test"}, nil, 6250*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(playlist, "#EXT-X-START:TIME-OFFSET=2.250000,PRECISE=YES") {
		t.Fatalf("missing keyframe lead-in for 6.25s seek:\n%s", playlist)
	}
	buf := readPlaylistChunks(t, path, playlist)[0]
	var parts fmp4.Parts
	if err := parts.Unmarshal(buf); err != nil {
		t.Fatal(err)
	}
	if tr := parts[0].Tracks[0]; tr.BaseTime != 4*90000 || tr.Samples[0].IsNonSyncSample {
		t.Fatal("expected a decodable start at the 4s keyframe")
	}
}

func TestHLSOmitsIncompleteLastFragment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "growing.mp4")
	writeSyntheticFMP4(t, path, 3, 90000)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, info.Size()-1); err != nil {
		t.Fatal(err)
	}
	playlist, err := new(HLSCache).Playlist([]string{path}, []string{"/test"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(playlist, "#EXTINF:2.000000,") {
		t.Errorf("want only two complete fragments:\n%s", playlist)
	}
	readPlaylistChunks(t, path, playlist)
}

func TestGenerateHLSPlaylist(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.mp4")

	// 10 fragments at 3000 ticks each (90kHz timescale) = ~333ms total
	writeSyntheticFMP4(t, path, 10, 3000)

	playlist, err := new(HLSCache).Playlist(
		[]string{path},
		[]string{"/recordings/test.mp4"},
		nil,
		0,
	)
	if err != nil {
		t.Fatalf("playlist: %v", err)
	}

	// Verify required HLS tags are present
	requiredTags := []string{
		"#EXTM3U",
		"#EXT-X-VERSION:7",
		"#EXT-X-TARGETDURATION:",
		"#EXT-X-PLAYLIST-TYPE:VOD",
		"#EXT-X-MAP:",
		"#EXTINF:",
		"#EXT-X-ENDLIST",
	}
	for _, tag := range requiredTags {
		if !strings.Contains(playlist, tag) {
			t.Errorf("playlist missing required tag %q", tag)
		}
	}

	readPlaylistChunks(t, path, playlist)
	t.Logf("Generated playlist:\n%s", playlist)
}

// Multi-file playlists must signal the decode-time reset at every file
// boundary (EXT-X-DISCONTINUITY) and anchor each file to wall-clock time
// (EXT-X-PROGRAM-DATE-TIME), with the first file's PDT advanced to the retained
// GOP and EXT-X-START carrying the exact sub-GOP offset.
func TestGenerateHLSPlaylist_DiscontinuityAndPDT(t *testing.T) {
	dir := t.TempDir()
	path1 := filepath.Join(dir, "a.mp4")
	path2 := filepath.Join(dir, "b.mp4")

	// 10 fragments of 1s each per file (every fragment is a keyframe).
	writeSyntheticFMP4(t, path1, 10, 90000)
	writeSyntheticFMP4(t, path2, 10, 90000)

	t0 := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	fileStarts := []time.Time{t0, t0.Add(20 * time.Second)}

	// Request 5.25s into the first file. The retained GOP starts at 5s, and the
	// player must then advance another 250ms for frame-accurate presentation.
	playlist, err := new(HLSCache).Playlist(
		[]string{path1, path2},
		[]string{"/a", "/b"},
		fileStarts,
		5250*time.Millisecond,
	)
	if err != nil {
		t.Fatalf("playlist: %v", err)
	}

	if got := strings.Count(playlist, "#EXT-X-DISCONTINUITY\n"); got != 1 {
		t.Errorf("got %d discontinuity tags, want 1 (one file boundary):\n%s", got, playlist)
	}
	// First file's PDT reflects the 5s trim.
	if !strings.Contains(playlist, "#EXT-X-PROGRAM-DATE-TIME:2026-06-10T12:00:05.000Z") {
		t.Errorf("missing trimmed first-file PDT:\n%s", playlist)
	}
	if !strings.Contains(playlist, "#EXT-X-START:TIME-OFFSET=0.250000,PRECISE=YES") {
		t.Errorf("missing precise sub-GOP start offset:\n%s", playlist)
	}
	// Second file's PDT is its own wall start (media restarts at tick 0).
	if !strings.Contains(playlist, "#EXT-X-PROGRAM-DATE-TIME:2026-06-10T12:00:20.000Z") {
		t.Errorf("missing second-file PDT:\n%s", playlist)
	}
	// The discontinuity must precede the second file's init map.
	disc := strings.Index(playlist, "#EXT-X-DISCONTINUITY")
	secondMap := strings.Index(playlist, "#EXT-X-MAP:URI=\"/b/hls/init.mp4?v=")
	if secondMap == -1 || disc == -1 || disc > secondMap {
		t.Errorf("discontinuity not before second file's map (disc=%d, map=%d):\n%s", disc, secondMap, playlist)
	}
}

// Without wall-clock starts the playlist must omit PDT tags entirely rather
// than emit a bogus epoch.
func TestGenerateHLSPlaylist_NoPDTWithoutFileStarts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.mp4")
	writeSyntheticFMP4(t, path, 5, 90000)

	playlist, err := new(HLSCache).Playlist([]string{path}, []string{"/a"}, nil, 0)
	if err != nil {
		t.Fatalf("playlist: %v", err)
	}
	if strings.Contains(playlist, "PROGRAM-DATE-TIME") {
		t.Errorf("unexpected PDT without fileStarts:\n%s", playlist)
	}
}

// The wall clock anchor stays right in a file that runs for days.
func TestBuildHLSPlaylist_AnchorPast57Hours(t *testing.T) {
	start := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	playlist := buildHLSPlaylist(
		[]hlsPlaylistSegment{{duration: 2, startTick: 60 * 3600 * 90000, videoTS: 90000}},
		[]string{"/api/recordings/7"}, []time.Time{start}, 0)
	if want := "#EXT-X-PROGRAM-DATE-TIME:2026-06-13T00:00:00.000Z"; !strings.Contains(playlist, want) {
		t.Errorf("want %s in:\n%s", want, playlist)
	}
}

func TestGenerateHLSPlaylistReal(t *testing.T) {
	const realPath = "/tmp/test_fmp4.mp4"
	if _, err := os.Stat(realPath); os.IsNotExist(err) {
		t.Skip("skipping: real test file not available at", realPath)
	}

	playlist, err := new(HLSCache).Playlist(
		[]string{realPath},
		[]string{"/recordings/real.mp4"},
		nil,
		0,
	)
	if err != nil {
		t.Fatalf("playlist: %v", err)
	}

	// A 10-minute recording should produce multiple HLS segments
	segmentCount := strings.Count(playlist, "#EXTINF:")
	if segmentCount < 2 {
		t.Errorf("expected multiple HLS segments for a long recording, got %d", segmentCount)
	}

	t.Logf("Generated %d segments from real file", segmentCount)
	t.Logf("Playlist:\n%s", playlist)
}

func TestServeHLSSegment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.mp4")
	writeSyntheticFMP4(t, path, 10, 3000)

	playlist, err := new(HLSCache).Playlist([]string{path}, []string{"/test"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	buf := readPlaylistChunks(t, path, playlist)[0]
	if len(buf) < 8 || string(buf[4:8]) != "moof" {
		t.Fatal("expected a movie fragment")
	}
}

func TestHLSLegacyCameraSamplesPreservePictureTiming(t *testing.T) {
	src := filepath.Join("testdata", "sample_segment.mp4")
	playlist, err := new(HLSCache).Playlist([]string{src}, []string{"/test"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var next uint64
	var count int
	for _, buf := range readPlaylistChunks(t, src, playlist) {
		var parts fmp4.Parts
		if err := parts.Unmarshal(buf); err != nil {
			t.Fatal(err)
		}
		for _, part := range parts {
			tr := part.Tracks[0]
			if tr.BaseTime != next {
				t.Fatalf("fragment starts at %d, want %d", tr.BaseTime, next)
			}
			for _, sample := range tr.Samples {
				var au h264.AVCC
				if err := au.Unmarshal(sample.Payload); err != nil {
					t.Fatal(err)
				}
				for _, nal := range au {
					switch nal[0] & 31 {
					case 6, 7, 8:
						t.Fatalf("sample %d still contains NAL type %d", count, nal[0]&31)
					}
				}
				next += uint64(sample.Duration)
				count++
			}
		}
	}
	if count != 2070 || next != 1978*9000 {
		t.Fatalf("got %d pictures spanning %d ticks, want 2070 over 197.8s", count, next)
	}
}

func TestHLSAppendKeepsPublishedChunks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "growing.mp4")
	full := filepath.Join(dir, "full.mp4")
	writeSyntheticFMP4(t, path, 2, 90000)
	writeSyntheticFMP4(t, full, 3, 90000)
	complete, err := os.ReadFile(full)
	if err != nil {
		t.Fatal(err)
	}
	var cache HLSCache
	playlist := func() string {
		t.Helper()
		p, err := cache.Playlist([]string{path}, []string{"/test"}, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	old := playlist()
	before := readPlaylistChunks(t, path, old)[0]
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(complete[info.Size():]); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	fresh := playlist()
	if !strings.Contains(fresh, "#EXTINF:3.000000,") || bytes.Equal(readPlaylistChunks(t, path, fresh)[0], before) {
		t.Fatal("new playlist did not include third fragment")
	}
	if !bytes.Equal(readPlaylistChunks(t, path, old)[0], before) {
		t.Fatal("append changed the last chunk of an earlier playlist")
	}
	_, tail, ok := strings.Cut(old, "/hls/init.mp4?v=")
	version, _, _ := strings.Cut(tail, "\"")
	if !ok {
		t.Fatal("missing versioned init")
	}
	if _, err := cache.ReadInit(path, &version); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(full, path); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.ReadSegment(path, 0, &version); !os.IsNotExist(err) {
		t.Fatalf("replaced file accepted previous version: %v", err)
	}
}

func TestHLSUnfinishedInitDoesNotBlockOtherRecordings(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.mp4")
	partial := filepath.Join(dir, "partial.mp4")
	writeSyntheticFMP4(t, good, 2, 90000)
	if err := os.WriteFile(partial, []byte("\x00\x00\x00\x08ftyp\x00\x00\x00\x00moov"), 0600); err != nil {
		t.Fatal(err)
	}
	var cache HLSCache
	if _, err := cache.Playlist([]string{partial}, []string{"/bad"}, nil, 0); err == nil {
		t.Fatal("empty playlist accepted")
	}
	p, err := cache.Playlist([]string{good, partial}, []string{"/good", "/bad"}, nil, 0)
	if err != nil || strings.Contains(p, "/bad") || !strings.Contains(p, "/good/hls/") {
		t.Fatalf("expected just the complete recording, got %q, %v", p, err)
	}
}

func TestHLSOmitsPendingDataOffset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.mp4")
	writeSyntheticFMP4(t, path, 3, 90000)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Part.Marshal writes mdat before filling in the trun data offset.
	pos := bytes.LastIndex(data, []byte("trun"))
	if pos < 0 || data[pos+7]&1 == 0 || binary.BigEndian.Uint32(data[pos+12:]) == 0 {
		t.Fatal("missing explicit data offset in fixture")
	}
	clear(data[pos+12 : pos+16])
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	p, err := new(HLSCache).Playlist([]string{path}, []string{"/test"}, nil, 0)
	if err != nil || !strings.Contains(p, "#EXTINF:2.000000,") {
		t.Fatalf("expected just two ready fragments, got %q, %v", p, err)
	}
	readPlaylistChunks(t, path, p)
}

func TestHLSMetadataFragmentPreservesAudioAndNextPicture(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metadata.mp4")
	writeMultiTrackFMP4(t, path, 3, 90000, 16000)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	first := bytes.Index(data, []byte("mdat"))
	second := first + 4 + bytes.Index(data[first+4:], []byte("mdat"))
	if first < 0 || second <= first+4 || data[second+8] != 0x65 {
		t.Fatal("missing second IDR in fixture")
	}
	data[second+8] = 0x06
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	b, err := new(HLSCache).ReadSegment(path, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	var parts fmp4.Parts
	if err := parts.Unmarshal(b); err != nil {
		t.Fatal(err)
	}
	var video, audio int
	for _, part := range parts {
		tr := part.Tracks[0]
		if tr.ID == 2 {
			if tr.BaseTime != uint64(audio*16000) {
				t.Fatal("audio timestamp changed")
			}
			audio++
		} else {
			if tr.BaseTime != uint64(video*180000) || (video == 0 && tr.Samples[0].Duration != 180000) {
				t.Fatal("dropped metadata shifted video timing")
			}
			video++
		}
	}
	if video != 2 || audio != 3 {
		t.Fatalf("got video %d, audio %d", video, audio)
	}
}

func TestHLSOverlappingReadsKeepRecordingInUse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "active.mp4")
	writeSyntheticFMP4(t, path, 4, 90000)
	markHLSPathInUse(path)
	_, err := new(HLSCache).ReadSegment(path, 0, nil)
	stillBusy := HLSPathInUse(path)
	unmarkHLSPathInUse(path)
	if err != nil {
		t.Fatal(err)
	}
	if !stillBusy || HLSPathInUse(path) {
		t.Fatal("recompression must wait until both readers finish")
	}
}
