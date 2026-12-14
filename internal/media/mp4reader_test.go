package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
)

type indexReadCounter struct {
	io.ReaderAt
	calls, bytes int
	end          int64
}

func (r *indexReadCounter) ReadAt(p []byte, off int64) (int, error) {
	r.calls++
	r.end = max(r.end, off+int64(len(p)))
	n, err := r.ReaderAt.ReadAt(p, off)
	r.bytes += n
	return n, err
}

func TestRecordingIndexBatchesMetadataReads(t *testing.T) {
	data, err := os.ReadFile("testdata/sample_segment.mp4")
	if err != nil {
		t.Fatal(err)
	}
	// The last mdat header ends 708 bytes into the final fragment. Stop
	// there to exercise a refill straddling a growing file's Stat boundary.
	const lastHeaderEnd = 2_114_046
	for _, size := range []int64{int64(len(data)), lastHeaderEnd} {
		r := &indexReadCounter{ReaderAt: bytes.NewReader(data)}
		idx, err := indexRecording(r, size)
		if err != nil {
			t.Fatal(err)
		}
		want := 69
		if size == lastHeaderEnd {
			want--
		}
		if len(idx.fragments) != want || r.end > size {
			t.Fatalf("size %d: got %d fragments, want %d, read through %d", size, len(idx.fragments), want, r.end)
		}
		// Bound both the file calls and the bytes. Reading the entire movie
		// in one call would hide the cost of fetching video just to index it.
		if r.calls > 2*want || r.bytes > 128<<10 {
			t.Errorf("indexing %d fragments took %d reads and %d bytes", want, r.calls, r.bytes)
		}
	}
}

type failingIndexFile struct{ io.ReaderAt }

func (f failingIndexFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.ReaderAt.ReadAt(p, off)
	if err == io.EOF {
		return n, os.ErrPermission
	}
	return n, err
}

func TestRecordingIndexPropagatesShortReadError(t *testing.T) {
	data, err := os.ReadFile("testdata/sample_segment.mp4")
	if err != nil {
		t.Fatal(err)
	}
	// Fail halfway through the last moof header. Only EOF may be treated
	// as an incomplete tail on a recording still being written.
	file := failingIndexFile{bytes.NewReader(data[:2_113_338+4])}
	if _, err := indexRecording(file, int64(len(data))); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("short metadata read returned %v, want permission error", err)
	}
}

// writeSyntheticFMP4 creates a minimal fMP4 file with synthetic H264 data.
func writeSyntheticFMP4(t *testing.T, path string, numFragments int, frameDuration uint32) {
	t.Helper()

	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create file: %v", err)
	}
	defer f.Close()

	// Minimal SPS for 320x240
	sps := []byte{0x67, 0x42, 0x00, 0x0a, 0xf8, 0x41, 0xa2}
	pps := []byte{0x68, 0xce, 0x38, 0x80}

	init := fmp4.Init{
		Tracks: []*fmp4.InitTrack{
			{
				ID:        1,
				TimeScale: 90000,
				Codec:     &codecs.H264{SPS: sps, PPS: pps},
			},
		},
	}
	if err := init.Marshal(f); err != nil {
		t.Fatalf("write init: %v", err)
	}

	var baseTime uint64
	for i := range numFragments {
		// Create a synthetic IDR NAL unit
		idrData := []byte{0x65, 0x88} // IDR slice
		for j := range 50 {
			idrData = append(idrData, byte(i*50+j))
		}

		avcc := h264.AVCC([][]byte{idrData})
		payload, err := avcc.Marshal()
		if err != nil {
			t.Fatalf("marshal AVCC: %v", err)
		}

		sample := &fmp4.Sample{
			Duration:        frameDuration,
			Payload:         payload,
			IsNonSyncSample: false,
		}

		part := fmp4.Part{
			SequenceNumber: uint32(i + 1),
			Tracks: []*fmp4.PartTrack{
				{
					ID:       1,
					BaseTime: baseTime,
					Samples:  []*fmp4.Sample{sample},
				},
			},
		}
		if err := part.Marshal(f); err != nil {
			t.Fatalf("write part %d: %v", i, err)
		}
		baseTime += uint64(frameDuration)
	}
}

