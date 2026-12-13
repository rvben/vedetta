package media

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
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
