package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"time"

	gomp4 "github.com/abema/go-mp4"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"

	"github.com/rvben/vedetta/internal/h264au"
)

// ProbeDuration reads the duration of an MP4 file.
// For standard MP4: reads moov/mvhd. For fMP4: computes from fragments.
func ProbeDuration(path string) (time.Duration, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	return ProbeDurationReader(f)
}

// ProbeDurationReader reads an MP4 duration from a file opened at offset zero.
// The caller owns the file and can keep it on a verified volume.
func ProbeDurationReader(f io.ReadSeeker) (time.Duration, error) {
	// Try moov-based duration first (standard MP4)
	dur, err := probeMoovDuration(f)
	if err == nil && dur > 0 {
		return dur, nil
	}

	// For fMP4 (moov duration is 0 or no moov), compute from fragments
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	return probeFMP4Duration(f)
}

func probeMoovDuration(r io.ReadSeeker) (time.Duration, error) {
	for {
		var boxHeader [8]byte
		if _, err := io.ReadFull(r, boxHeader[:]); err != nil {
			return 0, fmt.Errorf("read box header: %w", err)
		}

		size := int64(binary.BigEndian.Uint32(boxHeader[:4]))
		boxType := string(boxHeader[4:8])

		switch size {
		case 1:
			var extSize [8]byte
			if _, err := io.ReadFull(r, extSize[:]); err != nil {
				return 0, fmt.Errorf("read extended size: %w", err)
			}
			size = int64(binary.BigEndian.Uint64(extSize[:]))
			size -= 16
		case 0:
			return 0, fmt.Errorf("unsupported box size 0")
		default:
			size -= 8
		}

		if boxType == "moov" {
			return findMvhdDuration(r, size)
		}

		if _, err := r.Seek(size, io.SeekCurrent); err != nil {
			return 0, fmt.Errorf("skip box %s: %w", boxType, err)
		}
	}
}

func findMvhdDuration(r io.ReadSeeker, moovSize int64) (time.Duration, error) {
	end, _ := r.Seek(0, io.SeekCurrent)
	end += moovSize

	for {
		pos, _ := r.Seek(0, io.SeekCurrent)
		if pos >= end {
			break
		}

		var boxHeader [8]byte
		if _, err := io.ReadFull(r, boxHeader[:]); err != nil {
			return 0, fmt.Errorf("read box header in moov: %w", err)
		}

		size := int64(binary.BigEndian.Uint32(boxHeader[:4]))
		boxType := string(boxHeader[4:8])

		if size == 1 {
			var extSize [8]byte
			if _, err := io.ReadFull(r, extSize[:]); err != nil {
				return 0, err
			}
			size = int64(binary.BigEndian.Uint64(extSize[:]))
			size -= 16
		} else {
			size -= 8
		}

		if boxType == "mvhd" {
			return parseMvhd(r)
		}

		if _, err := r.Seek(size, io.SeekCurrent); err != nil {
			return 0, err
		}
	}

	return 0, fmt.Errorf("mvhd box not found")
}

func parseMvhd(r io.Reader) (time.Duration, error) {
	var version [1]byte
	if _, err := io.ReadFull(r, version[:]); err != nil {
		return 0, err
	}

	var flags [3]byte
	if _, err := io.ReadFull(r, flags[:]); err != nil {
		return 0, err
	}

	if version[0] == 0 {
		var buf [16]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return 0, err
		}
		timescale := binary.BigEndian.Uint32(buf[8:12])
		duration := binary.BigEndian.Uint32(buf[12:16])
		if timescale == 0 {
			return 0, nil
		}
		return time.Duration(float64(duration) / float64(timescale) * float64(time.Second)), nil
	}

	var buf [28]byte
	if _, err := io.ReadFull(r, buf[:]); err != nil {
		return 0, err
	}
	timescale := binary.BigEndian.Uint32(buf[16:20])
	duration := binary.BigEndian.Uint64(buf[20:28])
	if timescale == 0 {
		return 0, nil
	}
	return time.Duration(float64(duration) / float64(timescale) * float64(time.Second)), nil
}