// writeMultiTrackFMP4 creates a minimal fMP4 file with one video track (90kHz)
// and one audio track (16kHz). Each fragment contains both a video and an audio
// sample, producing a single moof with two trafs sharing one mdat — matching
// the on-disk format produced by SegmentWriter.
func writeMultiTrackFMP4(t *testing.T, path string, numFragments int, videoSampleDur, audioSampleDur uint32) {
	t.Helper()

	const videoTrackID = 1
	const audioTrackID = 2
	const videoTimeScale = 90000
	const audioTimeScale = 16000

	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create file: %v", err)
	}
	defer f.Close()

	sps := []byte{0x67, 0x42, 0x00, 0x0a, 0xf8, 0x41, 0xa2}
	pps := []byte{0x68, 0xce, 0x38, 0x80}

	init := fmp4.Init{
		Tracks: []*fmp4.InitTrack{
			{
				ID:        videoTrackID,
				TimeScale: videoTimeScale,
				Codec:     &codecs.H264{SPS: sps, PPS: pps},
			},
			{
				ID:        audioTrackID,
				TimeScale: audioTimeScale,
				Codec: &codecs.MPEG4Audio{
					Config: mpeg4audio.AudioSpecificConfig{
						Type:          mpeg4audio.ObjectTypeAACLC,
						SampleRate:    16000,
						ChannelConfig: 1,
					},
				},
			},
		},
	}
	if err := init.Marshal(f); err != nil {
		t.Fatalf("write init: %v", err)
	}

	var videoBaseTime, audioBaseTime uint64
	for i := range numFragments {
		idrData := []byte{0x65, 0x88}
		for j := range 50 {
			idrData = append(idrData, byte(i*50+j))
		}
		avcc := h264.AVCC([][]byte{idrData})
		videoPayload, err := avcc.Marshal()
		if err != nil {
			t.Fatalf("marshal AVCC: %v", err)
		}

		audioPayload := make([]byte, 32)
		for j := range audioPayload {
			audioPayload[j] = byte(i + j)
		}

		part := fmp4.Part{
			SequenceNumber: uint32(i + 1),
			Tracks: []*fmp4.PartTrack{
				{
					ID:       videoTrackID,
					BaseTime: videoBaseTime,
					Samples: []*fmp4.Sample{{
						Duration:        videoSampleDur,
						Payload:         videoPayload,
						IsNonSyncSample: false,
					}},
				},
				{
					ID:       audioTrackID,
					BaseTime: audioBaseTime,
					Samples: []*fmp4.Sample{{
						Duration:        audioSampleDur,
						Payload:         audioPayload,
						IsNonSyncSample: false,
					}},
				},
			},
		}
		if err := part.Marshal(f); err != nil {
			t.Fatalf("write part %d: %v", i, err)
		}
		videoBaseTime += uint64(videoSampleDur)
		audioBaseTime += uint64(audioSampleDur)
	}
}

// countTopLevelBoxes returns the count of top-level boxes of the given type.
func countTopLevelBoxes(t *testing.T, path, boxType string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	count := 0
	off := 0
	for off+8 <= len(data) {
		size := int(binary.BigEndian.Uint32(data[off : off+4]))
		typ := string(data[off+4 : off+8])
		if size == 1 && off+16 <= len(data) {
			size = int(binary.BigEndian.Uint64(data[off+8 : off+16]))
		} else if size == 0 {
			size = len(data) - off
		}
		if size < 8 || off+size > len(data) {
			break
		}
		if typ == boxType {
			count++
		}
		off += size
	}
	return count
}

func TestProbeDuration_FMP4(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.mp4")

	// 30 fragments at 3000 ticks each (90kHz) = 30 * 33.3ms = ~1 second
	writeSyntheticFMP4(t, path, 30, 3000)

	dur, err := ProbeDuration(path)
	if err != nil {
		t.Fatalf("ProbeDuration: %v", err)
	}

	expected := time.Second
	tolerance := 100 * time.Millisecond
	if dur < expected-tolerance || dur > expected+tolerance {
		t.Errorf("duration = %v, want ~%v", dur, expected)
	}
}

