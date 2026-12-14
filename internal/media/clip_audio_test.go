package media

import (
	"bytes"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"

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
