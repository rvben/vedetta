package stream

import (
	"bytes"
	"slices"
	"testing"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/rtsp"
)

func TestMSEReferenceLossKeepsParameterChanges(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		checkMSEParameterRecovery(t, interrupted)
	}
}

func checkMSEParameterRecovery(t *testing.T, interrupted bool) {
	mc := newMSEConsumer("sample", &rtsp.TrackInfo{Codec: "H264", SPS: seiTestSPS, PPS: seiTestPPS}, nil)
	var seq uint16
	send := func(ts uint32, payload []byte) {
		seq++
		mc.OnVideoRTP(&rtp.Packet{Header: rtp.Header{SequenceNumber: seq, Timestamp: ts}, Payload: payload})
	}
	send(0, seiTestIDR)
	if !interrupted {
		send(9000, []byte{0x5c, 0x81, 1})
		send(18000, seiTestP)
	}
	send(27000, lossTestSPS)
	old := mc.initSegment
	send(27000, lossTestPPS)
	if interrupted {
		send(27000, []byte{0x7c, 0x85, 0x88})
		send(36000, seiTestP)
	}
	send(45000, seiTestIDR)
	send(54000, seiTestP)
	if len(old) == 0 || bytes.Equal(old, mc.initSegment) || !bytes.Contains(mc.initSegment, lossTestSPS) || !bytes.Contains(mc.initSegment, lossTestPPS) {
		t.Fatalf("resumed video lacks updated SPS/PPS in the init segment (interrupted IDR %v)", interrupted)
	}
}

// x264 at 10 fps with no B-frames.
var (
	lossTestSPS = []byte{0x67, 0x64, 0, 0x0b, 0xac, 0xb4, 0x0a, 0x0c, 0xd8, 8, 0x80, 0, 0, 3, 0, 0x80, 0, 0, 0x0a, 7, 0x8a, 0x15, 0x50}
	lossTestPPS = []byte{0x68, 0xef, 0x0f, 0x2c, 0x8b}
)

func TestMSEReferenceLossPreservesGap(t *testing.T) {
	t.Run("lost slice", func(t *testing.T) { checkMSEGap(t, false) })
	t.Run("interrupted fragment before IDR", func(t *testing.T) { checkMSEGap(t, true) })
}

func checkMSEGap(t *testing.T, fragment bool) {
	// The batch spans two good pictures before the loss, so smoothing
	// would hide the gap.
	mc := newMSEConsumer("sample", &rtsp.TrackInfo{
		Codec: "H264",
		SPS:   lossTestSPS,
		PPS:   lossTestPPS,
	}, nil)
	client := newMSEClient(nil, nil)
	mc.addClient(client)
	var seq uint16
	send := func(frame int, payload []byte) {
		seq++
		mc.OnVideoRTP(&rtp.Packet{Header: rtp.Header{SequenceNumber: seq, Timestamp: uint32(frame * 9000)}, Payload: payload})
	}
	// Two extra pictures release the decoder and timer holdbacks.
	var want []int64
	for i := range 26 {
		if i < 24 && (i < 10 || i >= 20 || (fragment && i > 10)) {
			want = append(want, int64(i)*9000)
		}
		switch {
		case fragment && i == 10:
			send(i, []byte{0x5c, 0x81, 1})
			seq++
			send(i, []byte{0x5c, 0x41, 2})
		case i == 10:
			send(i, seiTestIDR)
			seq++ // missing middle slice
			send(i, seiTestIDR)
		case i%10 == 0 || (fragment && i == 11):
			send(i, seiTestIDR)
		default:
			send(i, seiTestP)
		}
	}
	mc.flushVideoLocked()
	if len(client.ch) < 2 {
		t.Fatal("expected init and media fragments")
	}
	<-client.ch // init
	var got []int64
	for len(client.ch) != 0 {
		var parts fmp4.Parts
		if err := parts.Unmarshal(<-client.ch); err != nil {
			t.Fatal(err)
		}
		for _, part := range parts {
			track := part.Tracks[0]
			dts := int64(track.BaseTime)
			for _, sample := range track.Samples {
				got = append(got, dts+int64(sample.PTSOffset))
				dts += int64(sample.Duration)
			}
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("presentation times %v, want %v", got, want)
	}
}

// mkSamples builds n B-frame-free samples; their pre-smoothing durations are
// irrelevant because the smoother overwrites them.
func mkSamples(n int) []*fmp4.Sample {
	s := make([]*fmp4.Sample, n)
	for i := range s {
		s[i] = &fmp4.Sample{PTSOffset: 0, Payload: []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x9a}}
	}
	return s
}