func TestProbeDurationUsesCompleteVideoTrack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audio.mp4")
	// Each fragment contains one second of video at 90 kHz and one
	// second of audio at 16 kHz.
	writeMultiTrackFMP4(t, path, 3, 90000, 16000)
	if got, err := ProbeDuration(path); err != nil || got != 3*time.Second {
		t.Errorf("complete recording: got %v, %v, want 3s", got, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ProbeDurationReader(bytes.NewReader(data[:len(data)-1])); err != nil || got != 2*time.Second {
		t.Errorf("partial final fragment: got %v, %v, want 2s", got, err)
	}
	// Legacy imports added the last audio run to the video decode time.
	const legacy = 2177777777 * time.Nanosecond
	if !MatchesLegacyImport(bytes.NewReader(data), legacy) || MatchesLegacyImport(bytes.NewReader(data), legacy+1) {
		t.Error("legacy import must match the exact mixed-clock interval")
	}
	// A movie header can declare a longer duration than the data on disk.
	i := bytes.Index(data, []byte("mvhd"))
	if i < 0 || data[i+4] != 0 {
		t.Fatal("expected a version 0 movie header")
	}
	binary.BigEndian.PutUint32(data[i+20:], 3000)
	if got, err := ProbeDurationReader(bytes.NewReader(data[:len(data)-1])); err != nil || got != 2*time.Second {
		t.Errorf("partial movie with declared duration: got %v, %v, want 2s", got, err)
	}
	cut := data[:bytes.LastIndex(data, []byte("trun"))+6]
	if got, err := ProbeDurationReader(bytes.NewReader(cut)); err != nil || got != 2*time.Second {
		t.Errorf("partial fragment header: got %v, %v, want 2s", got, err)
	}
	if !MatchesLegacyImport(bytes.NewReader(cut), 3*time.Second) {
		t.Error("legacy movie duration lost on partial fragment header")
	}
	if err := os.WriteFile(path, cut, 0600); err != nil {
		t.Fatal(err)
	}
	playlist, err := new(HLSCache).Playlist([]string{path}, []string{"/test"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	readPlaylistChunks(t, path, playlist)
}

func TestProbeDurationWithFragmentDefaults(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	// Remux the two-second MP4 with equal sample durations in tfhd.
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "fragmented.mp4")
	cmd := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-i", "../../e2e/fixtures/clip.mp4",
		"-map", "0:v", "-c", "copy", "-movflags", "+empty_moov+frag_keyframe+default_base_moof",
		"-frag_duration", "500000", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("remux: %v: %s", err, out)
	}
	if got, err := ProbeDuration(path); err != nil || got != 2*time.Second {
		t.Errorf("remux duration: %v, %v, want 2s", got, err)
	}
	playlist, err := new(HLSCache).Playlist([]string{path}, []string{"/test"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	chunks := readPlaylistChunks(t, path, playlist)
	var parts fmp4.Parts
	if err := parts.Unmarshal(chunks[0]); err != nil {
		t.Fatal(err)
	}
	var frames int
	for _, part := range parts {
		frames += len(part.Tracks[0].Samples)
	}
	if frames != 20 {
		t.Errorf("HLS returned %d frames, want 20", frames)
	}
}

func TestProbeDuration_Empty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.mp4")

	// Write just the init segment with no fragments
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	sps := []byte{0x67, 0x42, 0x00, 0x0a, 0xf8, 0x41, 0xa2}
	pps := []byte{0x68, 0xce, 0x38, 0x80}

	init := fmp4.Init{
		Tracks: []*fmp4.InitTrack{
			{
				ID:        1,
				TimeScale: 90000,
				Codec:     &codecs.H264{SPS: sps, PPS: pps},
			},
		},
	}
	if err := init.Marshal(f); err != nil {
		t.Fatalf("write init: %v", err)
	}
	f.Close()

	dur, err := ProbeDuration(path)
	if err != nil {
		t.Fatalf("ProbeDuration: %v", err)
	}

	if dur != 0 {
		t.Errorf("duration = %v, want 0 for empty fMP4", dur)
	}
}

func writeTestClip(t *testing.T, path string, inputs ...ClipInput) error {
	t.Helper()
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	err = WriteClip(t.Context(), out, inputs)
	if closeErr := out.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	return err
}

func TestWriteClip_Trim(t *testing.T) {
	dir := t.TempDir()
	inputPath := filepath.Join(dir, "input.mp4")
	outputPath := filepath.Join(dir, "output.mp4")

	// 90 fragments at 3000 ticks = 3 seconds at 90kHz
	writeSyntheticFMP4(t, inputPath, 90, 3000)

	// Trim to second 1-2
	err := writeTestClip(t, outputPath, ClipInput{Path: inputPath, Start: time.Second, End: 2 * time.Second})
	if err != nil {
		t.Fatalf("WriteClip: %v", err)
	}

	// Verify output exists and is smaller than input
	inInfo, _ := os.Stat(inputPath)
	outInfo, err := os.Stat(outputPath)
	if err != nil {
		t.Fatalf("output not created: %v", err)
	}
	if outInfo.Size() >= inInfo.Size() {
		t.Errorf("trimmed file (%d bytes) should be smaller than input (%d bytes)",
			outInfo.Size(), inInfo.Size())
	}
	if outInfo.Size() == 0 {
		t.Error("trimmed file is empty")
	}

	// Verify the trimmed file has valid duration
	dur, err := ProbeDuration(outputPath)
	if err != nil {
		t.Fatalf("ProbeDuration on trimmed: %v", err)
	}
	// Should be approximately 1 second
	if dur < 800*time.Millisecond || dur > 1200*time.Millisecond {
		t.Errorf("trimmed duration = %v, want ~1s", dur)
	}
}

// TestWriteClip_Trim_MultiTrackNoMoofDuplication asserts that trimming a multi-track
// fMP4 (video + audio per moof) writes each source moof exactly once. A regression
// caused indexFile to emit one fragment per traf, which made WriteClip copy the
// shared moof+mdat once per traf — duplicating moofs in the output and inflating
// the player-reported duration.
func TestWriteClip_Trim_MultiTrackNoMoofDuplication(t *testing.T) {
	dir := t.TempDir()
	inputPath := filepath.Join(dir, "input.mp4")
	outputPath := filepath.Join(dir, "output.mp4")

	// 30 fragments of 100ms each: video=9000@90k, audio=1600@16k. Total 3s.
	writeMultiTrackFMP4(t, inputPath, 30, 9000, 1600)

	// Trim a 1-second window starting at 1s. Should include ~10 fragments.
	if err := writeTestClip(t, outputPath, ClipInput{Path: inputPath, Start: time.Second, End: 2 * time.Second}); err != nil {
		t.Fatalf("WriteClip: %v", err)
	}

	moofs := countTopLevelBoxes(t, outputPath, "moof")
	mdats := countTopLevelBoxes(t, outputPath, "mdat")
	if moofs != mdats {
		t.Errorf("moof count (%d) must equal mdat count (%d) — moofs are being duplicated", moofs, mdats)
	}

	dur, err := ProbeDuration(outputPath)
	if err != nil {
		t.Fatalf("ProbeDuration: %v", err)
	}
	if dur < 800*time.Millisecond || dur > 1200*time.Millisecond {
		t.Errorf("trimmed duration = %v, want ~1s (duplicated moofs would report ~2s)", dur)
	}
}

// TestWriteClip_Concat_MultiTrackNoMoofDuplication asserts the same invariant for
// WriteClip: one moof per source moof in the output.
func TestWriteClip_Concat_MultiTrackNoMoofDuplication(t *testing.T) {
	dir := t.TempDir()
	in1 := filepath.Join(dir, "seg1.mp4")
	in2 := filepath.Join(dir, "seg2.mp4")
	outputPath := filepath.Join(dir, "output.mp4")

	writeMultiTrackFMP4(t, in1, 10, 9000, 1600)
	writeMultiTrackFMP4(t, in2, 10, 9000, 1600)

	if err := writeTestClip(t, outputPath, ClipInput{Path: in1, End: time.Hour}, ClipInput{Path: in2, End: time.Hour}); err != nil {
		t.Fatalf("WriteClip: %v", err)
	}

	moofs := countTopLevelBoxes(t, outputPath, "moof")
	mdats := countTopLevelBoxes(t, outputPath, "mdat")
	if moofs != mdats {
		t.Errorf("moof count (%d) must equal mdat count (%d) — moofs are being duplicated", moofs, mdats)
	}
	if moofs != 20 {
		t.Errorf("expected 20 moofs (10 per input), got %d", moofs)
	}

	dur, err := ProbeDuration(outputPath)
	if err != nil {
		t.Fatalf("ProbeDuration: %v", err)
	}
	if dur < 1800*time.Millisecond || dur > 2200*time.Millisecond {
		t.Errorf("concatenated duration = %v, want ~2s", dur)
	}
}

func TestWriteClip_Trim_FullRange(t *testing.T) {
	dir := t.TempDir()
	inputPath := filepath.Join(dir, "input.mp4")
	outputPath := filepath.Join(dir, "output.mp4")

	writeSyntheticFMP4(t, inputPath, 30, 3000)

	// Trim with full range should keep everything
	err := writeTestClip(t, outputPath, ClipInput{Path: inputPath, End: 10 * time.Second})
	if err != nil {
		t.Fatalf("WriteClip: %v", err)
	}

	inInfo, _ := os.Stat(inputPath)
	outInfo, _ := os.Stat(outputPath)

	// Should be the same size (same fragments)
	if outInfo.Size() != inInfo.Size() {
		t.Errorf("full-range trim: output %d bytes, input %d bytes", outInfo.Size(), inInfo.Size())
	}
}

func TestWriteClip_Concat(t *testing.T) {
	dir := t.TempDir()
	path1 := filepath.Join(dir, "seg1.mp4")
	path2 := filepath.Join(dir, "seg2.mp4")
	outputPath := filepath.Join(dir, "concat.mp4")

	// Two 1-second segments
	writeSyntheticFMP4(t, path1, 30, 3000)
	writeSyntheticFMP4(t, path2, 30, 3000)

	err := writeTestClip(t, outputPath, ClipInput{Path: path1, End: time.Hour}, ClipInput{Path: path2, End: time.Hour})
	if err != nil {
		t.Fatalf("WriteClip: %v", err)
	}

	outInfo, err := os.Stat(outputPath)
	if err != nil {
		t.Fatalf("output not created: %v", err)
	}
	if outInfo.Size() == 0 {
		t.Error("concatenated file is empty")
	}

	// Concatenated should have ~2 seconds duration
	dur, err := ProbeDuration(outputPath)
	if err != nil {
		t.Fatalf("ProbeDuration on concat: %v", err)
	}
	if dur < 1800*time.Millisecond || dur > 2200*time.Millisecond {
		t.Errorf("concat duration = %v, want ~2s", dur)
	}
}

func TestWriteClip_Concat_SingleFile(t *testing.T) {
	dir := t.TempDir()
	inputPath := filepath.Join(dir, "input.mp4")
	outputPath := filepath.Join(dir, "output.mp4")

	writeSyntheticFMP4(t, inputPath, 30, 3000)

	err := writeTestClip(t, outputPath, ClipInput{Path: inputPath, End: time.Hour})
	if err != nil {
		t.Fatalf("WriteClip: %v", err)
	}

	dur, err := ProbeDuration(outputPath)
	if err != nil {
		t.Fatalf("ProbeDuration: %v", err)
	}
	if dur < 900*time.Millisecond || dur > 1100*time.Millisecond {
		t.Errorf("duration = %v, want ~1s", dur)
	}
}

func TestWriteClip_Concat_Empty(t *testing.T) {
	dir := t.TempDir()
	outputPath := filepath.Join(dir, "output.mp4")

	err := writeTestClip(t, outputPath)
	if err == nil {
		t.Fatal("expected error for empty inputs")
	}
}

func TestIndexFileDetectsSync(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.mp4")

	// 10 fragments, each with one sync (IDR) sample
	writeSyntheticFMP4(t, path, 10, 3000)

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer f.Close()

	_, fragments, _, err := indexFile(f)
	if err != nil {
		t.Fatalf("indexFile: %v", err)
	}

	if len(fragments) != 10 {
		t.Fatalf("expected 10 fragments, got %d", len(fragments))
	}

	for i, frag := range fragments {
		if len(frag.trafs) == 0 || !frag.trafs[0].isSync {
			t.Errorf("fragment %d: expected isSync=true (IDR frame), got false", i)
		}
	}
}

func TestClipRequiresVideoInWindow(t *testing.T) {
	dir := t.TempDir()
	valid := filepath.Join(dir, "video.mp4")
	header := filepath.Join(dir, "init.mp4")
	out := filepath.Join(dir, "out.mp4")
	writeSyntheticFMP4(t, valid, 2, 90000)
	writeSyntheticFMP4(t, header, 0, 90000)
	if err := writeTestClip(t, out, ClipInput{Path: valid, Start: 2 * time.Second, End: 3 * time.Second}); err == nil {
		t.Error("trim beyond the final frame succeeded")
	}
	if err := writeTestClip(t, out, ClipInput{Path: header, End: time.Second}); err == nil {
		t.Error("trim of just an init segment succeeded")
	}
	empty := ClipInput{Path: header, End: 15 * time.Second}
	video := ClipInput{Path: valid, End: 15 * time.Second}
	if err := writeTestClip(t, out, empty, empty); err == nil {
		t.Error("empty recordings produced a clip")
	}
	// A rotation can leave an init-only segment next to usable footage.
	for _, inputs := range [][]ClipInput{{empty, video}, {video, empty}} {
		if err := writeTestClip(t, out, inputs...); err != nil {
			t.Fatal(err)
		}
		if dur, err := ProbeDuration(out); err != nil || dur != 2*time.Second {
			t.Errorf("video next to empty segment: duration %v, %v", dur, err)
		}
	}
}

func TestClipUsesOnlyCompleteFragments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "growing.mp4")
	out := filepath.Join(dir, "clip.mp4")
	writeSyntheticFMP4(t, path, 3, 90000)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, fi.Size()-1); err != nil {
		t.Fatal(err)
	}
	if err := writeTestClip(t, out, ClipInput{Path: path, End: 3 * time.Second}); err != nil {
		t.Fatal(err)
	}
	if dur, err := ProbeDuration(out); err != nil || dur != 2*time.Second {
		t.Fatalf("trimmed duration %v, %v, want the two complete fragments", dur, err)
	}
	if err := writeTestClip(t, out, ClipInput{Path: path, Start: 2 * time.Second, End: 3 * time.Second}); err == nil {
		t.Error("trim into incomplete fragment succeeded")
	}
	if err := writeTestClip(t, out, ClipInput{Path: path, End: 15 * time.Second}, ClipInput{Path: path, End: 15 * time.Second}); err != nil {
		t.Fatal(err)
	}
	if dur, err := ProbeDuration(out); err != nil || dur != 4*time.Second {
		t.Fatalf("joined duration %v, %v, want four complete fragments", dur, err)
	}
}

