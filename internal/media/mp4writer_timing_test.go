package media

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/rtsp"
)

// The high profile parameter sets from e2e/fixtures/clip.mp4 allow B-pictures.
func reorderingVideoTrack() *rtsp.TrackInfo {
	return &rtsp.TrackInfo{Codec: "H264", ClockRate: 90000, IsVideo: true,
		SPS: []byte{0x67, 0x64, 0x00, 0x0c, 0xac, 0xd9, 0x41, 0x41, 0x9f, 0x9f, 0x01, 0x10, 0x00, 0x00, 0x03, 0x00, 0x10, 0x00, 0x00, 0x03, 0x01, 0x40, 0xf1, 0x42, 0x99, 0x60},
		PPS: []byte{0x68, 0xeb, 0xe3, 0xcb, 0x22, 0xc0}}
}

func TestSegmentWriter_BackwardsResetBetweenFrames(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first byte
		track *rtsp.TrackInfo
	}{
		{"baseline", 0x41, reliabilityVideoTrack()},
		{"P slice", 0x41, reorderingVideoTrack()},
		{"IDR", 0x65, reorderingVideoTrack()},
		{"delimited IDR", 0x09, reorderingVideoTrack()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw, err := NewSegmentWriter(filepath.Join(t.TempDir(), "reset.mp4"), tc.track, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer sw.Close()
			for i, ts := range []uint32{0, 3000, 6000} {
				kind := byte(0x41)
				if i == 0 {
					kind = 0x65
				}
				if err := sw.WriteVideo(h264TestPacket(uint16(i+1), ts, kind)); err != nil {
					t.Fatal(err)
				}
			}
			pkt := h264TestPacket(4, 4000, tc.first)
			switch tc.first {
			case 9:
				pkt.Payload = []byte{9, 0xf0}
			case 0x41:
				pkt.Payload = []byte{0x41, 0xe0, 0x84}
			}
			err = sw.WriteVideo(pkt)
			if err == nil && tc.first == 9 {
				err = sw.WriteVideo(h264TestPacket(5, 4000, 0x65))
			}
			if !errors.Is(err, ErrTimestampGap) {
				t.Errorf("got %v, want timestamp gap", err)
			}
		})
	}
}

func TestSegmentWriter_AudioLossDuringReordering(t *testing.T) {
	t.Run("first reference", func(t *testing.T) { checkAudioLoss(t, []uint32{0, 18000, 9000, 27000}, 1) })
	t.Run("later reference", func(t *testing.T) { checkAudioLoss(t, []uint32{0, 9000, 27000, 18000, 36000}, 2) })
	t.Run("nested B pictures", func(t *testing.T) { checkAudioLoss(t, []uint32{0, 36000, 18000, 9000, 27000, 45000}, 2) })
}

