package media

import (
	"encoding/binary"
	"image"
	"log/slog"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/pion/rtp"

	"github.com/rvben/vedetta/internal/h264au"
	"github.com/rvben/vedetta/internal/rtsp"
)

// SnapshotConsumer keeps the latest random-access unit of the main (high-res)
// stream and decodes it when something asks for the frame.
//
// Snapshots are read on events, far less often than a keyframe arrives, and
// decoding and converting a full-resolution frame is the expensive part: a
// keyframe nobody asks for costs one copy of its bytes. The price is paid by
// the first reader of each keyframe, which waits for one decode.
//
// A unit with an IDR picture decodes on its own. A unit that is random access
// through a recovery point (an intra picture in an open GOP) does not: a
// decoder wants an IDR picture first and then refuses a picture whose
// frame_num does not follow on. So such a unit is kept together with the
// latest IDR unit and decoded on a new decoder, straight after that IDR unit
// and renumbered to follow it. An intra picture refers to no other picture,
// so what comes out is the picture the camera sent.
type SnapshotConsumer struct {
	camera string

	// h264Decoder, sps, pps and anchor belong to the RTP fan-out goroutine.
	h264Decoder *rtsp.H264AccessUnitDecoder
	// sps and pps hold the latest parameter set seen for each ID. A slice may
	// refer to a set that arrived with a keyframe nobody decoded.
	sps [maxSPSID + 1][]byte
	pps [maxPPSID + 1][]byte
	// anchor is the latest unit with an IDR picture, kept for the
	// recovery-point units that follow it, and anchorAt when it arrived.
	anchor   []byte
	anchorAt time.Time

	// mu guards the undecoded units. The RTP fan-out goroutine takes it for
	// every keyframe, so nothing slow ever runs under it.
	mu sync.Mutex
	// unit is the latest random-access unit, empty once a reader took it.
	unit keyUnit
	// older is the unread unit that unit replaced, decoded when unit turns
	// out to be damaged.
	older keyUnit

	// decodeMu serialises readers: the decoder and everything below belong to
	// whoever holds it.
	decodeMu sync.Mutex
	frameDec FrameDecoder
	// newDecoder builds the replacement for a decoder that failed on a unit or
	// was drained, and the decoder each recovery-point unit is decoded on.
	newDecoder func() FrameDecoder
	// used says frameDec has been given a unit.
	used   bool
	closed bool
	// picture is the buffer a reusing decoder decodes into. It is converted
	// before decodeMu is released, so no reader ever sees it half written.
	picture *image.YCbCr
	// lastFrame is the latest decoded frame and lastTime when its unit
	// arrived. A frame is never written again once handed out.
	lastFrame *image.RGBA
	lastTime  time.Time

	closeOnce sync.Once
}

// NewSnapshotConsumer creates a consumer that serves the latest full-resolution
// frame of the main stream. Returns nil if the track is not H264 or no H264
// decoder is available.
func NewSnapshotConsumer(camera string, track *rtsp.TrackInfo) *SnapshotConsumer {
	if track == nil || track.Codec != "H264" {
		return nil
	}

	// The track's parameter sets are read once: the source may fill them in
	// later from another goroutine, and every unit carries its own anyway.
	sps, pps := track.SPS, track.PPS

	// Build the frame decoder up front so the consumer is only created when
	// decode is actually possible. Honors the configured hwaccel preference and
	// falls back to software; on hardware-only systems this succeeds even when
	// OpenH264 is absent.
	frameDec := NewDefaultFrameDecoder(sps, pps)
	if frameDec == nil {
		slog.Warn("snapshot consumer: no H264 decoder available", "camera", camera)
		return nil
	}

	h264Format := &format.H264{
		PayloadTyp:        96,
		PacketizationMode: 1,
		SPS:               sps,
		PPS:               pps,
	}
	dec, err := h264Format.CreateDecoder()
	if err != nil {
		frameDec.Close()
		slog.Warn("snapshot consumer: failed to create H264 RTP decoder", "camera", camera, "error", err)
		return nil
	}

	sc := &SnapshotConsumer{
		camera:      camera,
		h264Decoder: rtsp.NewH264AccessUnitDecoder(dec),
		frameDec:    frameDec,
		newDecoder:  func() FrameDecoder { return NewDefaultFrameDecoder(sps, pps) },
	}
	sc.rememberParameterSet(sps)
	sc.rememberParameterSet(pps)

	slog.Info("snapshot consumer enabled for main stream", "camera", camera)
	return sc
}

// LastFrame returns the latest full-resolution frame, or nil.
func (sc *SnapshotConsumer) LastFrame() *image.RGBA {
	frame, _ := sc.LastFrameAt()
	return frame
}