// probeFMP4Duration computes duration from fMP4 fragments.
func probeFMP4Duration(r io.ReadSeeker) (time.Duration, error) {
	var maxDecodeTime uint64
	var lastDuration uint32
	var timeScale uint32
	// sawStructure separates a file with no samples (a bare init segment, an
	// honest duration of 0) from a file this parser could make no sense of at
	// all (an unknown duration). Reporting the second as 0 hands the caller a
	// plausible number for data that was never read.
	var sawStructure bool

	_, err := gomp4.ReadBoxStructure(r, func(h *gomp4.ReadHandle) (interface{}, error) {
		switch h.BoxInfo.Type {
		case gomp4.BoxTypeMoov():
			return h.Expand()
		case gomp4.BoxTypeTrak():
			return h.Expand()
		case gomp4.BoxTypeMdia():
			return h.Expand()
		case gomp4.BoxTypeMdhd():
			box, _, err := h.ReadPayload()
			if err != nil {
				return nil, err
			}
			mdhd := box.(*gomp4.Mdhd)
			if timeScale == 0 {
				timeScale = mdhd.Timescale
			}
			sawStructure = true
			return nil, nil
		case gomp4.BoxTypeMoof():
			return h.Expand()
		case gomp4.BoxTypeTraf():
			return h.Expand()
		case gomp4.BoxTypeTfdt():
			box, _, err := h.ReadPayload()
			if err != nil {
				return nil, err
			}
			tfdt := box.(*gomp4.Tfdt)
			decodeTime := tfdt.GetBaseMediaDecodeTime()
			if decodeTime >= maxDecodeTime {
				maxDecodeTime = decodeTime
			}
			return nil, nil
		case gomp4.BoxTypeTrun():
			box, _, err := h.ReadPayload()
			if err != nil {
				return nil, err
			}
			trun := box.(*gomp4.Trun)
			var totalDur uint32
			for _, e := range trun.Entries {
				totalDur += e.SampleDuration
			}
			lastDuration = totalDur
			sawStructure = true
			return nil, nil
		}
		return nil, nil
	})
	if err != nil {
		return 0, err
	}
	if !sawStructure {
		return 0, fmt.Errorf("no MP4 track structure found")
	}

	if timeScale == 0 {
		timeScale = 90000
	}

	totalTicks := maxDecodeTime + uint64(lastDuration)
	return time.Duration(float64(totalTicks) / float64(timeScale) * float64(time.Second)), nil
}

// trafEntry is the per-track timing inside a moof.
type trafEntry struct {
	trackID      uint32
	decodeTime   uint64
	duration     uint32
	payloadBytes uint64
	isSync       bool // true if the first sample in this traf is a sync sample (keyframe)
}

// fragment represents a single moof+mdat pair on disk. A moof contains one or
// more trafs (one per track), all sharing the moof's mdat. Per-track timing is
// stored in trafs.
type fragment struct {
	moofOffset    int64
	moofSize      int64
	mdatOffset    int64
	mdatSize      int64
	mdatHeader    int64
	pendingOffset bool
	trafs         []trafEntry
}

// traf returns the entry for trackID, or nil if not present.
func (f *fragment) traf(trackID uint32) *trafEntry {
	for i := range f.trafs {
		if f.trafs[i].trackID == trackID {
			return &f.trafs[i]
		}
	}
	return nil
}

// boxLoc stores the position and size of a top-level box.
type boxLoc struct {
	offset int64
	size   int64
}

// refTrafForWindow picks the traf a fragment's position on the timeline is read
// from. The video track is the canonical clock because a trim window is stated
// in wall time; a fragment carrying no video falls back to whatever track it
// has, so an audio-only tail is still placed rather than dropped.
func refTrafForWindow(frag *fragment, videoTrackID uint32) *trafEntry {
	if t := frag.traf(videoTrackID); t != nil {
		return t
	}
	if len(frag.trafs) > 0 {
		return &frag.trafs[0]
	}
	return nil
}