func TestClipRejectsMissingVideoTrack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audio.mp4")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	init := fmp4.Init{Tracks: []*fmp4.InitTrack{{ID: 1, TimeScale: 16000, Codec: &codecs.MPEG4Audio{Config: mpeg4audio.AudioSpecificConfig{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 16000, ChannelConfig: 1}}}}}
	if err := init.Marshal(f); err != nil {
		t.Fatal(err)
	}
	part := fmp4.Part{Tracks: []*fmp4.PartTrack{{ID: 1, Samples: []*fmp4.Sample{{Duration: 1024, Payload: []byte{1, 2, 3}}}}}}
	if err := part.Marshal(f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.mp4")
	if err := writeTestClip(t, out, ClipInput{Path: path, End: time.Second}); err == nil {
		t.Error("audio alone passed as video")
	}
	if err := writeTestClip(t, out, ClipInput{Path: path, End: time.Second}, ClipInput{Path: path, End: time.Second}); err == nil {
		t.Error("audio concat passed as video")
	}
}

func TestWriteClipRejectsEmptyVideoPayload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.mp4")
	writeSyntheticFMP4(t, path, 0, 90000)
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	part := fmp4.Part{Tracks: []*fmp4.PartTrack{{ID: 1, Samples: []*fmp4.Sample{{Duration: 90000}}}}}
	if err := part.Marshal(f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := WriteClip(t.Context(), io.Discard, []ClipInput{{Path: path, End: time.Second}}); err == nil {
		t.Error("empty payload passed as video")
	}
	if d, err := ProbeDuration(path); err != nil || d != 0 {
		t.Errorf("empty payload: duration %v, %v, want zero video", d, err)
	}
	if _, err := new(HLSCache).Playlist([]string{path}, []string{"/test"}, nil, 0); err == nil {
		t.Error("empty payload advertised in playlist")
	}
}

