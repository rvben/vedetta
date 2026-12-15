package media

import (
	"testing"

	"github.com/pion/rtp"
	"github.com/rvben/vedetta/internal/audio"
	"github.com/rvben/vedetta/internal/rtsp"
)

// Count the samples reaching the codec without including AAC or muxing costs.
type pcmCounter int

func (c *pcmCounter) Encode(samples []int16) ([][]byte, error) {
	*c += pcmCounter(len(samples))
	return nil, nil
}
func (*pcmCounter) Flush() ([][]byte, error) { return nil, nil }
func (*pcmCounter) Delay() int               { return 0 }
func (*pcmCounter) Close()                   {}

func g711PacketStream(t testing.TB) (func(), *pcmCounter) {
	t.Helper()
	var samples pcmCounter
	sw := &SegmentWriter{
		videoTimeScale: 90000, audioTimeScale: 48000, audioRTPRate: 8000,
		recordingAudio: &recordingAudio{
			track:   rtsp.TrackInfo{Codec: "PCMA", ClockRate: 8000, ChannelCount: 1},
			encoder: &samples, factor: 6, resampler: audio.NewUpsampler(6),
		},
	}
	pkt := &rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 8, SSRC: 1}, Payload: make([]byte, 160)}
	for i := range pkt.Payload {
		pkt.Payload[i] = byte(i * 13)
	}
	return func() {
		if err := sw.writeG711Audio(pkt); err != nil {
			t.Fatal(err)
		}
		pkt.SequenceNumber++
		pkt.Timestamp += 160
		sw.videoDTS += 1800
	}, &samples
}

func TestRecordingG711ReusesPCMBuffer(t *testing.T) {
	write, samples := g711PacketStream(t)
	write()
	before := *samples
	allocs := testing.AllocsPerRun(30, write)
	// AllocsPerRun adds a warm-up call.
	if *samples-before != 31*960 || allocs != 0 {
		t.Fatalf("got %d samples and %.1f allocations per packet, want %d samples and no allocations", *samples-before, allocs, 31*960)
	}
}

func BenchmarkRecordingG711ToPCM(b *testing.B) {
	write, _ := g711PacketStream(b)
	b.ReportAllocs()
	for b.Loop() {
		write()
	}
}