// tickAt rounds down to the media clock. Split off whole seconds to avoid
// overflowing the nanosecond product or rounding an exact seek back a tick.
func tickAt(offset time.Duration, scale uint32) uint64 {
	if offset <= 0 {
		return 0
	}
	return uint64(offset/time.Second)*uint64(scale) +
		uint64(offset%time.Second)*uint64(scale)/uint64(time.Second)
}

// firstFragmentForStart returns the index of the fragment a trim starting at
// start must begin copying from.
//
// Selecting by window overlap alone begins wherever the window lands, and a
// fragment does not necessarily open on a keyframe: SegmentWriter flushes a
// partial GOP when no keyframe arrives within the expected interval, so a
// recording legitimately contains fragments that open on a P frame. A clip that
// begins on one references a keyframe that is not in the file, and its opening
// frames, the part of an event clip anyone looks at, cannot be decoded.
//
// The index is therefore backed up to the newest preceding fragment that does
// open on a sync sample. The cost is at most one GOP of extra lead-in, and the
// requested window is still covered because the end bound is untouched.
//
// When no preceding fragment opens on a sync sample the overlapping fragment is
// returned unchanged. Such a file has no decodable start point anywhere before
// the window, so backing up further buys no decodability and costs the whole
// file ahead of it. SegmentWriter will not open a file on a non-keyframe, so
// reaching this case means the input was written by something else or was
// truncated ahead of its first GOP.
func firstFragmentForStart(fragments []fragment, videoTrackID uint32, timeScales map[uint32]uint32, start time.Duration) int {
	overlap := -1
	for i := range fragments {
		refTraf := refTrafForWindow(&fragments[i], videoTrackID)
		if refTraf == nil {
			continue
		}
		ts := timeScales[refTraf.trackID]
		if ts == 0 {
			ts = 90000
		}
		if refTraf.decodeTime+uint64(refTraf.duration) <= tickAt(start, ts) {
			continue
		}
		overlap = i
		break
	}
	if overlap < 0 {
		return len(fragments)
	}
	for i := overlap; i >= 0; i-- {
		if t := fragments[i].traf(videoTrackID); t != nil {
			if t.isSync {
				return i
			}
			continue
		}
	}
	return overlap
}