func TestWriteClipRejectsUndeclaredAudio(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "video.mp4")
	withAudio := filepath.Join(dir, "with-audio.mp4")
	writeSyntheticFMP4(t, video, 2, 90000)
	writeMultiTrackFMP4(t, withAudio, 2, 90000, 16000)
	if err := WriteClip(t.Context(), io.Discard, []ClipInput{{Path: video, End: time.Second}, {Path: withAudio, End: time.Second}}); err == nil {
		t.Error("joined a track missing from the clip header")
	}
}

func TestWriteClipRejectsMissingSampleData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "short.mp4")
	writeSyntheticFMP4(t, path, 1, 90000)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(data, []byte("mdat"))
	if i < 4 {
		t.Fatal("missing mdat")
	}
	// The box itself fits, but its run still references absent samples.
	binary.BigEndian.PutUint32(data[i-4:i], 8)
	if err := os.WriteFile(path, data[:i+4], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteClip(t.Context(), io.Discard, []ClipInput{{Path: path, End: time.Second}}); err == nil {
		t.Error("clip with missing sample data succeeded")
	}
}

func TestWriteClipLegacyCameraSamplesPreservePictureTiming(t *testing.T) {
	out := filepath.Join(t.TempDir(), "clip.mp4")
	src := filepath.Join("testdata", "sample_segment.mp4")
	if err := writeTestClip(t, out, ClipInput{Path: src, End: 17 * time.Second}); err != nil {
		t.Fatal(err)
	}
	_, parts := recordingParts(t, out)
	// The first two metadata-only samples follow the IDR and span two
	// frame intervals. The next coded picture must still start at 100ms.
	track := parts[0].Tracks[0]
	if got := track.Samples[0].Duration; got != 9000 {
		t.Errorf("first picture duration %d, want 9000 ticks", got)
	}
	count := 0
	for _, part := range parts {
		for _, sample := range part.Tracks[0].Samples {
			var au h264.AVCC
			if err := au.Unmarshal(sample.Payload); err != nil {
				t.Fatal(err)
			}
			for _, nal := range au {
				if nal[0]&31 == 6 {
					t.Fatalf("unexpected camera metadata in sample %d", count)
				}
			}
			count++
		}
	}
	if count != 210 {
		t.Errorf("coded pictures = %d, want 210", count)
	}
	if dur, err := ProbeDuration(out); err != nil || dur < 18833*time.Millisecond || dur > 18834*time.Millisecond {
		t.Errorf("duration %v, %v", dur, err)
	}
}

