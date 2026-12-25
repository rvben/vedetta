package media

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/rtsp"
)

// resumableStream is two seconds of a camera that reorders its pictures: a
// keyframe every tenth of them, and between those P-pictures sent before the
// B-picture shown ahead of each. AAC audio runs alongside.
func resumableStream(t *testing.T, sw *SegmentWriter, onVideo func(i int, pkt *rtp.Packet)) {
	t.Helper()
	const frame = 9000
	audio := 0
	for i := range 20 {
		shown, payload := i, []byte{0x41, 0xe0, 0x84, byte(i)}
		switch {
		case i%10 == 0:
			payload = []byte{idrSlice, 0x88, 0x84, byte(i)}
		case i%10 == 9: // the last picture of the group is shown where it is sent
		case i%2 == 1:
			shown++
		default:
			shown--
			payload = []byte{1, 0xa8, 0x10, byte(i)}
		}
		pkt := h264TestPacket(uint16(i), uint32(shown*frame), idrSlice)
		pkt.Payload = payload
		onVideo(i, pkt)
		for ; audio*1024 < (i+1)*32000/10; audio++ {
			if err := sw.WriteAudio(indexedAAC(audio)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A segment that could not be split goes on as if the split had never been
// asked for: the same samples, times and fragments, byte for byte.
func TestSegmentWriter_ResumeAfterSplitLeavesNoTrace(t *testing.T) {
	record := func(t *testing.T, splitAt int, anyFrame bool) ([]byte, int) {
		t.Helper()
		sw := newReorderingAACWriter(t)
		splits := 0
		resumableStream(t, sw, func(i int, pkt *rtp.Packet) {
			if i == splitAt {
				request := sw.SplitAtNextKeyframe
				if anyFrame {
					request = sw.SplitAtNextFrame
				}
				if !request() {
					t.Fatal("the writer refused the split")
				}
			}
			err := sw.WriteVideo(pkt)
			if errors.Is(err, ErrSegmentSplit) {
				splits++
				err = sw.Resume(sw.TakeCarry())
			}
			if err != nil {
				t.Fatalf("picture %d: %v", i, err)
			}
		})
		if _, err := sw.Close(); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(sw.path)
		if err != nil {
			t.Fatal(err)
		}
		return data, splits
	}

	want, _ := record(t, -1, false)
	for _, tc := range []struct {
		name     string
		at       int
		anyFrame bool
	}{
		{"keyframe", 5, false},
		{"P-picture", 4, true},
		{"B-picture", 3, true},
		{"picture before a keyframe", 10, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, splits := record(t, tc.at, tc.anyFrame)
			if splits != 1 {
				t.Fatalf("the writer split %d times, want once: nothing was resumed", splits)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("the resumed file differs from one that was never split (%d and %d bytes)", len(got), len(want))
			}
		})
	}
}

// arrivingPicture is a picture and when its packet arrived.
type arrivingPicture struct {
	ts  uint32
	at  time.Duration
	nal byte
}

// A segment that goes on across a timestamp gap keeps the picture before the
// gap on screen until the next one arrived, so media time and wall time stay
// equal. The RTP clock measures the gap; where that clock itself jumped, the
// arrival times do.
func TestSegmentWriter_ResumeAcrossGap(t *testing.T) {
	const frame, ms = 9000, time.Millisecond
	for _, tc := range []struct {
		name string
		in   []arrivingPicture
		want []int64
		end  int64
	}{
		{"stream stalled", []arrivingPicture{
			{0, 0, idrSlice}, {frame, 100 * ms, deltaSlice}, {2 * frame, 200 * ms, deltaSlice},
			// The network delivers this one 40 ms late.
			{32 * frame, 3240 * ms, deltaSlice}, {33 * frame, 3300 * ms, deltaSlice},
		}, []int64{0, frame, 2 * frame, 32 * frame, 33 * frame}, 34 * frame},
		{"clock jumped ahead", []arrivingPicture{
			{0, 0, idrSlice}, {frame, 100 * ms, deltaSlice}, {2 * frame, 200 * ms, deltaSlice},
			{90_000_000, 300 * ms, idrSlice}, {90_000_000 + frame, 400 * ms, deltaSlice},
		}, []int64{0, frame, 2 * frame, 3 * frame, 4 * frame}, 5 * frame},
		{"camera restarted", []arrivingPicture{
			{90_000_000, 0, idrSlice}, {90_000_000 + frame, 100 * ms, deltaSlice}, {90_000_000 + 2*frame, 200 * ms, deltaSlice},
			{0, 60200 * ms, idrSlice}, {frame, 60300 * ms, deltaSlice},
		}, []int64{0, frame, 2 * frame, 602 * frame, 603 * frame}, 604 * frame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newTestVideoWriter(t, "resumed.mp4")
			start := time.Now()
			gaps := 0
			for i, p := range tc.in {
				err := sw.writeVideoAt(h264TestPacket(uint16(i), p.ts, p.nal), start.Add(p.at))
				if errors.Is(err, ErrTimestampGap) {
					gaps++
					err = sw.Resume(sw.TakeCarry())
				}
				if err != nil {
					t.Fatalf("picture %d: %v", i, err)
				}
			}
			if _, err := sw.Close(); err != nil {
				t.Fatal(err)
			}
			if gaps != 1 {
				t.Fatalf("the writer reported %d gaps, want one", gaps)
			}
			got, end := videoPresentationTimes(t, sw.path)
			if !slices.Equal(got, tc.want) || end != tc.end {
				t.Errorf("presentation %v ending at %d, want %v ending at %d", got, end, tc.want, tc.end)
			}
		})
	}
}

// A segment that goes on for days reports its real length. Its ticks times a
// billion pass 64 bits after 57 hours at 90 kHz.
func TestSegmentWriter_DurationPast57Hours(t *testing.T) {
	const step = 12 * time.Hour
	sw := newTestVideoWriter(t, "days.mp4")
	start := time.Now()
	var end time.Duration
	for i := range 7 {
		end = time.Duration(i) * step
		// The camera's clock starts over each time, so the arrival times count.
		err := sw.writeVideoAt(h264TestPacket(uint16(i), uint32(7-i)*9000, idrSlice), start.Add(end))
		if errors.Is(err, ErrTimestampGap) {
			err = sw.Resume(sw.TakeCarry())
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	// The last two pictures are still in memory.
	if got, want := sw.FlushedDuration(), end-2*step; got < want || got > end {
		t.Errorf("the file reports %v on disk, want %v to %v", got, want, end)
	}
	got, err := sw.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got < end || got > end+time.Second {
		t.Errorf("the closed segment reports %v, want %v", got, end)
	}
	f, err := os.Open(sw.path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if read, err := RecordedVideoDuration(f, info.Size()); err != nil || read != got {
		t.Errorf("the file holds %v (%v), the writer reported %v", read, err, got)
	}
}

// Pictures that never arrive whole add up to a gap as well. No picture ends
// the segment there, and the time since the last intact one still counts.
func TestSegmentWriter_ResumeAfterRepeatedLoss(t *testing.T) {
	const frame = 9000
	sw := newTestVideoWriter(t, "lost.mp4")
	start := time.Now()
	write := func(seq uint16, n int, nal byte) error {
		return sw.writeVideoAt(h264TestPacket(seq, uint32(n*frame), nal), start.Add(time.Duration(n)*100*time.Millisecond))
	}
	if err := write(1, 0, idrSlice); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < 20; i++ {
		for _, seq := range []uint16{uint16(i * 3), uint16(i*3 + 2)} {
			if err := write(seq, i, deltaSlice); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := write(60, 20, idrSlice); !errors.Is(err, ErrTimestampGap) {
		t.Fatalf("want a gap, got %v", err)
	}
	if err := sw.Resume(sw.TakeCarry()); err != nil {
		t.Fatal(err)
	}
	if err := write(61, 21, deltaSlice); err != nil {
		t.Fatal(err)
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	got, end := videoPresentationTimes(t, sw.path)
	if want := []int64{0, 20 * frame, 21 * frame}; !slices.Equal(got, want) || end != 22*frame {
		t.Errorf("presentation %v ending at %d, want %v ending at %d", got, end, want, 22*frame)
	}
}

// Sound follows the pictures across a gap, on the camera's own clock while
// that runs on and from the picture it arrived with when the clock restarted.
// Sound that returns before the pictures do must not hold back the rest.
func TestSegmentWriter_ResumeKeepsAudioWithVideo(t *testing.T) {
	const frame = 9000 // 100 ms
	for _, tc := range []struct {
		name    string
		restart bool
		gap     time.Duration
		ahead   int // packets of 20 ms between the gap and the first picture
	}{
		{"stream stalled", false, 3 * time.Second, 0},
		{"stream stalled, sound first", false, time.Minute, 10},
		{"stream stalled, sound seconds ahead", false, time.Minute, 400},
		{"camera restarted", true, time.Minute, 0},
		{"camera restarted, sound first", true, time.Minute, 10},
		{"camera restarted, sound seconds ahead", true, time.Minute, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw, err := NewSegmentWriter(filepath.Join(t.TempDir(), "audio.mp4"), reliabilityVideoTrack(),
				&rtsp.TrackInfo{Codec: "PCMA", ClockRate: 8000, ChannelCount: 1, PayloadType: 8})
			if err != nil {
				t.Fatal(err)
			}
			if sw.recordingAudio == nil || sw.recordingAudio.encoder == nil {
				t.Skip("no AAC encoder")
			}
			start := time.Now()
			videoSeq, audioSeq := uint16(0), uint16(0)
			sound := func(ts, ssrc uint32) {
				audioSeq++
				pkt := audioTestPacket(audioSeq, ts)
				pkt.SSRC = ssrc
				if err := sw.WriteAudio(pkt); err != nil {
					t.Fatal(err)
				}
			}
			play := func(from time.Duration, videoTS, audioTS uint32, ssrc uint32) {
				for i := range 10 {
					nal := byte(deltaSlice)
					if i == 0 {
						nal = idrSlice
					}
					videoSeq++
					at := start.Add(from + time.Duration(i)*100*time.Millisecond)
					err := sw.writeVideoAt(h264TestPacket(videoSeq, videoTS+uint32(i*frame), nal), at)
					if errors.Is(err, ErrTimestampGap) {
						err = sw.Resume(sw.TakeCarry())
					}
					if err != nil {
						t.Fatal(err)
					}
					for j := range 5 {
						sound(audioTS+uint32((i*5+j)*160), ssrc)
					}
				}
			}
			play(0, 0, 0, 1)
			seconds := uint32(tc.gap / time.Second)
			videoTS, audioTS, ssrc := seconds*90000, seconds*8000, uint32(1)
			if tc.restart {
				videoTS, audioTS, ssrc = 4_000_000_000, 77_000, 2
			}
			for i := tc.ahead; i > 0; i-- {
				sound(audioTS-uint32(i*160), ssrc)
			}
			play(tc.gap, videoTS, audioTS, ssrc)
			if _, err := sw.Close(); err != nil {
				t.Fatal(err)
			}
			if err := sw.AudioError(); err != nil {
				t.Fatal(err)
			}
			video, _ := videoPresentationTimes(t, sw.path)
			if want := int64(seconds) * 90000; !slices.Contains(video, want) {
				t.Errorf("pictures at %v, want one at %d", video, want)
			}
			runs, _ := audioRuns(t, sw.path)
			if len(runs) < 2 {
				t.Fatalf("audio runs %v, want one on each side of the gap", runs)
			}
			// One AAC frame (1024 samples) of the encoder's framing either way.
			last, want := runs[len(runs)-1], int64(seconds)*48000
			if d := int64(last[0]) - want; d < -1024 || d > 1024 {
				t.Errorf("audio runs %v, want the last at %d", runs, want)
			}
			if last[1] != 48000 {
				t.Errorf("last audio run has %d samples, want the second of sound sent with the pictures", last[1])
			}
			var total uint64
			for _, run := range runs {
				total += run[1]
			}
			if want := uint64(2*48000 + tc.ahead*960); total != want {
				t.Errorf("%d samples of sound recorded, want all %d", total, want)
			}
		})
	}
}

// aacOnClock is the AAC packet for the sound that starts n frames of 32 ms
// into the stream.
func aacOnClock(n int, ssrc uint32) *rtp.Packet {
	pkt := indexedAAC(n)
	pkt.SSRC = ssrc
	return pkt
}

// The last picture before a stall can be lost, with the sound of the stall
// waiting for it. That sound has its place before the picture that recording
// resumes at, also when it is the first of the file.
func TestSegmentWriter_ResumeKeepsSoundOfTheStall(t *testing.T) {
	const frame = 2880 // 32 ms, as one AAC frame
	const lost, resumes, frames = 30, 230, 260
	for name, starts := range map[string]int{"sound throughout": 0, "sound starts in the stall": lost + 1} {
		t.Run(name, func(t *testing.T) {
			sw := newAACWriter(t)
			start := time.Now()
			seq := uint16(0)
			for i := range frames {
				packets, nal := 1, byte(deltaSlice)
				switch {
				case i == 0 || i == resumes:
					nal = idrSlice
				case i == lost:
					packets = 2 // around one that is missing
				case i > lost && i < resumes:
					packets = 0
				}
				for range packets {
					err := sw.writeVideoAt(h264TestPacket(seq, uint32(i*frame), nal), start.Add(time.Duration(i)*32*time.Millisecond))
					if gap := errors.Is(err, ErrTimestampGap); gap != (i == resumes) {
						t.Fatalf("picture %d: %v", i, err)
					} else if gap {
						err = sw.Resume(sw.TakeCarry())
					}
					if err != nil {
						t.Fatal(err)
					}
					seq += uint16(packets)
				}
				if i == lost {
					seq--
				}
				if i >= starts {
					if err := sw.WriteAudio(aacOnClock(i, 1)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := sw.Close(); err != nil {
				t.Fatal(err)
			}
			if video, _ := videoPresentationTimes(t, sw.path); !slices.Contains(video, resumes*frame) {
				t.Errorf("pictures at %v, want one at %d", video, resumes*frame)
			}
			runs, _ := audioRuns(t, sw.path)
			if len(runs) != 1 || runs[0][1] != uint64(frames-starts)*1024 {
				t.Fatalf("audio runs %v, want one of %d samples", runs, (frames-starts)*1024)
			}
			// Sound starts with the picture on screen, one frame either way.
			if d := int64(runs[0][0]) - int64(starts)*1024; d < -1024 || d > 1024 {
				t.Errorf("the sound starts at %d, want %d", runs[0][0], starts*1024)
			}
		})
	}
}

// A camera can send its sound well after the pictures it belongs to. Only a
// gap makes sound catch up with the picture.
func TestSegmentWriter_LateSoundStaysContiguous(t *testing.T) {
	const frame, late, frames = 2880, 40, 120
	sw := newAACWriter(t)
	for i := range frames {
		nal := byte(deltaSlice)
		if i%30 == 0 {
			nal = idrSlice
		}
		if err := sw.WriteVideo(h264TestPacket(uint16(i), uint32(i*frame), nal)); err != nil {
			t.Fatal(err)
		}
		// The first packet sets where the sound starts.
		if i == 0 || i > late {
			if err := sw.WriteAudio(aacOnClock(max(0, i-late), 1)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	if runs, _ := audioRuns(t, sw.path); !slices.Equal(runs, [][2]uint64{{0, (frames - late) * 1024}}) {
		t.Errorf("audio runs %v, want one of %d samples", runs, (frames-late)*1024)
	}
}

// An AAC frame can start before the first picture after a restart and end after
// it. It belongs with that picture, and so does the sound that follows.
func TestSegmentWriter_ResumeInTheMiddleOfAnAACFrame(t *testing.T) {
	const frame, before, frames = 2880, 30, 60
	sw := newAACWriter(t)
	start := time.Now()
	sound := func(pkt *rtp.Packet) {
		if err := sw.WriteAudio(pkt); err != nil {
			t.Fatal(err)
		}
	}
	whole := aacOnClock(before, 2)
	first, last := *whole, *whole
	first.Marker, first.Payload = false, whole.Payload[:5]
	last.SequenceNumber++
	last.Payload = append(slices.Clone(whole.Payload[:4]), whole.Payload[5:]...)
	for i := range frames {
		at, ts, nal, ssrc := start.Add(time.Duration(i)*32*time.Millisecond), uint32(i*frame), byte(deltaSlice), uint32(1)
		if i == 0 || i == before {
			nal = idrSlice
		}
		if i >= before {
			at, ts, ssrc = at.Add(time.Minute), ts+4_000_000_000, 2
		}
		if i == before {
			sound(&first)
		}
		err := sw.writeVideoAt(h264TestPacket(uint16(i), ts, nal), at)
		if gap := errors.Is(err, ErrTimestampGap); gap != (i == before) {
			t.Fatalf("picture %d: %v", i, err)
		} else if gap {
			err = sw.Resume(sw.TakeCarry())
		}
		if err != nil {
			t.Fatal(err)
		}
		if i == before {
			sound(&last)
			continue
		}
		pkt := aacOnClock(i, ssrc)
		if i > before {
			pkt.SequenceNumber++
		}
		sound(pkt)
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	video, _ := videoPresentationTimes(t, sw.path)
	if len(video) != frames {
		t.Fatalf("%d pictures recorded, want %d", len(video), frames)
	}
	resumed := uint64(video[before]) * 32000 / 90000
	if runs, _ := audioRuns(t, sw.path); !slices.Equal(runs, [][2]uint64{{0, before * 1024}, {resumed, (frames - before) * 1024}}) {
		t.Errorf("audio runs %v, want %d samples from 0 and %d from %d, where the picture resumes",
			runs, before*1024, (frames-before)*1024, resumed)
	}
}