// TrimMP4ToWriter writes a trimmed fMP4 starting at the given offset to w.
// This is used for HTTP playback so the browser receives video starting at
// the requested position without needing client-side seeking.
func TrimMP4ToWriter(inputPath string, w io.Writer, start time.Duration) error {
	in, err := os.Open(inputPath)
	if err != nil {
		return err
	}
	defer in.Close()

	initBoxes, fragments, trackTimeScales, err := indexFile(in)
	if err != nil {
		return fmt.Errorf("index file: %w", err)
	}

	// Copy init segment boxes (ftyp, moov)
	for _, loc := range initBoxes {
		if _, err := in.Seek(loc.offset, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.CopyN(w, in, loc.size); err != nil {
			return err
		}
	}

	videoTrackID := findVideoTrack(fragments, trackTimeScales)

	// Copy fragments from the start offset onward
	var newSeqNum uint32 = 1
	firstIdx := firstFragmentForStart(fragments, videoTrackID, trackTimeScales, start)
	origin, originTS := trimTimelineOrigin(fragments, firstIdx, videoTrackID, trackTimeScales)
	for i, frag := range fragments {
		if i < firstIdx {
			continue
		}
		if refTrafForWindow(&frag, videoTrackID) == nil {
			continue
		}

		if err := copyFragmentAdjusted(in, w, frag, newSeqNum, adjustedFragmentTimes(frag, trackTimeScales, origin, originTS, 0)); err != nil {
			return fmt.Errorf("copy fragment: %w", err)
		}
		newSeqNum++
	}

	return nil
}

// fmp4Index accumulates the structure indexFile reports while the box walk is
// in progress. It is a type rather than a set of locals because the handlers
// share state across sibling boxes: an mdhd carries a timescale but not the
// track it belongs to, and a tfhd describes the traf that opened before it.
type fmp4Index struct {
	initBoxes       []boxLoc
	fragments       []fragment
	trackTimeScales map[uint32]uint32
	currentTrackID  uint32
	currentFrag     *fragment
	currentTraf     *trafEntry
}

// noteInitBox records where an init-segment box sits in the file. A moov is
// expanded so the per-track mdhd timescales nested inside it are visited.
func (ix *fmp4Index) noteInitBox(h *gomp4.ReadHandle) (interface{}, error) {
	ix.initBoxes = append(ix.initBoxes, boxLoc{
		offset: int64(h.BoxInfo.Offset),
		size:   int64(h.BoxInfo.Size),
	})
	if h.BoxInfo.Type == gomp4.BoxTypeMoov() {
		return h.Expand()
	}
	return nil, nil
}

// noteTrackID remembers which track the boxes that follow describe, so the
// mdhd timescale inside the same trak can be attributed to it.
func (ix *fmp4Index) noteTrackID(h *gomp4.ReadHandle) error {
	box, _, err := h.ReadPayload()
	if err != nil {
		return err
	}
	ix.currentTrackID = box.(*gomp4.Tkhd).TrackID
	return nil
}

// noteTimescale records the current track's media timescale, which converts
// that track's decode times and durations into seconds.
func (ix *fmp4Index) noteTimescale(h *gomp4.ReadHandle) error {
	box, _, err := h.ReadPayload()
	if err != nil {
		return err
	}
	if ix.currentTrackID != 0 {
		ix.trackTimeScales[ix.currentTrackID] = box.(*gomp4.Mdhd).Timescale
	}
	return nil
}

// beginFragment opens a fragment at a moof. The fragment is only appended once
// its mdat is reached, since a moof without media contributes nothing.
func (ix *fmp4Index) beginFragment(h *gomp4.ReadHandle) {
	ix.currentFrag = &fragment{
		moofOffset: int64(h.BoxInfo.Offset),
		moofSize:   int64(h.BoxInfo.Size),
	}
	ix.currentTraf = nil
}

// beginTraf adds a per-track entry to the fragment being built and makes it the
// target of the tfhd, tfdt and trun boxes nested inside this traf.
func (ix *fmp4Index) beginTraf() {
	if ix.currentFrag == nil {
		return
	}
	ix.currentFrag.trafs = append(ix.currentFrag.trafs, trafEntry{})
	ix.currentTraf = &ix.currentFrag.trafs[len(ix.currentFrag.trafs)-1]
}

// noteTfhd records the traf's track and its default sync flag. A traf that
// declares no default sample flags is treated as starting on a sync sample,
// which is what a per-GOP recording writes.
func (ix *fmp4Index) noteTfhd(h *gomp4.ReadHandle) error {
	if ix.currentTraf == nil {
		return nil
	}
	box, _, err := h.ReadPayload()
	if err != nil {
		return err
	}
	tfhd := box.(*gomp4.Tfhd)
	ix.currentTraf.trackID = tfhd.TrackID
	if tfhd.GetFlags()&0x000020 != 0 {
		ix.currentTraf.isSync = tfhd.DefaultSampleFlags&0x00010000 == 0
	} else {
		ix.currentTraf.isSync = true
	}
	return nil
}

// noteTfdt records the traf's base media decode time, which places the
// fragment on its track's timeline.
func (ix *fmp4Index) noteTfdt(h *gomp4.ReadHandle) error {
	if ix.currentTraf == nil {
		return nil
	}
	box, _, err := h.ReadPayload()
	if err != nil {
		return err
	}
	ix.currentTraf.decodeTime = box.(*gomp4.Tfdt).GetBaseMediaDecodeTime()
	return nil
}

// noteTrun adds the run's sample durations to the traf and refines its sync
// flag from the run's own flags, which are more specific than the tfhd default.
func (ix *fmp4Index) noteTrun(h *gomp4.ReadHandle) error {
	if ix.currentTraf == nil {
		return nil
	}
	box, _, err := h.ReadPayload()
	if err != nil {
		return err
	}
	trun := box.(*gomp4.Trun)
	var totalDur uint32
	for _, e := range trun.Entries {
		totalDur += e.SampleDuration
		ix.currentTraf.payloadBytes += uint64(e.SampleSize)
	}
	ix.currentTraf.duration += totalDur

	trunFlags := trun.GetFlags()
	// The recorder fills in each track's data offset after writing mdat.
	if trunFlags&1 != 0 && trun.DataOffset == 0 {
		ix.currentFrag.pendingOffset = true
	}
	if trunFlags&0x000004 != 0 {
		ix.currentTraf.isSync = trun.FirstSampleFlags&0x00010000 == 0
	} else if trunFlags&0x000400 != 0 && len(trun.Entries) > 0 {
		ix.currentTraf.isSync = trun.Entries[0].SampleFlags&0x00010000 == 0
	}
	return nil
}

// endFragment closes the open fragment at its mdat and records it. The mdat is
// the fragment's media, so its offset and size complete the entry.
func (ix *fmp4Index) endFragment(h *gomp4.ReadHandle) {
	if ix.currentFrag == nil {
		return
	}
	ix.currentFrag.mdatOffset = int64(h.BoxInfo.Offset)
	ix.currentFrag.mdatSize = int64(h.BoxInfo.Size)
	ix.currentFrag.mdatHeader = int64(h.BoxInfo.HeaderSize)
	ix.fragments = append(ix.fragments, *ix.currentFrag)
	ix.currentFrag = nil
	ix.currentTraf = nil
}

// indexFile scans an fMP4 file and returns init box locations, fragment metadata,
// and per-track timescales (from mdhd boxes in the init segment).
func indexFile(r io.ReadSeeker) (initBoxes []boxLoc, fragments []fragment, trackTimeScales map[uint32]uint32, err error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, nil, nil, err
	}

	ix := &fmp4Index{trackTimeScales: make(map[uint32]uint32)}

	// First pass with ReadBoxStructure to get fragment timing info.
	// One fragment is emitted per moof (with one trafEntry per traf inside it).
	_, err = gomp4.ReadBoxStructure(r, func(h *gomp4.ReadHandle) (interface{}, error) {
		switch h.BoxInfo.Type {
		case gomp4.BoxTypeFtyp(), gomp4.BoxTypeMoov(), gomp4.BoxTypeStyp():
			return ix.noteInitBox(h)

		case gomp4.BoxTypeTrak():
			ix.currentTrackID = 0
			return h.Expand()

		case gomp4.BoxTypeTkhd():
			return nil, ix.noteTrackID(h)

		case gomp4.BoxTypeMdia():
			return h.Expand()

		case gomp4.BoxTypeMdhd():
			return nil, ix.noteTimescale(h)

		case gomp4.BoxTypeMoof():
			ix.beginFragment(h)
			return h.Expand()

		case gomp4.BoxTypeTraf():
			ix.beginTraf()
			return h.Expand()

		case gomp4.BoxTypeTfhd():
			return nil, ix.noteTfhd(h)

		case gomp4.BoxTypeTfdt():
			return nil, ix.noteTfdt(h)

		case gomp4.BoxTypeTrun():
			return nil, ix.noteTrun(h)

		case gomp4.BoxTypeMdat():
			ix.endFragment(h)
			return nil, nil
		}
		return nil, nil
	})

	return ix.initBoxes, ix.fragments, ix.trackTimeScales, err
}