func TestWriteClipJoiningAudioTails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "segment.mp4")
	out := filepath.Join(dir, "clip.mp4")
	// 100 ms of video and a 120 ms audio track.
	writeMultiTrackFMP4(t, path, 1, 9000, 1920)
	input := ClipInput{Path: path, End: time.Second}
	if err := writeTestClip(t, out, input, input); err != nil {
		t.Fatal(err)
	}
	_, parts := recordingParts(t, out)
	if len(parts) != 2 {
		t.Fatalf("got %d parts", len(parts))
	}
	for _, track := range parts[1].Tracks {
		want := uint64(10800)
		if track.ID == 2 {
			want = 1920
		}
		if track.BaseTime != want {
			t.Errorf("track %d starts at %d, want %d ticks (120ms)", track.ID, track.BaseTime, want)
		}
	}
}

func TestWriteClipSkipsMetadataWithAccessUnitDelimiter(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "segment.mp4")
	out := filepath.Join(dir, "clip.mp4")
	writeSyntheticFMP4(t, src, 0, 90000)
	f, err := os.OpenFile(src, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	track := &fmp4.PartTrack{ID: 1}
	for _, au := range []h264.AVCC{seiTestAccessUnit(), {{9, 16}, {6, 5, 0}}, {{0x41, 0x88}}} {
		payload, err := au.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		track.Samples = append(track.Samples, &fmp4.Sample{Duration: 3000, Payload: payload})
	}
	part := fmp4.Part{Tracks: []*fmp4.PartTrack{track}}
	if err := part.Marshal(f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writeTestClip(t, out, ClipInput{Path: src, End: time.Second}); err != nil {
		t.Fatal(err)
	}
	_, parts := recordingParts(t, out)
	samples := parts[0].Tracks[0].Samples
	if len(samples) != 2 || samples[0].Duration != 6000 || !bytes.Contains(samples[0].Payload, []byte(idrMarker)) || bytes.Contains(samples[0].Payload, []byte(seiMarker)) {
		t.Errorf("expected two pictures and the second at tick 6000, got %d samples", len(samples))
	}
}
