package media

import (
	"bytes"
	"encoding/binary"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/rtsp"
)

// Three AAC packets arrive with each picture. Losing the middle one on
// the second keyframe makes the recorder flush audio before its picture.
func TestClipAACBeforeKeyframe(t *testing.T) {
	for _, tc := range []struct {
		name        string
		videoStart  uint64
		seek        time.Duration
		videoOffset uint64
	}{
		{"at keyframe", 17280, 192 * time.Millisecond, 0},
		{"in audio gap", 17280, 224 * time.Millisecond, 0},
		// The keyframe arrives 16 ms after the start of its first AAC frame.
		{"unaligned", 18720, 224 * time.Millisecond, 1440},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newAACWriter(t)
			for i, ts := range []uint64{0, 8640, tc.videoStart, tc.videoStart + 8640} {
				kind := byte(deltaSlice)
				if i%2 == 0 {
					kind = idrSlice
				}
				if err := sw.WriteVideo(h264TestPacket(uint16(i), uint32(ts), kind)); err != nil {
					t.Fatal(err)
				}
				for j := 3 * i; j < 3*i+3; j++ {
					if j == 7 {
						continue
					}
					if err := sw.WriteAudio(indexedAAC(j)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := sw.Close(); err != nil {
				t.Fatal(err)
			}
			_, src := recordingParts(t, sw.path)
			checkAACTimeline(t, "source", src, []byte{0, 1, 2, 3, 4, 5, 6, 8, 9, 10, 11})

			path := filepath.Join(t.TempDir(), "clip.mp4")
			if err := writeTestClip(t, path, ClipInput{Path: sw.path, Start: tc.seek, End: 400 * time.Millisecond}); err != nil {
				t.Fatal(err)
			}
			_, parts := recordingParts(t, path)
			checkClipStart(t, "clip", parts, tc.videoOffset, 0)

			var trim bytes.Buffer
			if err := TrimMP4ToWriter(sw.path, &trim, tc.seek); err != nil {
				t.Fatal(err)
			}
			var trimmed fmp4.Parts
			if err := trimmed.Unmarshal(trim.Bytes()); err != nil {
				t.Fatal(err)
			}
			checkClipStart(t, "trim", trimmed, tc.videoOffset, 0)

			playlist, err := new(HLSCache).Playlist([]string{sw.path}, []string{"/test"}, nil, tc.seek)
			if err != nil {
				t.Fatal(err)
			}
			var hls fmp4.Parts
			if err := hls.Unmarshal(bytes.Join(readPlaylistChunks(t, sw.path, playlist), nil)); err != nil {
				t.Fatal(err)
			}
			checkClipStart(t, "HLS", hls, tc.videoStart, 6144)
		})
	}
}

type stalledKeyframe struct {
	name                                    string
	partial, delimiter, next, reorder, loss bool
	frameSize, completeAfter                int
}

// The final keyframe stays in the depacketizer while audio fills the
// packet queue. A seek to that picture must include the sound heard there.
func TestClipAACStalledOnKeyframe(t *testing.T) {
	for _, tc := range []stalledKeyframe{
		{name: "buffered"},
		{name: "cap fragmented", frameSize: 512, partial: true},
		{name: "cap fragmented loss with reordering", frameSize: 512, partial: true, loss: true, reorder: true},
		{name: "cap after delimiter with reordering", frameSize: 512, delimiter: true, reorder: true, completeAfter: 320},
		{name: "cap delimiter with reordering", frameSize: 512, delimiter: true, reorder: true},
		{name: "after delimiter", delimiter: true},
		{name: "between fragments", partial: true},
		{name: "between fragments with audio loss", partial: true, loss: true},
		{name: "delimiter with audio loss and reordering", delimiter: true, loss: true, reorder: true},
		{name: "between fragments with audio loss and reordering", partial: true, loss: true, reorder: true},
		{name: "following fragment with audio loss and reordering", next: true, loss: true, reorder: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const cut = 4800 * time.Millisecond
			const before = 150 // 32 ms per AAC frame
			total := 470
			end := cut + 100*time.Millisecond
			if tc.frameSize > 0 {
				total = before + maxPendingPartBytes/tc.frameSize + 512
				end = time.Duration(total) * 32 * time.Millisecond
			}
			source := tc.record(t, before, total)
			missing := -1
			if tc.loss {
				missing = before + 1
			}
			for _, window := range []struct {
				start, end   time.Duration
				first, limit int
			}{
				{0, cut, 0, before},
				{cut, end, before, total},
			} {
				path := filepath.Join(t.TempDir(), "clip.mp4")
				if err := writeTestClip(t, path, ClipInput{Path: source, Start: window.start, End: window.end}); err != nil {
					t.Fatal(err)
				}
				_, parts := recordingParts(t, path)
				checkStalledAAC(t, parts, window.first, window.limit, missing, 0)
			}
			playlist, err := new(HLSCache).Playlist([]string{source}, []string{"/test"}, nil, cut)
			if err != nil {
				t.Fatal(err)
			}
			var hls fmp4.Parts
			if err := hls.Unmarshal(bytes.Join(readPlaylistChunks(t, source, playlist), nil)); err != nil {
				t.Fatal(err)
			}
			checkStalledAAC(t, hls, before, total, missing, before*1024)
		})
	}
}