// copyFragmentAdjusted copies a moof+mdat pair, rewriting the sequence number
// and base decode time.
func copyFragmentAdjusted(src io.ReadSeeker, dst io.Writer, frag fragment, seqNum uint32, baseTimes map[uint32]uint64) error {
	// Read the entire moof into memory (typically small)
	if _, err := src.Seek(frag.moofOffset, io.SeekStart); err != nil {
		return err
	}
	moofData := make([]byte, frag.moofSize)
	if _, err := io.ReadFull(src, moofData); err != nil {
		return err
	}

	patchMoof(moofData, seqNum, baseTimes)

	if _, err := dst.Write(moofData); err != nil {
		return err
	}

	// Copy mdat as-is
	if _, err := src.Seek(frag.mdatOffset, io.SeekStart); err != nil {
		return err
	}
	_, err := io.CopyN(dst, src, frag.mdatSize)
	return err
}

func completeRecordingFragments(in *os.File, size int64) ([]fragment, map[uint32]uint32, error) {
	_, fragments, scales, err := indexFile(io.NewSectionReader(in, 0, size))
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, nil, err
	}
	for i, frag := range fragments {
		var payload uint64
		for _, tr := range frag.trafs {
			payload += tr.payloadBytes
		}
		if frag.pendingOffset || frag.mdatSize > size-frag.mdatOffset || frag.mdatSize < frag.mdatHeader || payload > uint64(frag.mdatSize-frag.mdatHeader) {
			fragments = fragments[:i]
			break
		}
	}
	return fragments, scales, nil
}

