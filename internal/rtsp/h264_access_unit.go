package rtsp

import (
	"bytes"
	"errors"
	"iter"
	"slices"

	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/h264au"
)

// ErrIncompleteH264AccessUnit identifies a damaged picture or one that
// may depend on a lost reference. Its timestamp still advances the clock.
var ErrIncompleteH264AccessUnit = errors.New("incomplete H264 access unit")

// H264AccessUnitDecoder assembles H.264 access units by RTP timestamp instead
// of trusting the RTP marker bit. A number of cameras set Marker on every NAL
// unit (including SEI and individual slices), even though RFC 6184 reserves it
// for the final packet of a complete access unit. Passing those packets to the
// stock decoder unchanged produces partial frames, corrupt MP4 samples, and
// visible decoder artifacts.
//
// Timestamp boundaries are authoritative for H.264 RTP and are also supported
// by the underlying decoder. Clearing Marker adds at most one frame of latency
// while making both compliant and non-compliant camera streams deterministic.
type H264AccessUnitDecoder struct {
	decoder          *rtph264.Decoder
	haveTimestamp    bool
	currentTimestamp uint32
	damaged          bool

	// A new picture can be partway through its first NAL while the
	// previous picture is still buffered in the depacketizer.
	havePacket      bool
	packetTimestamp uint32
	nextSequence    uint16
	fragmentOpen    bool
	discarding      bool
	packetReference bool

	// Reference loss takes effect after the older buffered picture, even
	// when the lost picture never delivers a single complete NAL.
	loss                     pictureLoss
	waitRandomAccess         bool
	bufferedAfterLoss        bool
	recoverySPS, recoveryPPS []byte
}

type pictureLoss uint8

const (
	noLoss pictureLoss = iota
	nonReferenceLoss
	referenceLoss
)

// NewH264AccessUnitDecoder wraps a configured RTP/H.264 decoder.
func NewH264AccessUnitDecoder(decoder *rtph264.Decoder) *H264AccessUnitDecoder {
	return &H264AccessUnitDecoder{decoder: decoder}
}

// Decode returns a complete access unit and its original RTP timestamp.
func (d *H264AccessUnitDecoder) Decode(pkt *rtp.Packet) ([][]byte, uint32, error) {
	if d == nil || d.decoder == nil {
		return nil, 0, errors.New("H264 access-unit decoder is not initialized")
	}
	if pkt == nil {
		return nil, 0, errors.New("nil H264 RTP packet")
	}

	// A gap between timestamps cannot be attributed to either picture.
	// Within one timestamp, every slice and fragment must be contiguous.
	continuation := len(pkt.Payload) >= 2 && h264.NALUType(pkt.Payload[0]&31) == h264.NALUTypeFUA && pkt.Payload[1]&0x80 == 0
	if !d.havePacket || pkt.Timestamp != d.packetTimestamp {
		if d.fragmentOpen {
			d.discardPicture()
		}
		if d.discarding {
			if d.packetReference {
				d.loss = referenceLoss
			} else if d.loss == noLoss {
				d.loss = nonReferenceLoss
			}
		}
		d.havePacket = true
		d.packetTimestamp = pkt.Timestamp
		d.discarding = false
		d.packetReference = hasReferenceSlice(pkt.Payload)
		if continuation {
			d.discardPicture()
			return nil, 0, rtph264.ErrNonStartingPacketAndNoPrevious
		}
	} else {
		d.packetReference = d.packetReference || hasReferenceSlice(pkt.Payload)
		if pkt.SequenceNumber != d.nextSequence || d.fragmentOpen != continuation {
			d.discardPicture()
		}
	}
	if d.discarding {
		return nil, 0, rtph264.ErrMorePacketsNeeded
	}
	d.nextSequence = pkt.SequenceNumber + 1

	// Share the immutable payload and normalize Marker on a private copy.
	normalized := *pkt
	normalized.Marker = false
	au, err := d.decoder.Decode(&normalized)
	// ErrMorePacketsNeeded can mean a buffered NAL or a fragment still
	// waiting for its end bit. Only a complete NAL enters the frame buffer.
	if err != nil && !errors.Is(err, rtph264.ErrMorePacketsNeeded) {
		d.discardPicture()
		return nil, 0, err
	}
	d.fragmentOpen = unfinishedFUA(pkt.Payload)
	if d.fragmentOpen {
		return nil, 0, err
	}
	accessUnitTimestamp := d.currentTimestamp
	d.currentTimestamp = pkt.Timestamp
	d.haveTimestamp = true
	au, skip := d.filterPicture(au)
	d.damaged = false
	if d.loss == referenceLoss {
		d.waitRandomAccess = true
	}
	if pkt.Timestamp != accessUnitTimestamp || d.loss != noLoss {
		d.bufferedAfterLoss = skip || d.loss != noLoss
	}
	d.loss = noLoss
	if skip {
		return nil, accessUnitTimestamp, ErrIncompleteH264AccessUnit
	}
	return au, accessUnitTimestamp, err
}

