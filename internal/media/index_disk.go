package media

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
	"golang.org/x/sys/unix"
)

// Direct mapping bounds the cache without a directory scan or a cleanup job.
// Collisions, old formats and corrupt entries cost one normal recording scan.
const (
	indexSlots    = 1024
	maxIndexBytes = 128 << 10
)

type diskIndex struct {
	Video  uint32
	Scales map[uint32]uint32
	AVC    *codecs.H264
	Parts  []diskPart
}

type diskPart struct {
	Moof, Data, Size, Header int64
	Tracks                   []diskTrack
}

type diskTrack struct {
	ID, Duration uint32
	Time, Bytes  uint64
	Sync         bool
}

// Key the checksum with the open file's identity and change time. A path
// alone can refer to a replacement, even one with the same size and mtime.
func (c *HLSCache) indexKey(f *os.File, info os.FileInfo) string {
	if c.IndexDir == "" || !info.Mode().IsRegular() {
		return ""
	}
	var st unix.Stat_t
	err := unix.Fstat(int(f.Fd()), &st)
	runtime.KeepAlive(f)
	if err != nil || st.Size != info.Size() || st.Mtim.Nano() != info.ModTime().UnixNano() {
		return ""
	}
	return fmt.Sprintf("v1/%s/%d/%d/%d", hlsFileID(info), st.Size, st.Mtim.Nano(), st.Ctim.Nano())
}

func (c *HLSCache) indexPath(key string) string {
	h := sha256.Sum256([]byte(key))
	slot := (int(h[0])<<8 | int(h[1])) % indexSlots
	return filepath.Join(c.IndexDir, fmt.Sprintf("%03x.idx", slot))
}

func (c *HLSCache) loadIndex(key string, info os.FileInfo) *recordingIndex {
	if key == "" {
		return nil
	}
	f, err := os.Open(c.indexPath(key))
	if err != nil {
		return nil
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxIndexBytes+1))
	if err != nil || len(raw) > maxIndexBytes || len(raw) <= sha256.Size {
		return nil
	}
	body := raw[sha256.Size:]
	digest := sha256.Sum256(append([]byte(key), body...))
	if !bytes.Equal(raw[:sha256.Size], digest[:]) {
		return nil
	}
	var d diskIndex
	if json.Unmarshal(body, &d) != nil || d.Scales[d.Video] == 0 || len(d.Parts) == 0 || len(d.Parts) > maxWriterIndexFragments {
		return nil
	}
	idx := &recordingIndex{info: info, videoID: d.Video, scales: d.Scales, avc: d.AVC, fragments: make([]fragment, len(d.Parts))}
	var end int64
	for i, p := range d.Parts {
		if p.Moof < end || p.Data-p.Moof < 8 || p.Header < 8 || p.Size < p.Header || p.Data > info.Size()-p.Size || len(p.Tracks) == 0 {
			return nil
		}
		frag := fragment{moofOffset: p.Moof, moofSize: p.Data - p.Moof, mdatOffset: p.Data, mdatSize: p.Size, mdatHeader: p.Header, trafs: make([]trafEntry, len(p.Tracks))}
		remaining := uint64(p.Size - p.Header)
		for j, tr := range p.Tracks {
			if tr.Bytes > remaining || d.Scales[tr.ID] == 0 {
				return nil
			}
			remaining -= tr.Bytes
			frag.trafs[j] = trafEntry{trackID: tr.ID, decodeTime: tr.Time, duration: tr.Duration, payloadBytes: tr.Bytes, isSync: tr.Sync}
		}
		idx.fragments[i] = frag
		end = p.Data + p.Size
	}
	if end != info.Size() {
		return nil
	}
	return idx
}

func (c *HLSCache) saveIndex(key string, idx *recordingIndex) {
	if key == "" || len(idx.fragments) == 0 || len(idx.fragments) > maxWriterIndexFragments {
		return
	}
	last := idx.fragments[len(idx.fragments)-1]
	if last.mdatOffset+last.mdatSize != idx.info.Size() {
		return
	}
	d := diskIndex{Video: idx.videoID, Scales: idx.scales, AVC: idx.avc, Parts: make([]diskPart, len(idx.fragments))}
	for i, f := range idx.fragments {
		if f.pendingOffset || f.moofOffset+f.moofSize != f.mdatOffset || len(f.trafs) > 8 {
			return
		}
		p := diskPart{Moof: f.moofOffset, Data: f.mdatOffset, Size: f.mdatSize, Header: f.mdatHeader, Tracks: make([]diskTrack, len(f.trafs))}
		for j, tr := range f.trafs {
			p.Tracks[j] = diskTrack{tr.trackID, tr.duration, tr.decodeTime, tr.payloadBytes, tr.isSync}
		}
		d.Parts[i] = p
	}
	body, err := json.Marshal(d)
	if err != nil || len(body)+sha256.Size > maxIndexBytes {
		return
	}
	digest := sha256.Sum256(append([]byte(key), body...))
	if os.MkdirAll(c.IndexDir, 0700) != nil {
		return
	}
	f, err := os.CreateTemp(c.IndexDir, ".index-")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(digest[:], body...))
	if f.Close() != nil || err != nil {
		return
	}
	_ = os.Rename(f.Name(), c.indexPath(key))
}

// Recording never waits for the cache volume. If writes fall behind, the
// viewer can rebuild the metadata from the recording on its first request.
func (c *HLSCache) saveClosedIndex(key string, idx *recordingIndex) {
	if c.pendingSaves.Add(1) > 4 {
		c.pendingSaves.Add(-1)
		return
	}
	go func() {
		defer c.pendingSaves.Add(-1)
		c.saveIndex(key, idx)
	}()
}
