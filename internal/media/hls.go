package media

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
)

// Recompression checks for active readers before replacing a recording.
var hlsReaders = struct {
	sync.Mutex
	counts map[string]int
}{counts: make(map[string]int)}

func markHLSPathInUse(path string) {
	hlsReaders.Lock()
	defer hlsReaders.Unlock()
	hlsReaders.counts[path]++
}

func unmarkHLSPathInUse(path string) {
	hlsReaders.Lock()
	defer hlsReaders.Unlock()
	if hlsReaders.counts[path] <= 1 {
		delete(hlsReaders.counts, path)
	} else {
		hlsReaders.counts[path]--
	}
}

// HLSPathInUse reports whether any player is reading the file.
func HLSPathInUse(path string) bool {
	hlsReaders.Lock()
	defer hlsReaders.Unlock()
	return hlsReaders.counts[path] > 0
}

// HLSCache shares immutable recording indexes between playback and timeline previews.
// A chunk URL identifies the same fragment across all playlists.
type HLSCache struct {
	// IndexDir optionally retains recording metadata across restarts.
	IndexDir     string
	pendingSaves atomic.Int32
	// OpenFile binds concurrent reads to the recorder's verified drive.
	// The zero value uses os.Open.
	OpenFile func(string) (*os.File, error)

	mu            sync.Mutex
	files         [64]*recordingIndex
	next          int
	thumbnails    [200]thumbnail
	nextThumbnail int
}

// Recompression replaces the file at the same path. An active recorder
// can also append more fragments to the same file.
func sameRecordingVersion(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (c *HLSCache) index(f *os.File, info os.FileInfo) (*recordingIndex, error) {
	c.mu.Lock()
	for _, idx := range c.files {
		if idx != nil && sameRecordingVersion(info, idx.info) {
			c.mu.Unlock()
			return idx, nil
		}
	}
	c.mu.Unlock()

	key := c.indexKey(f, info)
	if idx := c.loadIndex(key, info); idx != nil {
		c.storeIndex(idx)
		return idx, nil
	}
	idx, err := indexRecording(f, info.Size())
	if err != nil {
		return nil, err
	}
	if len(idx.fragments) == 0 {
		return nil, errNoUsableFragments
	}
	idx.info = info
	c.storeIndex(idx)
	c.saveIndex(key, idx)
	return idx, nil
}

// Keep one version per file so repeated appends don't evict the other
// cameras' recordings. Readers retain their immutable snapshots.
func (c *HLSCache) storeIndex(idx *recordingIndex) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, old := range c.files {
		if old != nil && os.SameFile(old.info, idx.info) {
			// A disk scan can finish after the writer patches the final
			// data offset, even with no visible change to the timestamp.
			if old.info.ModTime().After(idx.info.ModTime()) ||
				(old.info.ModTime().Equal(idx.info.ModTime()) &&
					(old.info.Size() > idx.info.Size() || len(old.fragments) > len(idx.fragments))) {
				return
			}
			c.files[i] = idx
			return
		}
	}
	c.files[c.next] = idx
	c.next = (c.next + 1) % len(c.files)
}

// The recorder appends to the same file, while recompression replaces it.
// Pin the complete fragment count alongside the file identity so an append
// cannot extend an already advertised final chunk, even after cache eviction.
func hlsFileID(info os.FileInfo) string {
	stat := info.Sys().(*syscall.Stat_t)
	sum := sha256.Sum256(fmt.Appendf(nil, "%x:%x", stat.Dev, stat.Ino))
	return fmt.Sprintf("%x", sum[:12])
}

func (c *HLSCache) playlistIndex(path string) (*recordingIndex, error) {
	f, info, _, err := c.openHLSFile(path, nil)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	idx, err := c.index(f, info)
	if err != nil {
		var fileErr *os.PathError
		if errors.As(err, &fileErr) {
			return nil, err
		}
		if !errors.Is(err, errNoUsableFragments) && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			slog.Warn("Skipping unreadable HLS recording", "path", path, "error", err)
		}
		return nil, nil
	}
	return idx, nil
}