type recordingIndex struct {
	info      os.FileInfo
	fragments []fragment
	scales    map[uint32]uint32
	videoID   uint32
	avc       *codecs.H264
}

func indexRecording(f *os.File, info os.FileInfo) (*recordingIndex, error) {
	init, _, err := readRecordingInit(f)
	if err != nil {
		return nil, err
	}
	frags, scales, err := completeRecordingFragments(f, info.Size())
	if err != nil {
		return nil, err
	}
	var videoID uint32
	var avc *codecs.H264
	for _, track := range init.Tracks {
		if track.Codec.IsVideo() {
			videoID = uint32(track.ID)
			avc, _ = track.Codec.(*codecs.H264)
			break
		}
	}
	if videoID == 0 || scales[videoID] == 0 {
		return nil, errNoUsableFragments
	}
	return &recordingIndex{info: info, fragments: frags, scales: scales, videoID: videoID, avc: avc}, nil
}

// RecordedVideoDuration returns the end of the last complete video
// fragment, using the same clock as SegmentWriter. A partial write may
// include the timing metadata for samples that never reached disk.
func RecordedVideoDuration(f *os.File, info os.FileInfo) (time.Duration, error) {
	idx, err := indexRecording(f, info)
	if err != nil {
		return 0, err
	}
	for i := len(idx.fragments) - 1; i >= 0; i-- {
		video := idx.fragments[i].traf(idx.videoID)
		if video == nil || video.duration == 0 {
			continue
		}
		ticks := video.decodeTime + uint64(video.duration)
		if ticks < video.decodeTime || ticks > math.MaxInt64/uint64(time.Second) {
			return 0, fmt.Errorf("video timestamp out of range")
		}
		return time.Duration(ticks) * time.Second / time.Duration(idx.scales[idx.videoID]), nil
	}
	// A valid video track with no complete samples occupies storage
	// but contributes exactly zero playable time.
	return 0, nil
}

// A growing file may have no complete fragments yet. Skip it when other
// inputs contribute video, and let the event processor retry an empty clip.
var errNoUsableFragments = errors.New("no usable fragments")

var errNoPictures = errors.New("video fragment contains no pictures")

