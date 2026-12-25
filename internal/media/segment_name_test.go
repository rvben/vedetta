package media

import (
	"os"
	"testing"
	"time"

	"github.com/pion/rtp"
)

// When clocks go back an hour, local time repeats. The second 02:10 must not
// open the file that already holds the first one.
func TestRecordingConsumer_RepeatedLocalHourKeepsBothSegments(t *testing.T) {
	amsterdam, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		t.Fatal(err)
	}
	stub := newSegmentRecorderStub()
	rc := NewRecordingConsumer(t.TempDir(), "porch", 10*time.Minute, recordingSource(reliabilityVideoTrack(), nil), testDiskNoFloor(t), stub.save)
	defer rc.Close()

	record := func(start time.Time) string {
		t.Helper()
		rc.mu.Lock()
		defer rc.mu.Unlock()
		if err := rc.openSegment(start.In(amsterdam)); err != nil {
			t.Fatalf("open segment at %s: %v", start, err)
		}
		path := rc.currentPath
		for i := range 3 {
			packet := &rtp.Packet{
				Header:  rtp.Header{PayloadType: 96, Timestamp: uint32(3000 * (i + 1)), Marker: true},
				Payload: []byte{0x65, 0x00, 0x01},
			}
			if err := rc.writer.WriteVideo(packet); err != nil {
				t.Fatalf("write video: %v", err)
			}
		}
		rc.closeCurrentSegment()
		return path
	}

	first := record(time.Date(2026, 10, 25, 0, 10, 0, 0, time.UTC))
	before, err := os.ReadFile(first)
	if err != nil || len(before) == 0 {
		t.Fatalf("first segment was not written: %v", err)
	}
	record(time.Date(2026, 10, 25, 0, 20, 0, 0, time.UTC))
	second := record(time.Date(2026, 10, 25, 1, 10, 0, 0, time.UTC))

	if first == second {
		t.Fatalf("the second 02:10 overwrote the first in %s", first)
	}
	after, err := os.ReadFile(first)
	if err != nil || string(after) != string(before) {
		t.Fatalf("first segment changed (err %v)", err)
	}
	if len(stub.latest) != 3 {
		t.Fatalf("%d segments registered, want 3", len(stub.latest))
	}
}