func checkAudioLoss(t *testing.T, timestamps []uint32, lossAfter int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audio.mp4")
	sw, err := NewSegmentWriter(path, reorderingVideoTrack(), &rtsp.TrackInfo{Codec: "PCMA", ClockRate: 8000, ChannelCount: 1, PayloadType: 8})
	if err != nil {
		t.Fatal(err)
	}
	if err := sw.AudioError(); err != nil {
		sw.Close()
		if os.Getenv("VEDETTA_REQUIRE_AAC") == "1" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	var latest uint32
	for i, ts := range timestamps {
		pkt := h264TestPacket(uint16(i+1), ts, 0x41)
		if i == 0 {
			pkt.Payload[0] = 0x65
		}
		if ts < latest {
			// A STAP-A containing a delimiter followed by a B-slice.
			pkt.Payload = []byte{24, 0, 2, 9, 0xf0, 0, 3, 1, 0xa8, 0x10}
		}
		latest = max(latest, ts)
		if err := sw.WriteVideo(pkt); err != nil {
			sw.Close()
			t.Fatalf("frame %d: %v", i, err)
		}
		if i == lossAfter {
			for _, seq := range []uint16{1, 2, 3, 5, 6, 7} {
				if err := sw.WriteAudio(&rtp.Packet{Header: rtp.Header{SequenceNumber: seq, Timestamp: uint32(seq) * 160, PayloadType: 8, SSRC: 1}, Payload: make([]byte, 160)}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	want := time.Duration(len(timestamps)) * 100 * time.Millisecond
	if d, err := sw.Close(); err != nil || d != want {
		t.Fatalf("got %v, %v, want %v", d, err, want)
	}
	runs, _ := audioRuns(t, path)
	if len(runs) != 2 {
		t.Fatalf("audio runs %v, want both sides of the gap", runs)
	}
	var cache HLSCache
	pl, err := cache.Playlist([]string{path}, []string{"/test"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var parts fmp4.Parts
	if err := parts.Unmarshal(readPlaylistChunks(t, path, pl)[0]); err != nil {
		t.Fatal(err)
	}
	var audio uint64
	var frames int
	for _, p := range parts {
		for _, tr := range p.Tracks {
			if tr.ID == 2 {
				for _, s := range tr.Samples {
					audio += uint64(s.Duration)
				}
				continue
			}
			dts := int64(tr.BaseTime)
			for _, s := range tr.Samples {
				if frames >= len(timestamps) || dts+int64(s.PTSOffset) != int64(timestamps[frames]) {
					t.Fatalf("unexpected HLS picture at %d", dts+int64(s.PTSOffset))
				}
				frames++
				dts += int64(s.Duration)
			}
		}
	}
	if frames != len(timestamps) {
		t.Errorf("HLS returned %d pictures, want %d", frames, len(timestamps))
	}
	if audio != 6*160*6 {
		t.Errorf("HLS returned %d audio ticks, want both runs", audio)
	}
}

func TestSegmentWriter_ReorderingAtByteLimit(t *testing.T) {
	t.Run("before B", func(t *testing.T) { checkByteLimit(t, 0) })
	t.Run("after B", func(t *testing.T) { checkByteLimit(t, 1) })
}

func checkByteLimit(t *testing.T, firstLarge int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "large.mp4")
	sw, err := NewSegmentWriter(path, reorderingVideoTrack(), nil)
	if err != nil {
		t.Fatal(err)
	}
	enc := rtph264.Encoder{PayloadType: 96, PacketizationMode: 1}
	if err := enc.Init(); err != nil {
		t.Fatal(err)
	}
	timestamps := []uint32{0, 18000, 9000, 27000}
	for i, nal := range [][]byte{{0x65, 0x88, 0x84}, {0x41, 0xe0, 0x84}, {1, 0xa8, 0x10}, {0x41, 0xe0, 0x84}} {
		if i == firstLarge || i == firstLarge+1 {
			nal = append(nal, bytes.Repeat([]byte{0xff}, maxPendingPartBytes/2)...)
		}
		packets, err := enc.Encode([][]byte{nal})
		if err != nil {
			t.Fatal(err)
		}
		for _, pkt := range packets {
			pkt.Timestamp = timestamps[i]
			if err := sw.WriteVideo(pkt); err != nil {
				t.Fatalf("frame %d: %v", i, err)
			}
		}
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	_, parts := recordingParts(t, path)
	if len(parts) < 2 {
		t.Fatal("expected a split at the byte limit")
	}
	frame := 0
	for _, part := range parts {
		video := part.Tracks[0]
		dts := int64(video.BaseTime)
		for _, s := range video.Samples {
			pts := dts + int64(s.PTSOffset)
			if frame >= len(timestamps) || pts != int64(timestamps[frame]) || s.PTSOffset < 0 || s.Duration == 0 {
				t.Fatalf("frame %d: decode %d, presentation %d, duration %d", frame, dts, pts, s.Duration)
			}
			dts += int64(s.Duration)
			frame++
		}
	}
	if frame != len(timestamps) {
		t.Errorf("got %d frames, want %d", frame, len(timestamps))
	}
}

func TestSegmentWriter_JoinsReorderedStreamBeforeKeyframe(t *testing.T) {
	sw, err := NewSegmentWriter(filepath.Join(t.TempDir(), "join.mp4"), reorderingVideoTrack(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sw.Close()
	if err := sw.WriteVideo(h264TestPacket(1, 9000, 0x41)); err != nil {
		t.Fatal(err)
	}
	b := h264TestPacket(2, 3000, 0x01)
	b.Payload = []byte{1, 0xa8, 0x10}
	if err := sw.WriteVideo(b); err != nil {
		t.Fatalf("reported gap before recording started: %v", err)
	}
}

func TestSegmentWriter_ReorderingAtParameterSets(t *testing.T) {
	track := reorderingVideoTrack()
	sw, err := NewSegmentWriter(filepath.Join(t.TempDir(), "open.mp4"), track, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sw.Close()
	seq := uint16(0)
	send := func(ts uint32, payload []byte) {
		t.Helper()
		seq++
		p := h264TestPacket(seq, ts, 0x41)
		p.Payload = payload
		if err := sw.WriteVideo(p); err != nil {
			t.Fatalf("timestamp %d: %v", ts, err)
		}
	}
	send(0, []byte{0x65, 0x88, 0x84})
	for i := 1; i <= 117; i++ {
		send(uint32(i*3000), []byte{0x41, 0xe0, 0x84})
	}
	send(360000, track.SPS)
	send(360000, track.PPS)
	send(360000, []byte{0x41, 0xb0, 0x84})
	send(354000, []byte{9, 0xf0})
	send(354000, []byte{1, 0xa8, 0x10})
	send(357000, []byte{1, 0xa8, 0x10})
}

func videoPresentationTimes(t *testing.T, path string) ([]int64, int64) {
	t.Helper()
	_, parts := recordingParts(t, path)
	var got []int64
	var end int64
	for _, part := range parts {
		tr := part.Tracks[0]
		if tr.ID != 1 {
			continue
		}
		end = int64(tr.BaseTime)
		for _, s := range tr.Samples {
			got = append(got, end+int64(s.PTSOffset))
			end += int64(s.Duration)
		}
	}
	return got, end
}

func TestSegmentWriter_MissingSlice(t *testing.T) {
	for _, tc := range []struct {
		name    string
		packets []*rtp.Packet
		want    []int64
	}{
		{"missing middle", []*rtp.Packet{h264TestPacket(2, 9000, deltaSlice), h264TestPacket(4, 9000, deltaSlice)}, []int64{0, 18000, 27000}},
		{"lost end", []*rtp.Packet{h264TestPacket(2, 9000, deltaSlice), fragmentedFrame(3, 9000, deltaSlice, 1)[0]}, []int64{0, 18000, 27000}},
		{"lost start", []*rtp.Packet{fragmentedFrame(2, 9000, deltaSlice, 1)[1], h264TestPacket(4, 9000, deltaSlice)}, []int64{0, 18000, 27000}},
		{"missing first fragment before close", []*rtp.Packet{fragmentedFrame(2, 9000, deltaSlice, 1)[1], h264TestPacket(4, 9000, deltaSlice)}, []int64{0, 18000}},
		{"lost penultimate", []*rtp.Packet{h264TestPacket(2, 9000, deltaSlice), h264TestPacket(4, 9000, deltaSlice)}, []int64{0, 18000}},
		{"intact", []*rtp.Packet{h264TestPacket(2, 9000, deltaSlice), h264TestPacket(3, 9000, deltaSlice)}, []int64{0, 9000, 18000, 27000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newTestVideoWriter(t, "slices.mp4")
			packets := append([]*rtp.Packet{h264TestPacket(1, 0, idrSlice)}, tc.packets...)
			packets = append(packets, h264TestPacket(5, 18000, idrSlice))
			if tc.want[len(tc.want)-1] == 27000 {
				packets = append(packets, h264TestPacket(6, 27000, deltaSlice))
			}
			for _, p := range packets {
				if err := sw.WriteVideo(p); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := sw.Close(); err != nil {
				t.Fatal(err)
			}
			got, end := videoPresentationTimes(t, sw.path)
			if !slices.Equal(got, tc.want) || end != tc.want[len(tc.want)-1]+9000 {
				t.Errorf("presentation %v, end %d, want %v plus one frame", got, end, tc.want)
			}
		})
	}
}

func TestSegmentWriter_MissingSliceBetweenReferences(t *testing.T) {
	for _, name := range []string{"direct", "delimiter", "both lost", "lost after delimiter", "next group"} {
		t.Run(name, func(t *testing.T) {
			sw, err := NewSegmentWriter(filepath.Join(t.TempDir(), "loss.mp4"), reorderingVideoTrack(), nil)
			if err != nil {
				t.Fatal(err)
			}
			send := func(seq uint16, ts uint32, payload []byte) {
				t.Helper()
				p := h264TestPacket(seq, ts, deltaSlice)
				p.Payload = payload
				if err := sw.WriteVideo(p); err != nil {
					t.Fatalf("at %d: %v", ts, err)
				}
			}
			b := []byte{1, 0xa8, 0x10}
			send(1, 0, []byte{0x65, 0x88, 0x84})
			send(2, 9000, []byte{0x41, 0xe0, 0x84})
			if name == "lost after delimiter" {
				send(3, 3000, []byte{9, 0xf0})
				send(5, 3000, []byte{0x1c, 0x41, 0x10}) // FU-A tail of the non-reference B slice
			} else {
				send(3, 3000, b)
				send(5, 3000, b)
			}
			if name == "delimiter" {
				send(6, 6000, []byte{9, 0xf0})
			}
			send(7, 6000, b)
			want := []int64{0, 9000, 6000, 12000}
			if name == "both lost" {
				send(9, 6000, b)
				want = []int64{0, 9000, 12000}
			}
			send(10, 12000, []byte{0x41, 0xe0, 0x84})
			if name == "next group" {
				send(11, 18000, []byte{0x41, 0xe0, 0x84})
				send(12, 15000, b)
				send(14, 15000, b)
				send(15, 24000, []byte{0x41, 0xe0, 0x84})
				send(16, 21000, b)
				send(17, 27000, []byte{0x41, 0xe0, 0x84})
				want = append(want, 18000, 24000, 21000, 27000)
			}
			if _, err := sw.Close(); err != nil {
				t.Fatal(err)
			}
			got, end := videoPresentationTimes(t, sw.path)
			if end != want[len(want)-1]+3000 {
				t.Errorf("end %d, want one frame after %d", end, want[len(want)-1])
			}
			if !slices.Equal(got, want) {
				t.Errorf("presentation %v, want %v", got, want)
			}
		})
	}
}

func TestSegmentWriter_RepeatedSliceLossSplitsAtGap(t *testing.T) {
	sw := newTestVideoWriter(t, "gap.mp4")
	if err := sw.WriteVideo(h264TestPacket(1, 0, idrSlice)); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < 20; i++ {
		for _, seq := range []uint16{uint16(i * 3), uint16(i*3 + 2)} {
			if err := sw.WriteVideo(h264TestPacket(seq, uint32(i*9000), deltaSlice)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := sw.WriteVideo(h264TestPacket(60, 180000, idrSlice)); !errors.Is(err, ErrTimestampGap) || sw.TakeCarry() == nil {
		t.Fatalf("want gap and carried keyframe, got %v", err)
	}
	if d, err := sw.Close(); err != nil || d != 100*time.Millisecond {
		t.Fatalf("segment before the gap lasted %v, want one intact picture: %v", d, err)
	}
}

func TestSegmentWriter_ReferenceLoss(t *testing.T) {
	for _, tc := range []struct {
		name string
		lost byte
		want []int64
	}{
		{"prediction", 0x41, []int64{0, 36000, 45000}},
		{"keyframe", 0x65, []int64{0, 36000, 45000}},
		{"disposable", 0x01, []int64{0, 18000, 27000, 36000, 45000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newTestVideoWriter(t, "recovery.mp4")
			for _, p := range []*rtp.Packet{
				h264TestPacket(1, 0, idrSlice),
				h264TestPacket(2, 9000, tc.lost),
				h264TestPacket(4, 9000, tc.lost),
				h264TestPacket(5, 18000, deltaSlice),
				h264TestPacket(6, 27000, deltaSlice),
				h264TestPacket(7, 36000, idrSlice),
				h264TestPacket(8, 45000, deltaSlice),
			} {
				if err := sw.WriteVideo(p); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := sw.Close(); err != nil {
				t.Fatal(err)
			}
			got, end := videoPresentationTimes(t, sw.path)
			if !slices.Equal(got, tc.want) || end != 54000 {
				t.Fatalf("presentation %v, end %d, want %v ending at 54000", got, end, tc.want)
			}
		})
	}
}

func newReorderingAACWriter(t *testing.T) *SegmentWriter {
	t.Helper()
	sw, err := NewSegmentWriter(filepath.Join(t.TempDir(), "stall.mp4"), reorderingVideoTrack(), &rtsp.TrackInfo{Codec: "AAC", ClockRate: 32000, ChannelCount: 1, PayloadType: 97})
	if err != nil {
		t.Fatal(err)
	}
	return sw
}

func TestSegmentWriter_StallAfterBPicture(t *testing.T) {
	sw := newReorderingAACWriter(t)
	frame := fragmentedFrame(4, 36000, idrSlice, 0xb1)
	for i, ts := range []uint32{0, 27000, 9000, 18000} {
		pkt := h264TestPacket(uint16(i), ts, deltaSlice)
		if i == 0 {
			pkt.Payload[0] = idrSlice
		}
		if i >= 2 {
			pkt.Payload = []byte{1, 0xa8, 0x10}
		}
		if err := sw.WriteVideo(pkt); err != nil {
			t.Fatal(err)
		}
	}
	if err := sw.WriteVideo(frame[0]); err != nil {
		t.Fatal(err)
	}
	for j := range 320 {
		if err := sw.WriteAudio(indexedAAC(j)); err != nil {
			t.Fatal(err)
		}
	}
	if err := sw.WriteVideo(frame[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	_, parts := recordingParts(t, sw.path)
	var pts []int64
	for _, part := range parts {
		for _, tr := range part.Tracks {
			if tr.ID != 1 {
				continue
			}
			dts := int64(tr.BaseTime)
			for _, s := range tr.Samples {
				if s.PTSOffset < 0 {
					t.Errorf("presentation precedes decode at tick %d by %d ticks", dts, -s.PTSOffset)
				}
				pts = append(pts, dts+int64(s.PTSOffset))
				dts += int64(s.Duration)
			}
		}
	}
	if !slices.Equal(pts, []int64{0, 27000, 9000, 18000, 36000}) {
		t.Errorf("picture timestamps %v", pts)
	}
}

func TestSegmentWriter_StalledB(t *testing.T) {
	for _, tc := range []struct {
		name       string
		timestamps []uint32
	}{
		{"before B", []uint32{0, 27000, 9000, 9000, 18000, 36000}},
		{"before reference", []uint32{0, 9000, 36000, 36000, 18000, 27000, 45000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newReorderingAACWriter(t)
			var latest uint32
			for i, ts := range tc.timestamps {
				pkt := h264TestPacket(uint16(i), ts, deltaSlice)
				switch {
				case i == 0:
					pkt.Payload[0] = idrSlice
				case i == 2:
					pkt.Payload = []byte{9, 0xf0}
				case ts < latest:
					pkt.Payload = []byte{1, 0xa8, 0x10}
				}
				latest = max(latest, ts)
				if err := sw.WriteVideo(pkt); err != nil {
					t.Fatalf("packet %d: %v", i, err)
				}
				if i == 2 {
					for j := range maxPendingPartBytes/512 + 512 {
						if err := sw.WriteAudio(sizedAAC(j, 512)); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			if _, err := sw.Close(); err != nil {
				t.Fatal(err)
			}
			pts, _ := videoPresentationTimes(t, sw.path)
			var want []int64
			for i, ts := range tc.timestamps {
				if i != 2 {
					want = append(want, int64(ts))
				}
			}
			if !slices.Equal(pts, want) {
				t.Errorf("presentation %v, want %v", pts, want)
			}
		})
	}
}

func TestSegmentWriter_StallLargeVideo(t *testing.T) {
	sw := newReorderingAACWriter(t)
	for i := range 10 {
		pkt := h264TestPacket(uint16(i), uint32(i)*9000, deltaSlice)
		if i == 0 {
			pkt.Payload[0] = idrSlice
		}
		if i == 9 {
			pkt.Payload = []byte{9, 0xf0}
		} else if i < 8 {
			pkt.Payload = append(pkt.Payload, make([]byte, (1<<20)-32)...)
		}
		if err := sw.WriteVideo(pkt); err != nil {
			t.Fatal(err)
		}
	}
	for j := range 2056 {
		if err := sw.WriteAudio(sizedAAC(j, 512)); err != nil {
			t.Fatal(err)
		}
	}
	if err := sw.WriteVideo(h264TestPacket(10, 81000, deltaSlice)); err != nil {
		t.Fatal(err)
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	_, parts := recordingParts(t, sw.path)
	checkStalledAAC(t, parts, 0, 2056, -1, 28800)
	if len(parts) > 8 {
		t.Errorf("1 MiB of continuous audio produced %d parts", len(parts))
	}
}