func cleanAVCSamples(track *fmp4.PartTrack, stripParamSets bool) (bool, error) {
	changed := false
	kept := track.Samples[:0]
	for _, sample := range track.Samples {
		var au h264.AVCC
		if err := au.Unmarshal(sample.Payload); err != nil {
			return false, err
		}
		if !slices.ContainsFunc(au, func(nal []byte) bool {
			kind := h264.NALUType(nal[0] & 31)
			return kind >= h264.NALUTypeNonIDR && kind <= h264.NALUTypeIDR
		}) {
			// Hold the preceding picture across metadata-only samples so
			// later pictures and the audio clock stay in sync.
			changed = true
			if len(kept) == 0 {
				track.BaseTime += uint64(sample.Duration)
			} else {
				kept[len(kept)-1].Duration += sample.Duration
			}
			continue
		}
		clean := h264au.DropSEI(au)
		// Safari uses the parameter sets in the HLS init segment. An
		// in-band copy can conflict with avcC and fail the MSE append.
		if stripParamSets {
			clean = slices.DeleteFunc(clean, func(nal []byte) bool {
				kind := h264.NALUType(nal[0] & 31)
				return kind == h264.NALUTypeSPS || kind == h264.NALUTypePPS
			})
		}
		if len(clean) != len(au) {
			changed = true
			payload, err := h264.AVCC(clean).Marshal()
			if err != nil {
				return false, err
			}
			sample.Payload = payload
		}
		kept = append(kept, sample)
	}
	if len(kept) == 0 {
		return false, errNoPictures
	}
	track.Samples = kept
	return changed, nil
}

// writeSeeker wraps a bytes.Buffer to implement io.WriteSeeker for fmp4.Marshal.
type writeSeeker struct {
	buf *bytes.Buffer
	pos int
}

func (ws *writeSeeker) Write(p []byte) (int, error) {
	// If writing past current position, extend the buffer
	if ws.pos < ws.buf.Len() {
		// Overwrite existing bytes
		copy(ws.buf.Bytes()[ws.pos:], p)
		ws.pos += len(p)
		if ws.pos > ws.buf.Len() {
			ws.buf.Truncate(ws.pos)
		}
		return len(p), nil
	}
	n, err := ws.buf.Write(p)
	ws.pos += n
	return n, err
}

func (ws *writeSeeker) Seek(offset int64, whence int) (int64, error) {
	var newPos int
	switch whence {
	case io.SeekStart:
		newPos = int(offset)
	case io.SeekCurrent:
		newPos = ws.pos + int(offset)
	case io.SeekEnd:
		newPos = ws.buf.Len() + int(offset)
	}
	if newPos < 0 {
		return 0, fmt.Errorf("negative seek position")
	}
	// Extend buffer if seeking past end
	if newPos > ws.buf.Len() {
		ws.buf.Write(make([]byte, newPos-ws.buf.Len()))
	}
	ws.pos = newPos
	return int64(newPos), nil
}

// findVideoTrack identifies the video track ID from fragments and timescales.
// It picks the track with the highest timescale (video is typically 90000),
// falling back to the track present in the most fragments.
func findVideoTrack(fragments []fragment, trackTimeScales map[uint32]uint32) uint32 {
	// Try highest timescale first
	var bestID uint32
	var bestTS uint32
	for id, ts := range trackTimeScales {
		if ts > bestTS {
			bestTS = ts
			bestID = id
		}
	}
	if bestID != 0 {
		return bestID
	}

	// Fallback: track present in the most fragments
	counts := make(map[uint32]int)
	for _, f := range fragments {
		for _, tr := range f.trafs {
			counts[tr.trackID]++
		}
	}
	var maxCount int
	for id, c := range counts {
		if c > maxCount {
			maxCount = c
			bestID = id
		}
	}
	return bestID
}

// patchMoof modifies mfhd.SequenceNumber and each traf's tfdt.BaseMediaDecodeTime
// in raw moof bytes. Each traf is patched with the baseTime for its own trackID,
// so video and audio timelines stay independent after rebasing.
func patchMoof(data []byte, seqNum uint32, baseTimes map[uint32]uint64) {
	i := 8 // Skip moof box header
	for i+8 <= len(data) {
		boxSize := int(binary.BigEndian.Uint32(data[i : i+4]))
		boxType := string(data[i+4 : i+8])

		if boxSize < 8 || i+boxSize > len(data) {
			break
		}

		switch boxType {
		case "mfhd":
			if boxSize >= 16 {
				binary.BigEndian.PutUint32(data[i+12:i+16], seqNum)
			}
		case "traf":
			patchTraf(data[i+8:i+boxSize], baseTimes)
		}

		i += boxSize
	}
}