// Reproduces the exact variable-frame-rate fragment stream captured from
// front_door's Reolink substream in production: (sampleCount, totalTicks)
// pairs whose per-fragment mean frame duration swings from 2451 to 10426
// ticks. Per-fragment-local normalization (target = total/n) hands the
// browser a frame rate that lurches between ~9 and ~37 fps every 125ms
// fragment - that lurch IS the visible jitter.
//
// A correct smoother holds the per-frame duration stable ACROSS fragments
// (tracking the long-run average) while keeping the stamped media clock
// bounded against the real one so A/V never drifts. This test calls the
// exact helper flushVideoLocked uses in production.
func TestDurationSmootherStabilizesPacingAcrossFragments(t *testing.T) {
	// Observed production sequence (camera=front_door bframe=false).
	frags := []struct {
		n     int
		total uint32
	}{
		{2, 20853}, // startup outlier
		{3, 14388},
		{3, 14616},
		{6, 14708},
		{3, 15461},
		{3, 11683},
		{3, 12171},
		{3, 12567},
		{3, 13500},
		{4, 13900},
		{3, 12800},
		{5, 14200},
		{3, 12900},
		{3, 13100},
		{4, 13700},
		{3, 12600},
		{3, 13300},
		{5, 14000},
		{3, 12800},
		{3, 13200},
		{4, 13600},
		{3, 12700},
	}

	var d durationSmoother
	// Sustained jitter is the reported bug; a sub-second stabilization at
	// stream start is expected and not what the user sees. Assert on the
	// steady state, after the bias-corrected EWMA has converged.
	const warmup = 8

	minDur, maxDur := uint32(1<<31), uint32(0)
	var realClock, stampedClock int64

	for fi, f := range frags {
		samples := mkSamples(f.n)
		stamped := d.smooth(samples, f.total)

		realClock += int64(f.total)
		stampedClock += int64(stamped)

		// Stamped fragment total must equal the sum of rewritten sample
		// durations, or flushVideoLocked would advance videoDTS wrong and
		// tear the fragment boundary.
		var sum uint32
		for _, s := range samples {
			sum += s.Duration
		}
		if sum != stamped {
			t.Fatalf("fragment %d: sample durations sum to %d, smoother reported %d", fi, sum, stamped)
		}

		if fi < warmup {
			continue
		}
		for _, s := range samples {
			if s.Duration < minDur {
				minDur = s.Duration
			}
			if s.Duration > maxDur {
				maxDur = s.Duration
			}
		}
	}

	// Post-warmup pacing must be tight. Per-fragment-local normalization
	// (the current production behaviour) yields a spread of ~2700 ticks
	// (~30ms/frame) here; a cross-fragment-stable smoother keeps it small.
	const maxSpread = 900 // ticks (~10ms at 90kHz)
	if spread := maxDur - minDur; spread > maxSpread {
		t.Fatalf("post-warmup per-sample duration spread = %d ticks (min=%d max=%d), want <= %d; frame pacing still lurches",
			spread, minDur, maxDur, maxSpread)
	}

	// The smoothed media clock must stay bounded against the real one so
	// the live edge never drifts away from real time (A/V sync).
	const maxLag = 3 * maxFrameTicks
	if lag := realClock - stampedClock; lag > maxLag || lag < -maxLag {
		t.Fatalf("smoothed clock drifted %d ticks from real (real=%d stamped=%d), want |lag| <= %d",
			lag, realClock, stampedClock, maxLag)
	}
}

