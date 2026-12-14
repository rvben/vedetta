package rtsp

import (
	"bytes"
	"errors"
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
		{Header: rtp.Header{SequenceNumber: 1, Timestamp: 9000, Marker: true}, Payload: []byte{0x06, 0xaa}},
		{Header: rtp.Header{SequenceNumber: 2, Timestamp: 9000, Marker: true}, Payload: []byte{0x65, 0xbb}},
		{Header: rtp.Header{SequenceNumber: 3, Timestamp: 12000, Marker: true}, Payload: []byte{0x41, 0xcc}},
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
