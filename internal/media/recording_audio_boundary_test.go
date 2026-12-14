package media

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/rtsp"
)

// An opening picture is buffered until the next timestamp. Audio arriving
// with that picture belongs at tick zero, including after a long loss.
func TestRecordingConsumer_AACAtKeyframeAfterReferenceLoss(t *testing.T) {
	t.Run("long gap", func(t *testing.T) { checkRecoveryAudio(t, 5) })
	t.Run("exactly two seconds", func(t *testing.T) { checkRecoveryAudio(t, 21) })
}

func checkRecoveryAudio(t *testing.T, lost int) {
	t.Helper()
	audio := &rtsp.TrackInfo{Codec: "AAC", ClockRate: 32000, ChannelCount: 1, PayloadType: 97}
	var files []string
	rc := NewRecordingConsumer(t.TempDir(), "test-cam", time.Minute, recordingSource(reliabilityVideoTrack(), audio), testDiskNoFloor(t), func(info SegmentInfo) {
		if info.SizeBytes > 0 {
			files = append(files, info.Path)
		}
	})
	// 10 fps video and one AAC access unit per 32 ms. Lose a reference
	// slice, then resume on a fragmented keyframe at 4 seconds.
	var seq uint16
	var j int
	for i := range 42 {
		var end *rtp.Packet
		ts := uint32(i * 9000)
		switch i {
		case 0:
			rc.OnVideoRTP(h264TestPacket(seq, ts, idrSlice))
		case lost:
			rc.OnVideoRTP(h264TestPacket(seq, ts, deltaSlice))
			seq += 2
			rc.OnVideoRTP(h264TestPacket(seq, ts, deltaSlice))
		case 40:
			frame := fragmentedFrame(seq, ts, idrSlice, 0xb1)
			rc.OnVideoRTP(frame[0])
			seq++
			end = frame[1]
		default:
			rc.OnVideoRTP(h264TestPacket(seq, ts, deltaSlice))
		}
		seq++
		for ; j*32 < (i+1)*100; j++ {
			rc.OnAudioRTP(indexedAAC(j))
		}
		if end != nil {
			rc.OnVideoRTP(end)
		}
	}
	rc.Close()
	if rc.DroppedPackets() != 0 || len(files) != 2 {
		t.Fatalf("got %d drops and %d files, want no drops and two files", rc.DroppedPackets(), len(files))
	}
	for i, path := range files {
		got := recordedAACIndexes(t, path)
		if i == 0 {
			if len(got) == 0 || got[0] != 0 {
				t.Errorf("opening audio starts with %v, want packet 0", got[:min(4, len(got))])
			}
			if slices.Contains(got, 125) {
				t.Error("the file before the gap includes the first audio packet after recovery")
			}
		} else if want := []byte{125, 126, 127, 128, 129, 130, 131}; !slices.Equal(got, want) {
			t.Errorf("recovered audio %v, want %v", got, want)
		}
	}
}

func indexedAAC(j int) *rtp.Packet {
	// A 16-bit AU header describes one two-byte payload tagged by index.
	return &rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: 97, SequenceNumber: uint16(j), Timestamp: uint32(j * 1024), Marker: true},
		Payload: []byte{0, 16, 0, 16, byte(j), 0},
	}
}

func recordedAACIndexes(t *testing.T, path string) []byte {
	t.Helper()
	_, parts := recordingParts(t, path)
	var got []byte
	for _, part := range parts {
		for _, tr := range part.Tracks {
			if tr.ID != 2 {
				continue
			}
			if tr.BaseTime != uint64(len(got))*1024 {
				t.Fatalf("audio at tick %d after %d samples", tr.BaseTime, len(got))
			}
			for _, s := range tr.Samples {
				got = append(got, s.Payload[0])
			}
		}
	}
	return got
}

func newAACWriter(t *testing.T) *SegmentWriter {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audio.mp4")
	sw, err := NewSegmentWriter(path, reliabilityVideoTrack(), &rtsp.TrackInfo{Codec: "AAC", ClockRate: 32000, ChannelCount: 1, PayloadType: 97})
	if err != nil {
		t.Fatal(err)
	}
	return sw
}