// LastFrameAt returns the latest full-resolution frame with the time its
// keyframe arrived. The first call after a new keyframe decodes it; later calls
// share the result. When that unit does not decode, the unread one before it
// is tried, then the IDR unit either of them follows when it is newer than the
// frame, and failing that the previous frame stays in place.
func (sc *SnapshotConsumer) LastFrameAt() (*image.RGBA, time.Time) {
	sc.decodeMu.Lock()
	defer sc.decodeMu.Unlock()

	sc.mu.Lock()
	unit, older := sc.unit, sc.older
	sc.unit, sc.older = keyUnit{}, keyUnit{}
	sc.mu.Unlock()

	if !sc.decodeLocked(unit) && !sc.decodeLocked(older) {
		for _, u := range []keyUnit{unit, older} {
			if u.after != nil && u.afterAt.After(sc.lastTime) && sc.decodeLocked(keyUnit{data: u.after, at: u.afterAt}) {
				break
			}
		}
	}
	return sc.lastFrame, sc.lastTime
}

// decodeLocked makes u the latest frame and reports whether it decoded. A
// decoder that failed or had to be drained is replaced. The caller holds
// decodeMu.
func (sc *SnapshotConsumer) decodeLocked(u keyUnit) bool {
	if u.data == nil || sc.closed {
		return false
	}
	data := u.data
	if u.after != nil {
		// The decoder must have seen nothing but the IDR unit and this one.
		var ok bool
		if data, ok = withFrameNum(u.data, 1); !ok {
			return false
		}
		if sc.used {
			if sc.newDecoder == nil {
				return false
			}
			sc.replaceDecoderLocked()
		}
	}
	if sc.frameDec == nil {
		// The last replacement could not be built: try again for this unit.
		if sc.newDecoder == nil {
			return false
		}
		if sc.frameDec = sc.newDecoder(); sc.frameDec == nil {
			return false
		}
	}
	if u.after != nil {
		if picture, spent := sc.decodeUnitLocked(u.after); picture == nil || spent {
			// A decoder that was drained for the IDR picture takes no more
			// input, so the unit that follows it cannot be decoded.
			sc.replaceDecoderLocked()
			return false
		}
	}
	picture, spent := sc.decodeUnitLocked(data)
	if picture == nil {
		sc.replaceDecoderLocked()
		return false
	}
	sc.lastFrame = ycbcrToRGBA(picture)
	sc.lastTime = u.at
	if spent || u.after != nil {
		// After a renumbered unit the decoder's idea of the stream is not the
		// camera's, and it can refuse the IDR unit that comes next.
		sc.replaceDecoderLocked()
	}
	return true
}

// decodeUnitLocked decodes one unit into the reusable picture buffer. The
// caller holds decodeMu.
func (sc *SnapshotConsumer) decodeUnitLocked(unit []byte) (picture *image.YCbCr, spent bool) {
	sc.used = true
	picture, spent = decodeKeyframe(sc.frameDec, unit, sc.picture)
	if picture != nil {
		if _, reuses := sc.frameDec.(reusingFrameDecoder); reuses {
			sc.picture = picture
		}
	}
	return picture, spent
}

// replaceDecoderLocked swaps in a new decoder after a unit failed to decode,
// the decoder had to be drained for its picture, or it decoded a renumbered
// unit. A decoder that rejected a damaged unit can reject the intact one that
// follows, and a drained one accepts no more input. When no decoder can be
// built the consumer is left without one and the next read tries again. The
// caller holds decodeMu.
func (sc *SnapshotConsumer) replaceDecoderLocked() {
	if sc.newDecoder == nil {
		return
	}
	if sc.frameDec != nil {
		sc.frameDec.Close()
	}
	sc.frameDec = sc.newDecoder()
	sc.used = false
}

// Close releases decoder resources, waiting for a decode in progress. The last
// frame stays readable. Safe to call more than once.
func (sc *SnapshotConsumer) Close() {
	sc.closeOnce.Do(func() {
		sc.decodeMu.Lock()
		defer sc.decodeMu.Unlock()
		sc.closed = true
		if sc.frameDec != nil {
			sc.frameDec.Close()
		}
		// Nothing can decode the pending units any more.
		sc.mu.Lock()
		sc.unit, sc.older = keyUnit{}, keyUnit{}
		sc.mu.Unlock()
	})
}

