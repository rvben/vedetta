package rtsp

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/pion/rtp"
)

func newAccessUnitTestDecoder(t *testing.T) *H264AccessUnitDecoder {
	t.Helper()
	inner := &rtph264.Decoder{PacketizationMode: 1}
	if err := inner.Init(); err != nil {
		t.Fatalf("init RTP/H264 decoder: %v", err)
	}
	return NewH264AccessUnitDecoder(inner)
}

func TestH264AccessUnitDecoderIgnoresSpuriousMarkerBits(t *testing.T) {
	dec := newAccessUnitTestDecoder(t)

	packets := []*rtp.Packet{
		{Header: rtp.Header{SequenceNumber: 65535, Timestamp: 9000, Marker: true}, Payload: []byte{0x06, 0xaa}},
		{Header: rtp.Header{SequenceNumber: 0, Timestamp: 9000, Marker: true}, Payload: []byte{0x65, 0xbb}},
		{Header: rtp.Header{SequenceNumber: 1, Timestamp: 12000, Marker: true}, Payload: []byte{0x41, 0xcc}},
	}

	for i := 0; i < 2; i++ {
		au, _, err := dec.Decode(packets[i])
		if !errors.Is(err, rtph264.ErrMorePacketsNeeded) {
			t.Fatalf("packet %d error = %v, want ErrMorePacketsNeeded", i, err)
		}
		if au != nil {
			t.Fatalf("packet %d emitted a partial access unit: %v", i, au)
		}
	}

	au, timestamp, err := dec.Decode(packets[2])
	if err != nil {
		t.Fatalf("timestamp boundary decode: %v", err)
	}
	if timestamp != 9000 {
		t.Fatalf("access-unit timestamp = %d, want 9000", timestamp)
	}
	if len(au) != 2 || au[0][0] != 0x06 || au[1][0] != 0x65 {
		t.Fatalf("access unit = %v, want combined SEI and IDR NALs", au)
	}
}

func TestH264AccessUnitDecoderFlushesFinalFrame(t *testing.T) {
	dec := newAccessUnitTestDecoder(t)
	pkt := &rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 1, Timestamp: 4500, Marker: true},
		Payload: []byte{0x65, 0xdd},
	}

	if au, _, err := dec.Decode(pkt); !errors.Is(err, rtph264.ErrMorePacketsNeeded) || au != nil {
		t.Fatalf("initial decode = (%v, %v), want buffered frame", au, err)
	}

	au, timestamp, err := dec.Flush()
	if err != nil {
		t.Fatalf("flush: %v", err)
	}
	if timestamp != 4500 {
		t.Fatalf("flushed timestamp = %d, want 4500", timestamp)
	}
	if len(au) != 1 || au[0][0] != 0x65 {
		t.Fatalf("flushed access unit = %v, want IDR", au)
	}
	if au, _, err := dec.Flush(); err != nil || len(au) != 0 {
		t.Fatalf("second flush = (%v, %v), want no frame", au, err)
	}
}

func TestH264AccessUnitDecoderFlushIncompleteFragment(t *testing.T) {
	dec := newAccessUnitTestDecoder(t)
	start := &rtp.Packet{Payload: []byte{0x7c, 0x85, 0x88}}
	if _, _, err := dec.Decode(start); !errors.Is(err, rtph264.ErrMorePacketsNeeded) {
		t.Fatal(err)
	}
	if au, _, err := dec.Flush(); err != nil || len(au) != 0 {
		t.Fatalf("flush = (%v, %v), want no frame", au, err)
	}
}

