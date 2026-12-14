package media

import (
	"bytes"
	"math"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
)

// Bound unsolicited cache entries even on long segments or all-IDR streams.
// Beyond this point a reader can still index the file on demand.
const maxWriterIndexFragments = 4096

// Freeze the parameters written to moov. In-band parameter sets can change
// later, while a reader opening this file still starts from the original pair.
func (sw *SegmentWriter) startIndex(tracks []*fmp4.InitTrack) {
	info, err := sw.f.Stat()
	if err != nil {
		return
	}
	scales := make(map[uint32]uint32, len(tracks))
	for _, tr := range tracks {
		scales[uint32(tr.ID)] = tr.TimeScale
	}
	sw.index = &recordingIndex{
		info: info, videoID: uint32(sw.videoTrackID), scales: scales,
		avc: &codecs.H264{SPS: bytes.Clone(sw.videoSPS), PPS: bytes.Clone(sw.videoPPS)},
	}
}

// Part.Marshal writes one moof and an eight-byte mdat header followed by
// the sample payloads. Derive the boundary from the actual file size, since
// optional sample flags and composition times change the size of the moof.
func (sw *SegmentWriter) indexPart(tracks []*fmp4.PartTrack) {
	frag := fragment{mdatHeader: 8, mdatSize: 8, trafs: make([]trafEntry, len(tracks))}
	for i, tr := range tracks {
		if len(tr.Samples) == 0 {
			sw.index = nil
			return
		}
		entry := trafEntry{trackID: uint32(tr.ID), decodeTime: tr.BaseTime, isSync: !tr.Samples[0].IsNonSyncSample}
		for _, sample := range tr.Samples {
			if sample.Duration > math.MaxUint32-entry.duration {
				sw.index = nil
				return
			}
			entry.duration += sample.Duration
			entry.payloadBytes += uint64(len(sample.Payload))
		}
		frag.trafs[i] = entry
		frag.mdatSize += int64(entry.payloadBytes)
	}
	sw.publishFragment(frag)
}

// Publish only after the muxer has patched all data offsets. A failed stat
// disables indexing for this segment, leaving readers to scan it on demand.
func (sw *SegmentWriter) publishFragment(frag fragment) {
	if len(sw.index.fragments) >= maxWriterIndexFragments {
		sw.index = nil
		return
	}
	info, err := sw.f.Stat()
	if err != nil {
		sw.index = nil
		return
	}
	frag.moofOffset = sw.index.info.Size()
	frag.mdatOffset = info.Size() - frag.mdatSize
	frag.moofSize = frag.mdatOffset - frag.moofOffset
	if frag.moofSize < 8 {
		sw.index = nil
		return
	}

	// Only the writer appends. Earlier snapshots keep their slice length and
	// no track entry or parameter set is modified after publication.
	next := *sw.index
	next.info = info
	next.fragments = append(next.fragments, frag)
	sw.index = &next
	sw.playback.storeIndex(sw.index)
}