// OnVideoRTP reassembles NAL units and keeps the random-access units.
func (sc *SnapshotConsumer) OnVideoRTP(pkt *rtp.Packet) {
	if sc.h264Decoder == nil {
		return
	}

	au, _, err := sc.h264Decoder.Decode(pkt)
	if err != nil {
		return
	}

	if !h264.IsRandomAccess(au) {
		return
	}

	// Learn the parameter sets this unit brings, and find its first slice.
	var slice []byte
	hasIDR, intra := false, true
	size := 0
	for _, nalu := range au {
		if len(nalu) == 0 {
			continue
		}
		switch h264.NALUType(nalu[0] & 0x1F) {
		case h264.NALUTypeSPS, h264.NALUTypePPS:
			sc.rememberParameterSet(nalu)
			continue
		case h264.NALUTypeIDR:
			hasIDR = true
			if slice == nil {
				slice = nalu
			}
		case h264.NALUTypeNonIDR:
			// A unit is also random access through a recovery point, without an IDR.
			if slice == nil {
				slice = nalu
			}
			intra = intra && h264au.IsIntraSlice(nalu)
		}
		size += 4 + len(nalu)
	}

	// The unit may be the first one its decoder sees, so it starts with the
	// PPS its first slice refers to and the SPS that PPS refers to, in the order
	// a decoder needs them. No other set goes in: a decoder that holds a single
	// pair takes the last one it is given. A unit whose sets are unknown cannot
	// be decoded and is not kept.
	//
	// A recovery point without an IDR picture is kept when the picture is
	// intra coded and an IDR unit came before it. A recovery point on a
	// picture with inter slices (gradual refresh) only promises a correct
	// picture some frames later, to a decoder that decodes all of them.
	if !hasIDR && (!intra || sc.anchor == nil) {
		return
	}
	ppsID, ok := sliceParameterSetID(slice)
	if !ok || sc.pps[ppsID] == nil {
		return
	}
	pps := sc.pps[ppsID]
	spsID, ok := ppsSequenceID(pps)
	if !ok || sc.sps[spsID] == nil {
		return
	}
	sps := sc.sps[spsID]

	unit := make([]byte, 0, size+8+len(sps)+len(pps))
	appendNALU := func(nalu []byte) {
		unit = append(unit, 0, 0, 0, 1)
		unit = append(unit, nalu...)
	}
	appendNALU(sps)
	appendNALU(pps)
	for _, nalu := range au {
		if len(nalu) == 0 {
			continue
		}
		switch h264.NALUType(nalu[0] & 0x1F) {
		case h264.NALUTypeSPS, h264.NALUTypePPS:
		default:
			appendNALU(nalu)
		}
	}

	arrived := keyUnit{data: unit, at: time.Now()}
	if hasIDR {
		sc.anchor, sc.anchorAt = unit, arrived.at
	} else {
		arrived.after, arrived.afterAt = sc.anchor, sc.anchorAt
	}
	sc.mu.Lock()
	sc.older, sc.unit = sc.unit, arrived
	sc.mu.Unlock()
}

// keyUnit is a random-access unit as an Annex B stream.
type keyUnit struct {
	data []byte
	at   time.Time
	// after is the IDR unit to decode first, for a unit that is random access
	// through a recovery point, and afterAt when that unit arrived. It is nil
	// for a unit with an IDR picture.
	after   []byte
	afterAt time.Time
}

// The largest seq_parameter_set_id and pic_parameter_set_id H.264 allows.
const (
	maxSPSID = 31
	maxPPSID = 255
)

// rememberParameterSet stores an SPS or PPS under its ID and returns that ID.
// A set whose ID cannot be read is not stored and reports false; any other
// NAL unit type is ignored the same way.
func (sc *SnapshotConsumer) rememberParameterSet(nalu []byte) (id uint32, ok bool) {
	if len(nalu) == 0 {
		return 0, false
	}
	switch h264.NALUType(nalu[0] & 0x1F) {
	case h264.NALUTypeSPS:
		// profile_idc, the constraint flags and level_idc precede the ID.
		if id, ok = parameterSetID(nalu, 24, maxSPSID); ok {
			sc.sps[id] = nalu
		}
	case h264.NALUTypePPS:
		if id, ok = parameterSetID(nalu, 0, maxPPSID); ok {
			sc.pps[id] = nalu
		}
	}
	return id, ok
}

// parameterSetID reads the Exp-Golomb ID that starts bit bits into the payload
// of a parameter set NAL unit. It reports false when the unit is too short or
// the ID exceeds limit.
func parameterSetID(nalu []byte, bit int, limit uint32) (uint32, bool) {
	ids, ok := h264au.ReadGolombs(nalu, bit, 1)
	if !ok || ids[0] > limit {
		return 0, false
	}
	return ids[0], true
}