// Join on either side of a lost fragment, receive two whole pictures, then
// disconnect during the next one. Only the two intact pictures should survive.
func FuzzH264AccessUnitJoin(f *testing.F) {
	f.Add(uint32(0), uint16(1), byte(8), byte(2), true, false)
	f.Add(^uint32(1000), ^uint16(2), byte(32), byte(64), false, true)
	f.Fuzz(func(t *testing.T, ts uint32, seq uint16, size, length byte, tailOnly, marker bool) {
		enc := rtph264.Encoder{
			PacketizationMode: 1, PayloadMaxSize: 8 + int(size%32),
			InitialSequenceNumber: &seq, SSRC: new(uint32),
		}
		if err := enc.Init(); err != nil {
			t.Fatal(err)
		}
		dec := newAccessUnitTestDecoder(t)
		nalus := [][]byte{
			bytes.Repeat([]byte{0x41}, 80),
			bytes.Repeat([]byte{0x65}, 1+int(length)),
			bytes.Repeat([]byte{0x41}, 1+int(size)),
			bytes.Repeat([]byte{0x41}, 80),
		}
		want := 1
		check := func(au [][]byte, timestamp uint32, err error) {
			t.Helper()
			if err != nil || want > 2 || len(au) != 1 || !bytes.Equal(au[0], nalus[want]) || timestamp != ts+uint32(want)*3000 {
				t.Fatalf("picture %d: got %x at %d, error %v (base %d)", want, au, timestamp, err, ts)
			}
			want++
		}
		for i, nalu := range nalus {
			packets, err := enc.Encode([][]byte{nalu})
			if err != nil {
				t.Fatal(err)
			}
			if i == 0 && tailOnly {
				packets = packets[1:]
			} else if i == 0 || i == 3 {
				packets = packets[:len(packets)-1]
			}
			for _, p := range packets {
				p.Timestamp = ts + uint32(i)*3000
				p.Marker = marker
				au, timestamp, err := dec.Decode(p)
				if errors.Is(err, rtph264.ErrMorePacketsNeeded) || (i == 0 && tailOnly && errors.Is(err, rtph264.ErrNonStartingPacketAndNoPrevious)) {
					continue
				}
				check(au, timestamp, err)
			}
		}
		check(dec.Flush())
		if want != 3 {
			t.Fatalf("got %d pictures, want 2", want-1)
		}
	})
}

// Lose a packet from the middle slice, including either end of a fragmented
// slice. Neither a later slice nor a spurious marker can repair the picture.
func FuzzH264AccessUnitSliceLoss(f *testing.F) {
	f.Add(uint32(0), uint16(65534), byte(1), byte(0), true)
	f.Add(^uint32(1000), uint16(0), byte(24), byte(1), false)
	f.Add(uint32(90), uint16(5), byte(24), byte(3), true)
	f.Fuzz(func(t *testing.T, ts uint32, seq uint16, size, lost byte, marker bool) {
		enc := rtph264.Encoder{PacketizationMode: 1, PayloadMaxSize: 8, InitialSequenceNumber: &seq, SSRC: new(uint32)}
		if err := enc.Init(); err != nil {
			t.Fatal(err)
		}
		dec := newAccessUnitTestDecoder(t)
		first, last := []byte{0x65, 1}, []byte{0x65, 2}
		want := [][]byte{first, last}
		var count int
		check := func(au [][]byte, timestamp uint32) {
			t.Helper()
			if count >= len(want) || timestamp != ts+uint32(count)*6000 || len(au) != 1 || !bytes.Equal(au[0], want[count]) {
				t.Fatalf("picture %d: unexpected %x at %d (base %d)", count, au, timestamp, ts)
			}
			count++
		}
		for i, nal := range [][]byte{first, {0x41, 1}, bytes.Repeat([]byte{0x41}, 1+int(size)), {0x41, 3}, last} {
			packets, err := enc.Encode([][]byte{nal})
			if err != nil {
				t.Fatal(err)
			}
			for j, p := range packets {
				if i == 2 && j == int(lost)%len(packets) {
					continue
				}
				p.Timestamp = ts + [...]uint32{0, 3000, 3000, 3000, 6000}[i]
				p.Marker = marker
				au, timestamp, err := dec.Decode(p)
				switch {
				case i == 4:
					if !errors.Is(err, ErrIncompleteH264AccessUnit) || au != nil || timestamp != ts+3000 {
						t.Fatalf("lost picture: got %x at %d, error %v", au, timestamp, err)
					}
				case err == nil:
					check(au, timestamp)
				case !errors.Is(err, rtph264.ErrMorePacketsNeeded) || au != nil:
					t.Fatalf("unexpected output %x, error %v", au, err)
				}
			}
		}
		au, timestamp, err := dec.Flush()
		if err != nil {
			t.Fatal(err)
		}
		check(au, timestamp)
		if count != 2 {
			t.Fatalf("got %d intact pictures", count)
		}
	})
}