// Playlist builds an HLS playlist for one or more fMP4 recordings.
//
// Each file's fragments carry decode times that restart at zero, so an
// EXT-X-DISCONTINUITY is emitted at every file boundary. fileStarts optionally
// supplies each file's wall-clock start (the instant of media tick 0); when
// present, an EXT-X-PROGRAM-DATE-TIME tag anchors the first segment of each
// file so players can map playback positions back to wall-clock time. When the
// requested start falls inside the retained first GOP, EXT-X-START asks the
// player to present the exact offset after decoding that keyframe. Pass nil to
// omit the program-date-time tags.
func (c *HLSCache) Playlist(paths []string, baseURIs []string, fileStarts []time.Time, start time.Duration) (string, error) {
	if err := validateHLSInputs(paths, baseURIs, fileStarts); err != nil {
		return "", err
	}

	var segments []hlsPlaylistSegment
	// Scan pairs concurrently, retaining at most two indexes per request.
	// Consume the results in recording order, including any open errors.
	for base := 0; base < len(paths); base += 2 {
		var indexes [2]*recordingIndex
		var errs [2]error
		var wg sync.WaitGroup
		if base+1 < len(paths) {
			wg.Go(func() { indexes[1], errs[1] = c.playlistIndex(paths[base+1]) })
		}
		indexes[0], errs[0] = c.playlistIndex(paths[base])
		wg.Wait()
		for i, idx := range indexes {
			if errs[i] != nil {
				return "", errs[i]
			}
			if idx == nil {
				continue
			}
			fileIdx := base + i
			first := 0
			if fileIdx == 0 && start > 0 {
				first = firstFragmentForStart(idx.fragments, idx.videoID, idx.scales, start)
			}
			version := hlsFileID(idx.info) + "-" + strconv.Itoa(len(idx.fragments))
			for first < len(idx.fragments) {
				seg, next := idx.chunk(first)
				if seg.duration > 0 {
					seg.fileIdx = fileIdx
					seg.version = version
					segments = append(segments, seg)
				}
				first = next
			}
		}
	}

	if len(segments) == 0 {
		return "", fmt.Errorf("no segments produced")
	}
	return buildHLSPlaylist(segments, baseURIs, fileStarts, start), nil
}

type hlsPlaylistSegment struct {
	fileIdx            int
	version            string
	first              int
	duration           float64
	startTick          uint64
	videoTS            uint32
	byteStart, byteEnd int64
}

// validateHLSInputs rejects argument lists the playlist cannot be built from,
// so a mismatch surfaces here rather than as an index panic further down.
func validateHLSInputs(paths []string, baseURIs []string, fileStarts []time.Time) error {
	if len(paths) == 0 {
		return fmt.Errorf("no paths provided")
	}
	if len(paths) != len(baseURIs) {
		return fmt.Errorf("paths and baseURIs length mismatch")
	}
	if fileStarts != nil && len(fileStarts) != len(paths) {
		return fmt.Errorf("paths and fileStarts length mismatch")
	}
	return nil
}

// chunk uses a file-relative fragment number. Both the playlist and the
// reader stop at the first keyframe after four seconds of video.
func (idx *recordingIndex) chunk(first int) (hlsPlaylistSegment, int) {
	seg := hlsPlaylistSegment{videoTS: idx.scales[idx.videoID], first: -1}
	var ticks uint64
	i := first
	for ; i < len(idx.fragments); i++ {
		frag := &idx.fragments[i]
		v := frag.traf(idx.videoID)
		if v == nil || v.duration == 0 || v.payloadBytes == 0 {
			continue
		}
		if v.isSync && ticks >= 4*uint64(seg.videoTS) {
			break
		}
		if seg.first < 0 {
			if !v.isSync {
				continue
			}
			seg.first = i
			start := withLeadingAudio(idx.fragments, i, idx.videoID)
			seg.byteStart = idx.fragments[start].moofOffset
			seg.startTick = v.decodeTime
		}
		seg.byteEnd = frag.mdatOffset + frag.mdatSize
		ticks += uint64(v.duration)
	}
	seg.duration = float64(ticks) / float64(seg.videoTS)
	return seg, i
}