// BufferedAfterLoss reports whether the picture waiting in the decoder
// follows skipped footage. A lost first fragment can leave no buffered
// picture to report through ErrIncompleteH264AccessUnit.
func (d *H264AccessUnitDecoder) BufferedAfterLoss() bool {
	return d.bufferedAfterLoss
}

func (d *H264AccessUnitDecoder) filterPicture(au [][]byte) ([][]byte, bool) {
	if !d.damaged && (!d.waitRandomAccess || len(au) == 0) {
		return au, false
	}
	// Complete parameter NALs can precede a broken slice at the same
	// timestamp. Keep them through recovery without retaining the packet
	// buffers or publishing any part of the damaged picture.
	sps, pps, _ := h264au.TrackParameterSets(au, nil, nil)
	if d.damaged || !canResumePrediction(au) {
		if !d.waitRandomAccess && d.loss != referenceLoss {
			return nil, true
		}
		if sps != nil {
			d.recoverySPS = bytes.Clone(sps)
		}
		if pps != nil {
			d.recoveryPPS = bytes.Clone(pps)
		}
		return nil, true
	}
	d.waitRandomAccess = false
	// Insert after the delimiter, keeping SPS before PPS. Clip the
	// borrowed slice so insertion always uses a private backing array.
	pos := 0
	if h264.NALUType(au[0][0]&31) == h264.NALUTypeAccessUnitDelimiter {
		pos++
	}
	if sps == nil && d.recoverySPS != nil {
		au = slices.Insert(slices.Clip(au), pos, d.recoverySPS)
	}
	if pps == nil && d.recoveryPPS != nil {
		for pos < len(au) && h264.NALUType(au[pos][0]&31) == h264.NALUTypeSPS {
			pos++
		}
		au = slices.Insert(slices.Clip(au), pos, d.recoveryPPS)
	}
	d.recoverySPS, d.recoveryPPS = nil, nil
	return au, false
}

// A recovery-point SEI alone cannot repair missing references. For an
// open GOP, every slice in the recovery picture must be intra-coded.
func canResumePrediction(au [][]byte) bool {
	if !h264.IsRandomAccess(au) {
		return false
	}
	for _, nal := range au {
		if h264.NALUType(nal[0]&31) == h264.NALUTypeNonIDR && !h264au.IsIntraSlice(nal) {
			return false
		}
	}
	return true
}

func (d *H264AccessUnitDecoder) discardPicture() {
	d.discarding = true
	d.fragmentOpen = false
	if d.haveTimestamp && d.currentTimestamp == d.packetTimestamp {
		d.damaged = true
	}
}

// nal_ref_idc on a parameter set or an aggregation header does not tell
// us whether later pictures can depend on the slices in this packet.
func hasReferenceSlice(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	header := payload[0]
	switch h264.NALUType(header & 31) {
	case h264.NALUTypeSTAPA:
		for nal := range stapANALUs(payload) {
			if referenceSlice(nal[0]) {
				return true
			}
		}
		return false
	case h264.NALUTypeFUA:
		if len(payload) < 2 {
			return false
		}
		header = header&0x60 | payload[1]&31
	}
	return referenceSlice(header)
}

func referenceSlice(header byte) bool {
	typ := h264.NALUType(header & 31)
	return typ == h264.NALUTypeIDR || (typ >= h264.NALUTypeNonIDR && typ <= h264.NALUTypeDataPartitionC && header&0x60 != 0)
}

func stapANALUs(payload []byte) iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		for rest := payload[1:]; len(rest) >= 2; {
			size := int(rest[0])<<8 | int(rest[1])
			rest = rest[2:]
			if size == 0 || size > len(rest) || !yield(rest[:size]) {
				return
			}
			rest = rest[size:]
		}
	}
}

func unfinishedFUA(payload []byte) bool {
	return len(payload) >= 2 && h264.NALUType(payload[0]&0x1f) == h264.NALUTypeFUA && payload[1]&0x40 == 0
}

// BufferedTimestamp reports the timestamp of the access unit waiting for
// the next complete NAL, even when fragments of a later unit have arrived.
func (d *H264AccessUnitDecoder) BufferedTimestamp() (uint32, bool) {
	return d.currentTimestamp, d.haveTimestamp && d.decoder != nil
}

// Flush ends decoding and returns the final buffered access unit for finite
// writers that must not lose the last frame when a segment closes.
func (d *H264AccessUnitDecoder) Flush() ([][]byte, uint32, error) {
	if d == nil || d.decoder == nil {
		return nil, 0, nil
	}
	decoder := d.decoder
	d.decoder = nil
	if d.fragmentOpen {
		d.discardPicture()
	}
	if !d.haveTimestamp || d.damaged {
		return nil, 0, nil
	}

	// An Access Unit Delimiter at the next timestamp forces the underlying
	// timestamp-based assembler to emit its current buffer. The synthetic AUD
	// remains buffered inside a decoder that is about to be discarded.
	pkt := &rtp.Packet{
		Header:  rtp.Header{Timestamp: d.currentTimestamp + 1},
		Payload: []byte{0x09, 0xf0},
	}
	au, err := decoder.Decode(pkt)
	au, skip := d.filterPicture(au)
	if skip {
		return nil, 0, nil
	}
	return au, d.currentTimestamp, err
}
