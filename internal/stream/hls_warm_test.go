package stream

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/rtsp"
)

// h264Params is a minimal SPS/PPS pair: long enough to pass the source's
// param-readiness length checks. The bytes need not form a decodable stream -
// these tests exercise consumer lifecycle, not H.264 decoding.
func h264Params() *rtsp.TrackInfo {
	return &rtsp.TrackInfo{
		Codec:   "H264",
		IsVideo: true,
		SPS:     []byte{0x67, 0x42, 0x00, 0x0a},
		PPS:     []byte{0x68, 0xce, 0x38, 0x80},
	}
}

func consumerCount(m *HLSManager) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.consumers)
}

func TestGetOrCreateReusesThenRebuildsOnSourceChange(t *testing.T) {
	hub := rtsp.NewHub(context.Background())
	const url = "rtsp://192.0.2.20:554/sub"

	src1 := rtsp.NewSource(url)
	src1.SetVideoTrack(h264Params())
	hub.SetSourceForTest(url, src1)

	m := NewHLSManager(hub)
	defer m.Close()

	c1 := m.getOrCreate(url)
	if c1 == nil {
		t.Fatal("getOrCreate returned nil")
	}
	if c1.source != src1 {
		t.Fatal("consumer must record the source it attached to")
	}
	if again := m.getOrCreate(url); again != c1 {
		t.Fatal("getOrCreate must reuse the consumer while the source is unchanged")
	}

	// Simulate a camera stop/start: the hub's source for this URL is replaced.
	src2 := rtsp.NewSource(url)
	src2.SetVideoTrack(h264Params())
	hub.SetSourceForTest(url, src2)

	c2 := m.getOrCreate(url)
	if c2 == c1 {
		t.Fatal("getOrCreate must rebuild the consumer after the source was recreated")
	}
	if c2.source != src2 {
		t.Fatal("rebuilt consumer must attach to the new source")
	}
	if consumerCount(m) != 1 {
		t.Fatalf("stale consumer must be dropped, not accumulated: count=%d", consumerCount(m))
	}
}

func TestReapIdleSkipsWarmButReapsOthers(t *testing.T) {
	m := NewHLSManager(nil) // nil hub is fine: reapIdle no longer dereferences the hub
	defer m.Close()

	const warmURL = "rtsp://192.0.2.30:554/sub"
	const coldURL = "rtsp://192.0.2.31:554/sub"
	cwarm := newHLSConsumer(nil, nil)
	ccold := newHLSConsumer(nil, nil)
	old := time.Now().Add(-time.Hour).UnixNano()
	cwarm.lastAccess.Store(old)
	ccold.lastAccess.Store(old)

	m.mu.Lock()
	m.consumers[warmURL] = cwarm
	m.consumers[coldURL] = ccold
	m.warm[warmURL] = func() {}
	m.mu.Unlock()

	m.reapIdle(time.Now())

	m.mu.Lock()
	_, warmStill := m.consumers[warmURL]
	_, coldStill := m.consumers[coldURL]
	m.mu.Unlock()
	if !warmStill {
		t.Error("a warm consumer must never be reaped, even when idle")
	}
	if coldStill {
		t.Error("a non-warm idle consumer must still be reaped")
	}
}

// waitFor polls cond until it is true or the deadline passes.
func waitFor(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met within %v", d)
}

func TestSetWarmURLsWarmsAfterParamsAndUnwarms(t *testing.T) {
	hub := rtsp.NewHub(context.Background())
	const url = "rtsp://192.0.2.40:554/sub"
	src := rtsp.NewSource(url) // no params yet
	hub.SetSourceForTest(url, src)

	m := NewHLSManager(hub)
	defer m.Close()

	m.SetWarmURLs([]string{url})
	// Supervisor must block on params: no consumer yet.
	time.Sleep(50 * time.Millisecond)
	if consumerCount(m) != 0 {
		t.Fatal("must not create a warm consumer before video params are known")
	}

	// Params arrive: the supervisor proceeds and creates the consumer.
	src.SetVideoTrack(h264Params())
	waitFor(t, time.Second, func() bool { return consumerCount(m) == 1 })

	// Unwarm: the consumer is dropped and the URL leaves the warm set.
	m.SetWarmURLs(nil)
	m.mu.Lock()
	_, stillWarm := m.warm[url]
	m.mu.Unlock()
	if stillWarm {
		t.Error("unwarmed URL must be removed from the warm set")
	}
	if consumerCount(m) != 0 {
		t.Error("unwarming must drop the warm consumer")
	}
}