// A single isolated fragment (no cross-fragment history) must still behave
// like the original per-fragment normalization: seed the target from its
// own mean and distribute evenly. Guards backward compatibility with
// TestFlushVideoStillNormalizesBFrameFreeBatch.
func TestDurationSmootherFirstFragmentMatchesMean(t *testing.T) {
	var d durationSmoother
	samples := mkSamples(3)
	stamped := d.smooth(samples, 9000)

	if stamped != 9000 {
		t.Fatalf("first-fragment stamped total = %d, want 9000 (must preserve media clock)", stamped)
	}
	for i, s := range samples {
		if s.Duration != 3000 {
			t.Fatalf("sample %d duration = %d, want 3000 (first fragment seeds target from its own mean)", i, s.Duration)
		}
	}
}

func TestMSEStartup(t *testing.T) {
	for _, tc := range []struct {
		name   string
		frames int
		skip   int
		replay bool
	}{
		{"warm", 12, -1, true},
		{"in-band parameters", 12, -1, true},
		{"packet loss", 12, 4, false},
		{"old keyframe", 40, -1, false},
		{"cold", 0, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, src, url := mseRig(t)
			src.SetVideoTrack(&rtsp.TrackInfo{Codec: "H264", SPS: lossTestSPS, PPS: lossTestPPS})
			src.SetAudioTrack(&rtsp.TrackInfo{Codec: "AAC", ClockRate: 16000, ChannelCount: 1})
			send := func(i int, data []byte) {
				src.SimulateVideoRTPForTest(&rtp.Packet{Header: rtp.Header{
					SequenceNumber: uint16(65530 + i), Timestamp: uint32(9000*i - 45000),
				}, Payload: data})
			}
			if tc.name == "in-band parameters" {
				src.SetVideoTrack(&rtsp.TrackInfo{Codec: "H264", SPS: seiTestSPS, PPS: seiTestPPS})
				for i, data := range [][]byte{lossTestSPS, lossTestPPS} {
					src.SimulateVideoRTPForTest(&rtp.Packet{Header: rtp.Header{
						SequenceNumber: uint16(65528 + i), Timestamp: ^uint32(44999),
					}, Payload: data})
				}
			}
			for i := range tc.frames {
				if i == 0 {
					send(i, seiTestIDR)
				} else if i != tc.skip {
					send(i, seiTestP)
				}
			}
			mc := m.getOrCreateConsumer("sample", url)
			client := newMSEClient(nil, nil)
			mc.addClient(client)
			send(tc.frames, seiTestP)
			if !tc.replay {
				if mc.hasFirstVideo || len(client.ch) > 1 {
					t.Fatal("sent video from an incomplete or old GOP")
				}
				send(tc.frames+1, seiTestIDR)
				for i := 2; i < 7; i++ {
					send(tc.frames+i, seiTestP)
				}
				if len(client.ch) < 2 {
					t.Fatal("failed to resume at the next keyframe")
				}
				return
			}
			if len(client.ch) != 2 {
				t.Fatalf("expected init and one cached fragment before next IDR, got %d messages", len(client.ch))
			}
			if init := <-client.ch; !bytes.Contains(init, lossTestSPS) {
				t.Fatal("missing cached parameter set")
			}
			var parts fmp4.Parts
			if err := parts.Unmarshal(<-client.ch); err != nil {
				t.Fatal(err)
			}
			track := parts[0].Tracks[0]
			// The decoder and timer each hold one picture.
			if track.BaseTime != 0 || len(track.Samples) != tc.frames-1 || track.Samples[0].IsNonSyncSample {
				t.Fatalf("unexpected start or duplicate packet, got %d samples at %d", len(track.Samples), track.BaseTime)
			}
			// AAC starts at the time of the live packet, after 1.2s of video.
			for i := range 2 {
				src.SimulateAudioRTPForTest(&rtp.Packet{
					Header:  rtp.Header{SequenceNumber: uint16(i), Timestamp: uint32(i * 1024), Marker: true},
					Payload: []byte{0, 16, 0, 8, 1},
				})
			}
			if len(client.ch) != 1 {
				t.Fatal("expected a batch of live audio")
			}
			var audio fmp4.Parts
			if err := audio.Unmarshal(<-client.ch); err != nil {
				t.Fatal(err)
			}
			if got := audio[0].Tracks[0].BaseTime; got != 19200 {
				t.Fatalf("first AAC timestamp %d, want 19200", got)
			}
		})
	}
}