func TestH264AccessUnitDecoderUnfinishedLastSlice(t *testing.T) {
	dec := newAccessUnitTestDecoder(t)
	for i, payload := range [][]byte{{0x65, 1}, {0x7c, 0x85, 2}} {
		if au, _, err := dec.Decode(&rtp.Packet{Header: rtp.Header{SequenceNumber: uint16(i)}, Payload: payload}); au != nil || !errors.Is(err, rtph264.ErrMorePacketsNeeded) {
			t.Fatal(au, err)
		}
	}
	if au, _, err := dec.Flush(); err != nil || len(au) != 0 {
		t.Fatalf("flushed incomplete picture: %x, %v", au, err)
	}
}

func TestH264AccessUnitDecoderReferenceLoss(t *testing.T) {
	interrupted := [][]byte{{0x5c, 0x81, 1}}
	predicted := []byte{0x41, 0x9a, 0x84, 3}
	recovery := []byte{24, 0, 5, 6, 6, 1, 0x84, 0x80}
	for _, tc := range []struct {
		name   string
		lost   [][]byte
		next   []byte
		resume bool
	}{
		{"interrupted first fragment", interrupted, predicted, false},
		{"SEI alone", interrupted, recovery, false},
		{"missing first fragment", [][]byte{{0x5c, 0x41, 1}}, predicted, false},
		{"after delimiter", [][]byte{{9, 0xf0}, {0x5c, 0x41, 1}}, predicted, false},
		{"aggregated reference", [][]byte{{0x78, 0, 2, 0x67, 1, 0, 2, 0x41, 1}, {9, 0xf0}}, predicted, false},
		{"aggregated disposable", [][]byte{{0x78, 0, 2, 0x67, 1, 0, 2, 1, 1}, {9, 0xf0}}, predicted, true},
		{"disposable fragment", [][]byte{{0x1c, 0x81, 1}}, predicted, true},
		{"inter recovery point", interrupted, append(recovery, 0, 4, 0x41, 0x9a, 0x84, 3), false},
		{"intra recovery point", interrupted, append(recovery, 0, 4, 0x41, 0x88, 0x84, 3), true},
		{"mixed recovery point", interrupted, append(recovery, 0, 4, 0x41, 0x88, 0x84, 3, 0, 4, 0x41, 0x9a, 0x84, 4), false},
		{"IDR", interrupted, []byte{0x65, 2}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newAccessUnitTestDecoder(t)
			var got []uint32
			send := func(seq uint16, ts uint32, payload []byte) {
				t.Helper()
				au, timestamp, err := d.Decode(&rtp.Packet{Header: rtp.Header{SequenceNumber: seq, Timestamp: ts}, Payload: payload})
				if err == nil && len(au) > 0 {
					got = append(got, timestamp)
				}
			}
			send(1, 0, []byte{0x65, 1})
			for i, payload := range tc.lost {
				send(uint16(2+i*2), 3000, payload)
			}
			send(5, 6000, tc.next)
			send(6, 9000, []byte{0x41, 2})
			au, ts, err := d.Flush()
			if err != nil {
				t.Fatal(err)
			}
			if len(au) > 0 {
				got = append(got, ts)
			}
			want := []uint32{0}
			if tc.resume {
				want = append(want, 6000, 9000)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("got timestamps %v, want %v", got, want)
			}
		})
	}
}