// ppsSequenceID returns the seq_parameter_set_id a PPS refers to, the field
// after its own ID.
func ppsSequenceID(pps []byte) (uint32, bool) {
	ids, ok := h264au.ReadGolombs(pps, 0, 2)
	if !ok || ids[1] > maxSPSID {
		return 0, false
	}
	return ids[1], true
}

// sliceParameterSetID returns the pic_parameter_set_id of a slice NAL unit,
// the field after first_mb_in_slice and slice_type.
func sliceParameterSetID(slice []byte) (uint32, bool) {
	ids, ok := h264au.ReadGolombs(slice, 0, 3)
	if !ok || ids[2] > maxPPSID {
		return 0, false
	}
	return ids[2], true
}

// OnAudioRTP is a no-op.
func (sc *SnapshotConsumer) OnAudioRTP(_ *rtp.Packet) {}

// OnDisconnect is called when the source disconnects.
func (sc *SnapshotConsumer) OnDisconnect() {}

// ycbcrToRGBA converts a YCbCr image to RGBA at native resolution.
func ycbcrToRGBA(img *image.YCbCr) *image.RGBA {
	bounds := img.Rect
	w, h := bounds.Dx(), bounds.Dy()
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	if w <= 0 || h <= 0 {
		return rgba
	}
	if bounds.Min.X != 0 || bounds.Min.Y != 0 {
		for dy := range h {
			sy := dy + bounds.Min.Y
			for dx := range w {
				sx := dx + bounds.Min.X
				ci := (sy/2)*img.CStride + sx/2
				yy := int(img.Y[sy*img.YStride+sx])
				cbb := int(img.Cb[ci]) - 128
				crr := int(img.Cr[ci]) - 128
				off := dy*rgba.Stride + dx*4
				rgba.Pix[off] = clampByte(yy + ((91881*crr + 32768) >> 16))
				rgba.Pix[off+1] = clampByte(yy - ((22554*cbb + 46802*crr + 32768) >> 16))
				rgba.Pix[off+2] = clampByte(yy + ((116130*cbb + 32768) >> 16))
				rgba.Pix[off+3] = 255
			}
		}
		return rgba
	}

	// Colour offsets depend only on chroma, so compute them once per 2x2
	// block (and its RGB24 counterpart) rather than three times per pixel.
	// clampByte is branchless; pixel data made these branches mispredict often.
	cw := (w + 1) / 2
	for cy := 0; cy < (h+1)/2; cy++ {
		y0 := cy * 2
		l0 := img.Y[y0*img.YStride : y0*img.YStride+w]
		p0 := rgba.Pix[y0*rgba.Stride : y0*rgba.Stride+w*4]
		l1, p1 := l0, p0
		if y0+1 < h {
			l1 = img.Y[(y0+1)*img.YStride : (y0+1)*img.YStride+w]
			p1 = rgba.Pix[(y0+1)*rgba.Stride : (y0+1)*rgba.Stride+w*4]
		}
		cbRow := img.Cb[cy*img.CStride : cy*img.CStride+cw]
		crRow := img.Cr[cy*img.CStride : cy*img.CStride+cw]
		for cx := 0; cx < w/2; cx++ {
			cbb := int(cbRow[cx]) - 128
			crr := int(crRow[cx]) - 128
			rOff := (91881*crr + 32768) >> 16
			gOff := -((22554*cbb + 46802*crr + 32768) >> 16)
			bOff := (116130*cbb + 32768) >> 16

			x := cx * 2
			i := x * 4
			putRGBA(p0[i:], int(l0[x]), rOff, gOff, bOff)
			putRGBA(p0[i+4:], int(l0[x+1]), rOff, gOff, bOff)
			putRGBA(p1[i:], int(l1[x]), rOff, gOff, bOff)
			putRGBA(p1[i+4:], int(l1[x+1]), rOff, gOff, bOff)
		}
		if w&1 == 1 {
			cx, x := w/2, w-1
			i := x * 4
			cbb := int(cbRow[cx]) - 128
			crr := int(crRow[cx]) - 128
			rOff := (91881*crr + 32768) >> 16
			gOff := -((22554*cbb + 46802*crr + 32768) >> 16)
			bOff := (116130*cbb + 32768) >> 16
			putRGBA(p0[i:], int(l0[x]), rOff, gOff, bOff)
			putRGBA(p1[i:], int(l1[x]), rOff, gOff, bOff)
		}
	}
	return rgba
}

func putRGBA(dst []byte, y, rOff, gOff, bOff int) {
	v := uint32(clampByte(y+rOff)) |
		uint32(clampByte(y+gOff))<<8 |
		uint32(clampByte(y+bOff))<<16 |
		0xff000000
	binary.LittleEndian.PutUint32(dst, v)
}
