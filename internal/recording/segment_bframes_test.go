package recording

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/pmp4"

	"github.com/rvben/vedetta/internal/media"
	"github.com/rvben/vedetta/internal/rtsp"
)

// The clip contains 20 pictures at 10 fps. Deliver in decode order with
// the original presentation timestamps, including the backward steps.
func TestSegmentRecorderKeepsBFrames(t *testing.T) {
	t.Run("original", func(t *testing.T) { recordBFrames(t, 1, false) })
	t.Run("join mid-frame", func(t *testing.T) { recordBFrames(t, 1, true) })
	// Stretch the same stream so the four-second buffer limit lands
	// between a reference picture and the B-picture displayed before it.
	t.Run("long GOP", func(t *testing.T) { recordBFrames(t, 3, false) })
}

func recordBFrames(t *testing.T, scale int64, joinMidFrame bool) {
	t.Helper()
	f, err := os.Open("../../e2e/fixtures/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var movie pmp4.Presentation
	if err := movie.Unmarshal(f); err != nil {
		t.Fatal(err)
	}
	track := movie.Tracks[0]
	codec := track.Codec.(*codecs.H264)
	packetizer := rtph264.Encoder{PayloadType: 96, PacketizationMode: 1}
	if err := packetizer.Init(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rig := newSessionTestRig(t, ctx)
	rig.src.SetVideoTrack(&rtsp.TrackInfo{Codec: "H264", ClockRate: 90000, IsVideo: true, SPS: codec.SPS, PPS: codec.PPS})
	rig.sr.StartRecording(ctx, "front", rig.url)
	if !rig.waitConsumers(t, 1, 2*time.Second) {
		t.Fatal("recorder never attached")
	}
	var dts int64
	var timestamps []int64
	for _, sample := range track.Samples {
		payload, err := sample.GetPayload()
		if err != nil {
			t.Fatal(err)
		}
		var unit h264.AVCC
		if err := unit.Unmarshal(payload); err != nil {
			t.Fatal(err)
		}
		packets, err := packetizer.Encode(unit)
		if err != nil {
			t.Fatal(err)
		}
		pts := (dts + int64(sample.PTSOffset) - int64(track.Samples[0].PTSOffset)) * 90000 * scale / int64(track.TimeScale)
		if joinMidFrame && len(timestamps) == 0 {
			// A new subscriber can receive just the tail of the preceding picture.
			tail := packets[len(packets)-1].Clone()
			if h264.NALUType(tail.Payload[0]&0x1f) != h264.NALUTypeFUA || tail.Payload[1]&0xc0 != 0x40 {
				t.Fatal("expected a fragmented keyframe")
			}
			tail.SequenceNumber = packets[0].SequenceNumber - 1
			tail.Timestamp = uint32(pts - 22500 - 9000)
			rig.src.SimulateVideoRTPForTest(tail)
		}
		timestamps = append(timestamps, pts)
		for _, p := range packets {
			// Cross the 32-bit RTP wrap during a reordering group.
			p.Timestamp = uint32(pts - 22500)
			rig.src.SimulateVideoRTPForTest(p)
		}
		dts += int64(sample.Duration)
	}
	rig.src.SimulateReconnectForTest()
	rig.sr.StopRecording("front")
	rig.sr.Wait()
	files := rig.sr.AllSegments("front")
	if len(files) != 1 {
		t.Fatalf("got %d recordings, want one", len(files))
	}
	want := 2 * time.Second * time.Duration(scale)
	if d := files[0].EndTime.Sub(files[0].StartTime); d != want {
		t.Errorf("indexed %v, want %v", d, want)
	}
	check := func(t *testing.T, data []byte) {
		t.Helper()
		var parts fmp4.Parts
		if err := parts.Unmarshal(data); err != nil {
			t.Fatal(err)
		}
		frames := 0
		var end int64
		for _, part := range parts {
			video := part.Tracks[0]
			decode := int64(video.BaseTime)
			if decode != end {
				t.Fatalf("fragment starts at %d after %d", decode, end)
			}
			for _, s := range video.Samples {
				if frames >= len(timestamps) {
					t.Fatal("extra sample")
				}
				// Standalone MP4 playback shifts every picture forward if
				// the track contains a negative composition offset.
				if pts := decode + int64(s.PTSOffset); pts != timestamps[frames] || s.PTSOffset < 0 || s.Duration == 0 {
					t.Errorf("sample %d: decode %d, presentation %d, duration %d, want presentation at %d on or after decode", frames, decode, pts, s.Duration, timestamps[frames])
				}
				// HLS ends at the last displayed picture plus its duration.
				if timestamps[frames] == 171000*scale && int64(s.Duration) != 9000*scale {
					t.Errorf("last picture lasts %d ticks, want %d", s.Duration, 9000*scale)
				}
				decode += int64(s.Duration)
				frames++
			}
			end = decode
		}
		if frames != 20 {
			t.Errorf("got %d frames, want 20", frames)
		}
		if end != 180000*scale {
			t.Errorf("video ends at %d ticks, want %d", end, 180000*scale)
		}
	}
	path := files[0].Path
	t.Run("recording", func(t *testing.T) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		i := bytes.Index(data, []byte("moof"))
		if i < 4 {
			t.Fatal("missing video fragment")
		}
		check(t, data[i-4:])
	})
	t.Run("HLS", func(t *testing.T) {
		data, err := new(media.HLSCache).ReadSegment(path, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		check(t, data)
		cached, err := rig.sr.playback.ReadSegment(path, 0, nil)
		if err != nil || !bytes.Equal(cached, data) {
			t.Fatalf("cached segment differs from a fresh scan: %v", err)
		}
	})
}