// patchTraf reads the traf's tfhd to learn its trackID, then rewrites its tfdt
// with baseTimes[trackID]. Tracks not present in baseTimes are left untouched.
func patchTraf(data []byte, baseTimes map[uint32]uint64) {
	var trackID uint32
	i := 0
	for i+8 <= len(data) {
		boxSize := int(binary.BigEndian.Uint32(data[i : i+4]))
		boxType := string(data[i+4 : i+8])

		if boxSize < 8 || i+boxSize > len(data) {
			break
		}

		if boxType == "tfhd" && boxSize >= 16 {
			trackID = binary.BigEndian.Uint32(data[i+12 : i+16])
		}

		i += boxSize
	}

	baseTime, ok := baseTimes[trackID]
	if !ok {
		return
	}

	i = 0
	for i+8 <= len(data) {
		boxSize := int(binary.BigEndian.Uint32(data[i : i+4]))
		boxType := string(data[i+4 : i+8])

		if boxSize < 8 || i+boxSize > len(data) {
			break
		}

		if boxType == "tfdt" {
			if boxSize >= 16 {
				version := data[i+8]
				if version == 0 {
					binary.BigEndian.PutUint32(data[i+12:i+16], uint32(baseTime))
				} else if boxSize >= 20 {
					binary.BigEndian.PutUint64(data[i+12:i+20], baseTime)
				}
			}
		}

		i += boxSize
	}
}

// readRecordingInit bounds work to the initialization boxes, independent of
// recording length. Init.Unmarshal itself scans to EOF when given a whole file.
func readRecordingInit(f *os.File) (*fmp4.Init, int64, error) {
	var offset int64
	for offset < 8<<20 {
		var header [16]byte
		if _, err := f.ReadAt(header[:8], offset); err != nil {
			return nil, 0, err
		}
		size := uint64(binary.BigEndian.Uint32(header[:4]))
		minSize := uint64(8)
		if size == 1 {
			if _, err := f.ReadAt(header[8:], offset+8); err != nil {
				return nil, 0, err
			}
			size = binary.BigEndian.Uint64(header[8:])
			minSize = 16
		}
		if size < minSize || size > uint64(8<<20-offset) {
			return nil, 0, fmt.Errorf("invalid recording init box size: %d", size)
		}
		offset += int64(size)
		if string(header[4:8]) == "moov" {
			var init fmp4.Init
			if err := init.Unmarshal(io.NewSectionReader(f, 0, offset)); err != nil {
				return nil, 0, err
			}
			return &init, offset, nil
		}
	}
	return nil, 0, fmt.Errorf("recording init exceeds 8 MiB")
}

// Use one origin for every track. Summing sample durations independently would
// erase RTP loss gaps and move late-starting audio to the beginning of a clip.
func trimTimelineOrigin(fragments []fragment, first int, videoID uint32, scales map[uint32]uint32) (uint64, uint32) {
	for i := first; i < len(fragments); i++ {
		if tr := fragments[i].traf(videoID); tr != nil {
			return tr.decodeTime, scales[videoID]
		}
	}
	return 0, 90000
}

func adjustedFragmentTimes(frag fragment, scales map[uint32]uint32, origin uint64, originTS uint32, offset uint64) map[uint32]uint64 {
	if originTS == 0 {
		originTS = 90000
	}
	bases := make(map[uint32]uint64, len(frag.trafs))
	for _, tr := range frag.trafs {
		scale := uint64(scales[tr.trackID])
		shift := origin * scale / uint64(originTS)
		var base uint64
		if tr.decodeTime > shift {
			base = tr.decodeTime - shift
		}
		bases[tr.trackID] = base + offset*scale/uint64(originTS)
	}
	return bases
}