func TestWarmHLSWaitsForReconnectedTrack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const url = "rtsp://camera.invalid/stream"
		hub := rtsp.NewHub(t.Context())
		defer hub.Close()
		src := rtsp.NewSource(url)
		hub.SetSourceForTest(url, src)
		src.SetVideoTrack(h264Params())
		src.SimulateReconnectForTest()
		src.SetVideoTrack(&rtsp.TrackInfo{Codec: "H264", IsVideo: true})
		m := NewHLSManager(hub)
		defer m.Close()
		m.SetWarmURLs([]string{url})
		synctest.Wait()
		if consumerCount(m) != 0 {
			t.Fatal("warm HLS attached before the reconnected stream supplied its parameters")
		}
		src.SetVideoTrack(h264Params())
		synctest.Wait()
		if consumerCount(m) != 1 || src.ConsumerCount() != 1 {
			t.Fatal("expected a single warm consumer after the new parameters arrived")
		}
	})
}

func TestGetOrCreateWarmRespectsMembership(t *testing.T) {
	hub := rtsp.NewHub(context.Background())
	const url = "rtsp://192.0.2.43:554/sub"
	src := rtsp.NewSource(url)
	src.SetVideoTrack(h264Params())
	hub.SetSourceForTest(url, src)

	m := NewHLSManager(hub)
	defer m.Close()

	// Not in the warm set: a supervisor that wakes after removal must not
	// resurrect the consumer.
	m.getOrCreateWarm(url)
	if consumerCount(m) != 0 {
		t.Fatal("getOrCreateWarm must not create a consumer for a URL absent from the warm set")
	}

	// In the warm set: it creates the consumer.
	m.mu.Lock()
	m.warm[url] = func() {}
	m.mu.Unlock()
	m.getOrCreateWarm(url)
	if consumerCount(m) != 1 {
		t.Fatal("getOrCreateWarm must create the consumer when the URL is warm")
	}
}

func TestSetWarmURLsNilHubNoop(t *testing.T) {
	m := NewHLSManager(nil)
	defer m.Close()
	m.SetWarmURLs([]string{"rtsp://192.0.2.44:554/sub"}) // must not panic
	if consumerCount(m) != 0 {
		t.Fatal("SetWarmURLs must be a no-op without a hub")
	}
}

func TestCloseSignalsDoneAndStopsWarming(t *testing.T) {
	hub := rtsp.NewHub(context.Background())
	const url = "rtsp://192.0.2.50:554/sub"
	src := rtsp.NewSource(url) // no params: any supervisor would block on WaitForVideoParams
	hub.SetSourceForTest(url, src)

	m := NewHLSManager(hub)
	m.SetWarmURLs([]string{url}) // spawns a supervisor that blocks on params

	m.Close()

	// Done must be closed after Close (so the reconcile loop exits).
	select {
	case <-m.Done():
	default:
		t.Fatal("Done() must be closed after Close()")
	}

	// SetWarmURLs after Close must be an inert no-op.
	m.SetWarmURLs([]string{url})
	if consumerCount(m) != 0 {
		t.Fatal("SetWarmURLs after Close must not create consumers")
	}
}

// A public HLS request that arrives before the source has video params creates
// a decoder-less consumer that drops every packet. Because warm consumers are
// exempt from idle reaping, the warm supervisor must rebuild it with a working
// decoder once params arrive - otherwise that camera's live HLS is poisoned for
// the process lifetime.
func TestWarmRebuildsConsumerPoisonedBeforeParams(t *testing.T) {
	hub := rtsp.NewHub(context.Background())
	const url = "rtsp://192.0.2.46:554/sub"
	src := rtsp.NewSource(url) // no video track yet
	hub.SetSourceForTest(url, src)

	m := NewHLSManager(hub)
	defer m.Close()

	m.SetWarmURLs([]string{url}) // supervisor blocks on params

	// Public request before any params: creates a decoder-less consumer.
	poisoned := m.getOrCreate(url)
	if poisoned == nil || poisoned.h264Decoder != nil {
		t.Fatal("precondition: a consumer built before params must have no decoder")
	}

	// Params arrive; the warm supervisor must rebuild with a working decoder.
	src.SetVideoTrack(h264Params())
	waitFor(t, time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		c, ok := m.consumers[url]
		return ok && c != poisoned && c.h264Decoder != nil
	})
}