func TestSegmentWriter_AACAtSlowStartup(t *testing.T) {
	sw := newAACWriter(t)
	// At one picture per second, 32 AAC frames start before picture two.
	for i, kind := range []byte{idrSlice, deltaSlice} {
		if err := sw.WriteVideo(h264TestPacket(uint16(i), uint32(i*90000), kind)); err != nil {
			t.Fatal(err)
		}
		for j := i * 32; j < min((i+1)*32, 63); j++ {
			if err := sw.WriteAudio(indexedAAC(j)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	runs, _ := audioRuns(t, sw.path)
	if want := [][2]uint64{{0, 63 * 1024}}; !slices.Equal(runs, want) {
		t.Fatalf("audio runs %v, want %v", runs, want)
	}
}

func TestSegmentWriter_AACAtKeyframeSplit(t *testing.T) {
	t.Run("before keyframe", func(t *testing.T) { checkKeyframeSplit(t, false) })
	t.Run("buffered keyframe", func(t *testing.T) { checkKeyframeSplit(t, true) })
}

// The first audio packet and the next picture arrive in the same clock
// tick. Packet order still places the audio with the opening picture.
func TestSegmentWriter_AACAtSameInstantAsNextPicture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sw := newAACWriter(t)
		if err := sw.WriteVideo(h264TestPacket(0, 0, idrSlice)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
		if err := sw.WriteAudio(indexedAAC(0)); err != nil {
			t.Fatal(err)
		}
		if err := sw.WriteVideo(h264TestPacket(1, 2880, deltaSlice)); err != nil {
			t.Fatal(err)
		}
		if _, err := sw.Close(); err != nil {
			t.Fatal(err)
		}
		_, parts := recordingParts(t, sw.path)
		checkAACTimeline(t, "file", parts, []byte{0})
	})
}

func checkKeyframeSplit(t *testing.T, late bool) {
	t.Helper()
	first, second := newAACWriter(t), newAACWriter(t)
	for i, kind := range []byte{idrSlice, deltaSlice, idrSlice} {
		if !late && i == 2 && !first.SplitAtNextKeyframe() {
			t.Fatal("split not requested")
		}
		if err := first.WriteVideo(h264TestPacket(uint16(i), uint32(i*2880), kind)); err != nil {
			t.Fatal(err)
		}
		if err := first.WriteAudio(indexedAAC(i)); err != nil {
			t.Fatal(err)
		}
	}
	if late && !first.SplitAtNextKeyframe() {
		t.Fatal("split not requested")
	}
	// The following frame has to complete a NAL before the writer can
	// assign the buffered keyframe and its audio to the new file.
	frame := fragmentedFrame(3, 3*2880, deltaSlice, 0xb2)
	if err := first.WriteVideo(frame[0]); err != nil {
		t.Fatal(err)
	}
	if err := first.WriteAudio(indexedAAC(3)); err != nil {
		t.Fatal(err)
	}
	if err := first.WriteVideo(frame[1]); !errors.Is(err, ErrSegmentSplit) {
		t.Fatalf("split returned %v", err)
	}
	carry := first.TakeCarry()
	if _, err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := second.WriteCarry(carry); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Close(); err != nil {
		t.Fatal(err)
	}
	for i, path := range []string{first.path, second.path} {
		got := recordedAACIndexes(t, path)
		if want := []byte{byte(i * 2), byte(i*2 + 1)}; !slices.Equal(got, want) {
			t.Errorf("file %d audio %v, want %v", i, got, want)
		}
	}
}

// A stalled video track can leave a split undecided while sound keeps
// arriving. The audio still belongs to the open file on disconnect.
func TestSegmentWriter_AACWhileSplitWaitsForVideo(t *testing.T) {
	sw := newAACWriter(t)
	for i, kind := range []byte{idrSlice, deltaSlice} {
		if err := sw.WriteVideo(h264TestPacket(uint16(i), uint32(i*2880), kind)); err != nil {
			t.Fatal(err)
		}
	}
	if !sw.SplitAtNextKeyframe() {
		t.Fatal("split not requested")
	}
	const packets = 320
	for i := range packets {
		if err := sw.WriteAudio(indexedAAC(i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	runs, _ := audioRuns(t, sw.path)
	if want := [][2]uint64{{1024, packets * 1024}}; !slices.Equal(runs, want) {
		t.Fatalf("audio runs %v, want %v", runs, want)
	}
}

// A keyframe whose audio has already drained from the queue stays in
// that file. The next keyframe can still open the following segment.
func TestSegmentWriter_SplitAfterAudioQueueFills(t *testing.T) {
	first, second := newAACWriter(t), newAACWriter(t)
	for i, kind := range []byte{idrSlice, deltaSlice, idrSlice} {
		if err := first.WriteVideo(h264TestPacket(uint16(i), uint32(i*2880), kind)); err != nil {
			t.Fatal(err)
		}
		if err := first.WriteAudio(indexedAAC(i)); err != nil {
			t.Fatal(err)
		}
	}
	if !first.SplitAtNextKeyframe() {
		t.Fatal("split not requested")
	}
	for i := 3; i < 322; i++ {
		if err := first.WriteAudio(indexedAAC(i)); err != nil {
			t.Fatal(err)
		}
	}
	for i, kind := range []byte{deltaSlice, idrSlice} {
		if err := first.WriteVideo(h264TestPacket(uint16(i+3), uint32(i+3)*2880, kind)); err != nil {
			t.Fatalf("picture %d: %v", i+3, err)
		}
	}
	if err := first.WriteAudio(indexedAAC(322)); err != nil {
		t.Fatal(err)
	}
	if err := first.WriteVideo(h264TestPacket(5, 5*2880, deltaSlice)); !errors.Is(err, ErrSegmentSplit) {
		t.Fatalf("split returned %v", err)
	}
	carry := first.TakeCarry()
	if _, err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := second.WriteCarry(carry); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if got := recordedAACIndexes(t, first.path); len(got) != 322 {
		t.Errorf("first file has %d AAC frames, want 322", len(got))
	}
	if got := recordedAACIndexes(t, second.path); !slices.Equal(got, []byte{322 % 256}) {
		t.Errorf("second file has %v, want only packet 322", got)
	}
}

func TestG711RecordingStartsWhileWaitingForKeyframe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "waiting.mp4")
	sw, err := NewSegmentWriter(path, reliabilityVideoTrack(), &rtsp.TrackInfo{Codec: "PCMA", ClockRate: 8000, ChannelCount: 1, PayloadType: 8})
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
	for i, kind := range []byte{idrSlice, deltaSlice, deltaSlice} {
		if err := sw.WriteVideo(h264TestPacket(uint16(i), uint32(i*9000), kind)); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if !sw.SplitAtNextKeyframe() {
				t.Fatal("split not requested")
			}
			if err := sw.WriteAudio(&rtp.Packet{Header: rtp.Header{PayloadType: 8}, Payload: make([]byte, 160)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	runs, _ := audioRuns(t, path)
	if len(runs) != 1 || runs[0] != [2]uint64{4800, 960} {
		t.Fatalf("audio runs %v, want 20 ms at 100 ms", runs)
	}
}
