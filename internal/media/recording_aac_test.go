package media

import (
	"bytes"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/rtsp"
)

// Each video picture lasts one 32 kHz AAC frame. The tags identify the
// source frames independently of their position on the recording timeline.
func TestSegmentWriter_AACTimeline(t *testing.T) {
	packet := func(i int) *rtp.Packet {
		p := indexedAAC(i)
		p.SequenceNumber -= 3
		p.Timestamp -= 3 * 1024
		return p
	}
	restarted := func(i int) *rtp.Packet {
		p := packet(i)
		p.SequenceNumber -= 100
		p.Timestamp -= 100 * 1024
		return p
	}
	pair := packet(0)
	pair.Payload = []byte{0, 32, 0, 16, 0, 16, 0, 0, 1, 0}
	afterPair := packet(3)
	afterPair.SequenceNumber--
	first, last := packet(1), packet(1)
	first.Marker = false
	first.Payload = first.Payload[:5]
	last.SequenceNumber++
	last.Payload = []byte{0, 16, 0, 16, 0}
	next := packet(2)
	next.SequenceNumber++
	jitter := packet(1)
	jitter.Timestamp += 3200
	early := packet(1)
	early.Timestamp -= 800
	reset := packet(3)
	reset.Timestamp += 32000 * 60
	switched := packet(3)
	switched.SSRC = 9
	switched.SequenceNumber = packet(0).SequenceNumber
	switched.Timestamp = 200000
	for _, tc := range []struct {
		name     string
		pictures [][]*rtp.Packet
		want     []byte
	}{
		{"wrap", [][]*rtp.Packet{{packet(0), packet(1), packet(2), packet(3)}}, []byte{0, 1, 2, 3}},
		{"loss across wrap", [][]*rtp.Packet{{packet(0)}, {}, {}, {packet(3)}}, []byte{0, 3}},
		{"duplicate", [][]*rtp.Packet{{packet(0)}, {packet(0), packet(1)}}, []byte{0, 1}},
		{"reordered across wrap", [][]*rtp.Packet{{packet(0), packet(1), packet(3), packet(2)}}, []byte{0, 1, 2, 3}},
		{"too late", [][]*rtp.Packet{{packet(0), packet(2)}, {packet(1), packet(3)}}, []byte{0, 2, 3}},
		{"old duplicate", [][]*rtp.Packet{{packet(0), packet(65)}, {packet(0), packet(66)}}, []byte{0, 65, 66}},
		{"sequence restart", [][]*rtp.Packet{{packet(0)}, {restarted(1)}, {restarted(2)}, {restarted(3)}}, []byte{0, 2, 3}},
		{"late start", [][]*rtp.Packet{{}, {}, {packet(2)}}, []byte{2}},
		{"aggregate then loss", [][]*rtp.Packet{{pair, afterPair}}, []byte{0, 1, 3}},
		{"fragment duplicate", [][]*rtp.Packet{{packet(0), first, first, last, next}}, []byte{0, 1, 2}},
		{"lost final fragment", [][]*rtp.Packet{{packet(0), first, next}}, []byte{0, 2}},
		{"jitter", [][]*rtp.Packet{{packet(0), jitter, packet(2)}}, []byte{0, 1, 2}},
		{"loss after lead", [][]*rtp.Packet{{packet(0), jitter, packet(3)}}, []byte{0, 1, 3}},
		{"loss after lag", [][]*rtp.Packet{{packet(0), early, packet(3)}}, []byte{0, 1, 3}},
		{"clock reset", [][]*rtp.Packet{{packet(0)}, {}, {}, {reset}}, []byte{0, 3}},
		{"source change", [][]*rtp.Packet{{packet(0)}, {}, {}, {switched}}, []byte{0, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newAACWriter(t)
			for i, packets := range tc.pictures {
				kind := byte(deltaSlice)
				if i == 0 {
					kind = idrSlice
				}
				if err := sw.WriteVideo(h264TestPacket(uint16(i), uint32(i*2880), kind)); err != nil {
					t.Fatal(err)
				}
				for _, pkt := range packets {
					if err := sw.WriteAudio(pkt); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := sw.Close(); err != nil {
				t.Fatal(err)
			}
			_, parts := recordingParts(t, sw.path)
			checkAACTimeline(t, "file", parts, tc.want)
			playlist, err := new(HLSCache).Playlist([]string{sw.path}, []string{"/test"}, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			var playback fmp4.Parts
			if err := playback.Unmarshal(bytes.Join(readPlaylistChunks(t, sw.path, playlist), nil)); err != nil {
				t.Fatal(err)
			}
			checkAACTimeline(t, "HLS", playback, tc.want)
		})
	}
}

func checkAACTimeline(t *testing.T, source string, parts fmp4.Parts, want []byte) {
	t.Helper()
	var got []byte
	for _, part := range parts {
		for _, tr := range part.Tracks {
			if tr.ID != 2 {
				continue
			}
			tick := tr.BaseTime
			for _, s := range tr.Samples {
				tag := s.Payload[0]
				if tick != uint64(tag)*1024 || s.Duration != 1024 {
					t.Errorf("%s frame %d at %d for %d ticks, want %d for 1024", source, tag, tick, s.Duration, uint64(tag)*1024)
				}
				got = append(got, tag)
				tick += uint64(s.Duration)
			}
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s recorded frames %v, want %v", source, got, want)
	}
}

// A 24 kHz core with a 48 kHz extension advances 2048 RTP ticks per
// 1024-sample frame. One missing packet leaves a single core frame gap.
func TestSegmentWriter_AACExtensionClock(t *testing.T) {
	audio := &rtsp.TrackInfo{Codec: "AAC", ClockRate: 24000, AACRTPRate: 48000, ChannelCount: 1, PayloadType: 97}
	sw, err := NewSegmentWriter(filepath.Join(t.TempDir(), "extension.mp4"), reliabilityVideoTrack(), audio)
	if err != nil {
		t.Fatal(err)
	}
	if err := sw.WriteVideo(h264TestPacket(0, 0, idrSlice)); err != nil {
		t.Fatal(err)
	}
	var want []byte
	for i := range 32 {
		if i == 16 {
			continue
		}
		pkt := indexedAAC(i)
		pkt.Timestamp *= 2
		// Odd RTP steps on either side of one frame cancel in pairs.
		if i < 16 {
			pkt.Timestamp += uint32(i % 2)
		}
		if err := sw.WriteAudio(pkt); err != nil {
			t.Fatal(err)
		}
		want = append(want, byte(i))
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	_, parts := recordingParts(t, sw.path)
	checkAACTimeline(t, "file", parts, want)
}

func TestSegmentWriter_AACMissingClock(t *testing.T) {
	sw, err := NewSegmentWriter(filepath.Join(t.TempDir(), "invalid.mp4"), reliabilityVideoTrack(), &rtsp.TrackInfo{Codec: "AAC", ChannelCount: 1, PayloadType: 97})
	if err != nil {
		t.Fatal(err)
	}
	if err := sw.WriteVideo(h264TestPacket(0, 0, idrSlice)); err != nil {
		t.Fatal(err)
	}
	if err := sw.WriteAudio(indexedAAC(0)); err != nil {
		t.Fatal(err)
	}
	duration, err := sw.Close()
	if err != nil || duration <= 0 || sw.AudioError() == nil {
		t.Fatalf("duration %s, close error %v, audio error %v", duration, err, sw.AudioError())
	}
}