// hlsTargetDuration reports the EXT-X-TARGETDURATION value, which the longest
// segment rounded up satisfies. Players reject a playlist whose segments run
// longer than the value it declares.
func hlsTargetDuration(segments []hlsPlaylistSegment) int {
	var maxDur float64
	for _, seg := range segments {
		if seg.duration > maxDur {
			maxDur = seg.duration
		}
	}
	target := int(math.Ceil(maxDur))
	if target < 1 {
		return 1
	}
	return target
}

// writeHLSStartTag asks the player to present the exact instant requested when
// that instant falls inside the first segment, which begins at the keyframe
// before it. PRECISE=YES is what makes the player decode from the keyframe and
// still show the requested offset; without it playback snaps to a handful of
// start times.
func writeHLSStartTag(b *strings.Builder, first hlsPlaylistSegment, start time.Duration) {
	if start <= 0 || first.fileIdx != 0 || first.videoTS == 0 {
		return
	}
	firstMediaStart := float64(first.startTick) / float64(first.videoTS)
	preferredStart := start.Seconds() - firstMediaStart
	if preferredStart > 0.001 {
		fmt.Fprintf(b, "#EXT-X-START:TIME-OFFSET=%.6f,PRECISE=YES\n", preferredStart)
	}
}

func buildHLSPlaylist(segments []hlsPlaylistSegment, baseURIs []string, fileStarts []time.Time, start time.Duration) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	b.WriteString("#EXT-X-VERSION:7\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", hlsTargetDuration(segments))
	b.WriteString("#EXT-X-PLAYLIST-TYPE:VOD\n")
	writeHLSStartTag(&b, segments[0], start)

	lastFileIdx := -1
	for _, seg := range segments {
		if seg.fileIdx != lastFileIdx {
			if lastFileIdx != -1 {
				// Decode times restart at zero in every file; without an
				// explicit discontinuity players treat the jump backwards as
				// corrupt input or stall trying to reconcile timestamps.
				b.WriteString("#EXT-X-DISCONTINUITY\n")
			}
			// Init segment served directly (not byte-range) for Safari compatibility
			fmt.Fprintf(&b, "#EXT-X-MAP:URI=\"%s/hls/init.mp4?v=%s\"\n",
				baseURIs[seg.fileIdx], seg.version)
			if fileStarts != nil {
				// Anchor this discontinuity sequence to wall-clock time:
				// file start (media tick 0) plus the first fragment's offset.
				pdt := fileStarts[seg.fileIdx].Add(
					time.Duration(seg.startTick * uint64(time.Second) / uint64(seg.videoTS)))
				fmt.Fprintf(&b, "#EXT-X-PROGRAM-DATE-TIME:%s\n",
					pdt.UTC().Format("2006-01-02T15:04:05.000Z"))
			}
			lastFileIdx = seg.fileIdx
		}

		fmt.Fprintf(&b, "#EXTINF:%.6f,\n", seg.duration)
		fmt.Fprintf(&b, "%s/hls/%d?v=%s\n", baseURIs[seg.fileIdx], seg.first, seg.version)
	}

	b.WriteString("#EXT-X-ENDLIST\n")

	return b.String()
}

// ReadInit returns the original ftyp and moov after validating their bounds.
func (c *HLSCache) ReadInit(path string, version *string) ([]byte, error) {
	markHLSPathInUse(path)
	defer unmarkHLSPathInUse(path)
	f, _, _, err := c.openHLSFile(path, version)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	_, size, err := readRecordingInit(f)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, size)
	_, err = f.ReadAt(buf, 0)
	return buf, err
}