// A viewer joins halfway through a two-second GOP. A continuous cached
// prefix saves a full keyframe interval without shortening the live window.
func TestHLSJoinDuringGOP(t *testing.T) {
	for _, tc := range []struct {
		name    string
		skip    int
		jump    int
		readyAt int
	}{
		{"continuous", -1, 0, 121},
		{"missing packet", 4, 0, 141},
		{"timestamp jump", -1, 175500, 141},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const url = "rtsp://camera.invalid/live"
			hub := rtsp.NewHub(t.Context())
			defer hub.Close()
			src := rtsp.NewSource(url)
			src.SetVideoTrack(&rtsp.TrackInfo{Codec: "H264", SPS: lossTestSPS, PPS: lossTestPPS})
			src.SetAudioTrack(&rtsp.TrackInfo{Codec: "AAC", ClockRate: 16000, ChannelCount: 1})
			hub.SetSourceForTest(url, src)
			m := NewHLSManager(hub)
			defer m.Close()
			for i := 0; i <= tc.readyAt; i++ {
				if i == 10 {
					m.Playlist(url)
				}
				if i == tc.skip {
					continue
				}
				payload := seiTestP
				if i%20 == 0 {
					payload = seiTestIDR
				}
				ts := i*9000 - 45000
				if i >= 5 {
					ts += tc.jump
				}
				src.SimulateVideoRTPForTest(&rtp.Packet{Header: rtp.Header{SequenceNumber: uint16(65530 + i), Timestamp: uint32(ts)}, Payload: payload})
				src.SimulateAudioRTPForTest(&rtp.Packet{Header: rtp.Header{SequenceNumber: uint16(i), Timestamp: uint32(i * 1024), Marker: true}, Payload: []byte{0, 16, 0, 8, 1}})
				if i == tc.readyAt-1 {
					ctx, cancel := context.WithCancel(t.Context())
					cancel()
					if _, ok := m.PlaylistWait(ctx, url); ok {
						t.Fatal("published an incomplete live window")
					}
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			pl, ok := m.PlaylistWait(ctx, url)
			if !ok || strings.Count(pl, "#EXTINF:") != 6 {
				t.Fatalf("expected six complete segments by frame %d", tc.readyAt)
			}
			data, ok := m.Segment(url, 0)
			var parts fmp4.Parts
			if !ok || parts.Unmarshal(data) != nil || len(parts) != 1 || len(parts[0].Tracks) != 2 {
				t.Fatal("missing initial video or audio")
			}
			video, audio := parts[0].Tracks[0], parts[0].Tracks[1]
			if len(video.Samples) != 20 || video.Samples[0].IsNonSyncSample {
				t.Fatal("missing initial IDR or duplicate picture")
			}
			var want uint64
			if tc.skip < 0 && tc.jump == 0 {
				want = 16000
			}
			if audio.BaseTime != want {
				t.Fatalf("audio starts at %d, want %d", audio.BaseTime, want)
			}
		})
	}
}

func TestHLSJoinDuringGOPTranscodedAudio(t *testing.T) {
	withFakeEncoder(t, func(int, int) (aacEncoder, error) { return &fakeAACEncoder{}, nil })
	const url = "rtsp://camera.invalid/live"
	hub := rtsp.NewHub(t.Context())
	defer hub.Close()
	src := rtsp.NewSource(url)
	src.SetVideoTrack(&rtsp.TrackInfo{Codec: "H264", SPS: lossTestSPS, PPS: lossTestPPS})
	src.SetAudioTrack(&rtsp.TrackInfo{Codec: "PCMU", ClockRate: 8000, ChannelCount: 1})
	hub.SetSourceForTest(url, src)
	m := NewHLSManager(hub)
	defer m.Close()
	// At two fps the decoder can receive half a second of audio before
	// the next video packet releases the keyframe that cuts the segment.
	for i := 0; i <= 9; i++ {
		if i == 3 {
			m.Playlist(url)
		}
		payload := seiTestP
		if i%4 == 0 {
			payload = seiTestIDR
		}
		src.SimulateVideoRTPForTest(&rtp.Packet{Header: rtp.Header{SequenceNumber: uint16(i), Timestamp: uint32(i * 45000)}, Payload: payload})
		src.SimulateAudioRTPForTest(&rtp.Packet{Header: rtp.Header{SequenceNumber: uint16(i), Timestamp: uint32(i * 4000)}, Payload: make([]byte, 4000)})
	}
	audio := func(id uint64) *fmp4.PartTrack {
		t.Helper()
		data, ok := m.Segment(url, id)
		var parts fmp4.Parts
		if !ok || parts.Unmarshal(data) != nil || len(parts) != 1 || len(parts[0].Tracks) != 2 {
			t.Fatalf("missing audio in segment %d", id)
		}
		return parts[0].Tracks[1]
	}
	first, second := audio(0), audio(1)
	end := first.BaseTime
	for _, s := range first.Samples {
		end += uint64(s.Duration)
	}
	if first.BaseTime == 0 || end > second.BaseTime || second.BaseTime != 2*hlsTranscodeSampleRate {
		t.Fatalf("first audio [%d,%d), next starts at %d", first.BaseTime, end, second.BaseTime)
	}
}