func (tc stalledKeyframe) record(t *testing.T, before, total int) string {
	t.Helper()
	video := reliabilityVideoTrack()
	if tc.reorder {
		video = reorderingVideoTrack()
	}
	sw, err := NewSegmentWriter(filepath.Join(t.TempDir(), "stall.mp4"), video, &rtsp.TrackInfo{Codec: "AAC", ClockRate: 32000, ChannelCount: 1, PayloadType: 97})
	if err != nil {
		t.Fatal(err)
	}
	last := fragmentedFrame(48, 48*9000, idrSlice, 0xb1)
	if tc.next {
		last = fragmentedFrame(49, 49*9000, deltaSlice, 0xb2)
	}
	if tc.delimiter {
		last[0].Payload = []byte{9, 0xf0}
		last[1] = h264TestPacket(49, 48*9000, idrSlice)
	}
	j := 0
	for i := range 49 {
		kind := byte(deltaSlice)
		if i%24 == 0 {
			kind = idrSlice
		}
		pkt := h264TestPacket(uint16(i), uint32(i*9000), kind)
		if i == 48 && (tc.partial || tc.delimiter) {
			pkt = last[0]
		}
		if err := sw.WriteVideo(pkt); err != nil {
			t.Fatal(err)
		}
		if i == 48 && tc.next {
			if err := sw.WriteVideo(last[0]); err != nil {
				t.Fatal(err)
			}
		}
		end := ((i+1)*100 + 31) / 32
		if i == 48 {
			end = total
		}
		for ; j < end; j++ {
			if tc.loss && j == before+1 {
				continue
			}
			if tc.completeAfter > 0 && j == before+tc.completeAfter {
				if err := sw.WriteVideo(last[1]); err != nil {
					t.Fatal(err)
				}
			}
			if err := sw.WriteAudio(sizedAAC(j, max(2, tc.frameSize))); err != nil {
				t.Fatal(err)
			}
		}
	}
	if (tc.partial || tc.delimiter || tc.next) && tc.completeAfter == 0 {
		if err := sw.WriteVideo(last[1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	return sw.path
}

func checkStalledAAC(t *testing.T, parts fmp4.Parts, first, limit, missing int, base uint64) {
	t.Helper()
	want := first
	for _, part := range parts {
		for _, tr := range part.Tracks {
			if tr.ID != 2 {
				continue
			}
			pos := tr.BaseTime
			for _, s := range tr.Samples {
				if want == missing {
					want++
				}
				tick := base + uint64(want-first)*1024
				if s.Payload[0] != byte(want) || pos != tick {
					t.Fatalf("AAC tag %d at tick %d, want packet %d at %d", s.Payload[0], pos, want, tick)
				}
				pos += uint64(s.Duration)
				want++
			}
		}
	}
	if want != limit {
		t.Errorf("AAC range [%d, %d) ended at packet %d", first, limit, want)
	}
}

// AAC can have a higher clock rate than video and stop before the seek.
func TestTrimMP4AfterHighRateAudioStops(t *testing.T) {
	path := filepath.Join(t.TempDir(), "high-rate.mp4")
	audio := &rtsp.TrackInfo{Codec: "AAC", ClockRate: 96000, ChannelCount: 1, PayloadType: 97}
	sw, err := NewSegmentWriter(path, reliabilityVideoTrack(), audio)
	if err != nil {
		t.Fatal(err)
	}
	for i, kind := range []byte{idrSlice, deltaSlice, idrSlice, deltaSlice} {
		if err := sw.WriteVideo(h264TestPacket(uint16(i), uint32(i*9000), kind)); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := sw.WriteAudio(indexedAAC(0)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := TrimMP4ToWriter(path, &out, 200*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	var parts fmp4.Parts
	if err := parts.Unmarshal(out.Bytes()); err != nil {
		t.Fatal(err)
	}
	if len(parts) != 1 || len(parts[0].Tracks) != 1 || parts[0].Tracks[0].ID != 1 || len(parts[0].Tracks[0].Samples) != 2 {
		t.Fatalf("want two video samples after the seek, got %d fragments", len(parts))
	}
}

func checkClipStart(t *testing.T, source string, parts fmp4.Parts, video, audio uint64) {
	t.Helper()
	var pictures []uint64
	type frame struct {
		tag  byte
		tick uint64
	}
	var frames []frame
	for _, p := range parts {
		for _, tr := range p.Tracks {
			pos := tr.BaseTime
			for _, s := range tr.Samples {
				switch tr.ID {
				case 1:
					pictures = append(pictures, pos)
				case 2:
					frames = append(frames, frame{s.Payload[0], pos})
				}
				pos += uint64(s.Duration)
			}
		}
	}
	if want := []uint64{video, video + 8640}; !slices.Equal(pictures, want) {
		t.Errorf("%s picture ticks %v, want %v", source, pictures, want)
	}
	want := []frame{{6, audio}, {8, audio + 2048}, {9, audio + 3072}, {10, audio + 4096}, {11, audio + 5120}}
	if !slices.Equal(frames, want) {
		t.Errorf("%s AAC frames %v, want %v", source, frames, want)
	}
}

// A stall can end exactly at the byte limit with no audio left in the
// packet queue. Its audio must not move to a subsequent silent keyframe.
func TestClipAACStallEndsAtByteLimit(t *testing.T) {
	t.Run("fragmented keyframe", func(t *testing.T) {
		sw := newAACWriter(t)
		sw.playback = new(HLSCache)
		checkExactStall(t, sw, stallFragmentedIDR(t, sw), 3200)
		checkPublishedIndex(t, sw.playback, sw.path)
	})
	t.Run("lost final fragment", func(t *testing.T) {
		sw := newAACWriter(t)
		stallFragmentedIDR(t, sw)
		checkExactStall(t, sw, nil, 3200)
	})
	t.Run("delimiter before delta", func(t *testing.T) {
		sw := newReorderingAACWriter(t)
		aud := h264TestPacket(2, 18000, 9)
		aud.Payload = []byte{9, 0xf0}
		for _, pkt := range []*rtp.Packet{h264TestPacket(0, 0, idrSlice), h264TestPacket(1, 9000, deltaSlice), aud} {
			if err := sw.WriteVideo(pkt); err != nil {
				t.Fatal(err)
			}
		}
		checkExactStall(t, sw, h264TestPacket(3, 18000, deltaSlice), 6400)
	})
}

func checkExactStall(t *testing.T, sw *SegmentWriter, next *rtp.Packet, audioBase uint64) {
	t.Helper()
	// 64 full drains of the 256-packet queue plus each triggering packet.
	const count = 64 * 257
	videoBytes := 0
	for j := range 2 * count {
		if j == 257 {
			videoBytes = sw.pendingBytes - 257*510
		}
		size := 510
		if j%count == count-1 {
			size = maxPendingPartBytes - 510*(count-1) - videoBytes
		}
		if err := sw.WriteAudio(sizedAAC(j, size)); err != nil {
			t.Fatal(err)
		}
	}
	if sw.pendingBytes != videoBytes || len(sw.queuedAudio) != 0 {
		t.Fatalf("expected two complete spills, still holding %d bytes and %d packets", sw.pendingBytes, len(sw.queuedAudio))
	}
	if next != nil {
		if err := sw.WriteVideo(next); err != nil {
			t.Fatal(err)
		}
	}
	for _, pkt := range []*rtp.Packet{h264TestPacket(4, 27000, deltaSlice), h264TestPacket(5, 36000, idrSlice)} {
		if err := sw.WriteVideo(pkt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	_, parts := recordingParts(t, sw.path)
	checkStalledAAC(t, parts, 0, 2*count, -1, audioBase)
	path := filepath.Join(t.TempDir(), "later.mp4")
	if err := writeTestClip(t, path, ClipInput{Path: sw.path, Start: 400 * time.Millisecond, End: 500 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if got := recordedAACIndexes(t, path); len(got) != 0 {
		t.Errorf("silent keyframe got %d stalled audio frames", len(got))
	}
}

func sizedAAC(j, size int) *rtp.Packet {
	pkt := indexedAAC(j)
	pkt.Payload = append(pkt.Payload, make([]byte, size-2)...)
	binary.BigEndian.PutUint16(pkt.Payload[2:4], uint16(size<<3))
	return pkt
}