func (c *HLSCache) openHLSFile(path string, version *string) (*os.File, os.FileInfo, int, error) {
	open := c.OpenFile
	if open == nil {
		open = os.Open
	}
	f, err := open(path)
	if err != nil {
		return nil, nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, 0, err
	}
	var count int
	if version != nil {
		id, n, _ := strings.Cut(*version, "-")
		count, err = strconv.Atoi(n)
		if err != nil || count <= 0 || id != hlsFileID(info) {
			f.Close()
			return nil, nil, 0, os.ErrNotExist
		}
	}
	return f, info, count, nil
}

// ReadSegment resolves the fragment against the same open file it reads.
// Only indexed keyframe boundaries can select byte ranges.
func (c *HLSCache) ReadSegment(path string, first int, version *string) ([]byte, error) {
	markHLSPathInUse(path)
	defer unmarkHLSPathInUse(path)
	f, info, count, err := c.openHLSFile(path, version)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	idx, err := c.index(f, info)
	if err != nil {
		return nil, err
	}
	if version == nil {
		count = len(idx.fragments)
	}
	if first < 0 || first >= count || count > len(idx.fragments) {
		return nil, os.ErrNotExist
	}
	snapshot := *idx
	snapshot.fragments = idx.fragments[:count]
	seg, _ := snapshot.chunk(first)
	if seg.first != first || seg.duration == 0 {
		return nil, os.ErrNotExist
	}
	return readHLSRange(f, seg.byteStart, seg.byteEnd)
}

func readHLSRange(f *os.File, byteStart, byteEnd int64) ([]byte, error) {
	// Audio payloads are opaque AAC, and can resemble length-prefixed H264.
	// Determine video tracks from the init segment before inspecting NAL units.
	init, _, err := readRecordingInit(f)
	if err != nil {
		return nil, fmt.Errorf("read segment init: %w", err)
	}
	avcTracks := make(map[int]bool)
	for _, track := range init.Tracks {
		_, avcTracks[track.ID] = track.Codec.(*codecs.H264)
	}

	buf := make([]byte, byteEnd-byteStart)
	if _, err := f.ReadAt(buf, byteStart); err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}

	// Unmarshal the raw moof+mdat pairs into structured Parts
	var parts fmp4.Parts
	if err := parts.Unmarshal(buf); err != nil {
		return nil, fmt.Errorf("unmarshal fmp4: %w", err)
	}

	// MSE expects one track per moof, even when the recording interleaves them.
	var singleTrackParts fmp4.Parts
	lastPicture := make(map[int]*fmp4.Sample)
	for _, p := range parts {
		for _, tr := range p.Tracks {
			if avcTracks[tr.ID] {
				start := tr.BaseTime
				_, err := cleanAVCSamples(tr, true)
				if errors.Is(err, errNoPictures) && lastPicture[tr.ID] != nil {
					// A metadata-only fragment still accounts for playback
					// time. Keep its audio and hold the preceding picture.
					lastPicture[tr.ID].Duration += uint32(tr.BaseTime - start)
					continue
				}
				if err != nil {
					return nil, fmt.Errorf("clean HLS video: %w", err)
				}
				lastPicture[tr.ID] = tr.Samples[len(tr.Samples)-1]
			}
			singleTrackParts = append(singleTrackParts, &fmp4.Part{
				SequenceNumber: p.SequenceNumber,
				Tracks:         []*fmp4.PartTrack{tr},
			})
		}
	}

	ws := &writeSeeker{buf: &bytes.Buffer{}}
	if err := singleTrackParts.Marshal(ws); err != nil {
		return nil, fmt.Errorf("marshal fmp4: %w", err)
	}

	return ws.buf.Bytes(), nil
}
