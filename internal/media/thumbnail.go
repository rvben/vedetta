package media

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"

	"github.com/rvben/vedetta/internal/h264au"
)

type thumbnail struct {
	info   os.FileInfo
	offset int64
	data   []byte
}

// ExtractThumbnail returns a JPEG of the last keyframe at or before offset.
// The index, decoder parameters and picture all come from the open recording.
func (c *HLSCache) ExtractThumbnail(f *os.File, offset time.Duration) ([]byte, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	idx, err := c.index(f, info)
	if err != nil {
		return nil, err
	}
	if idx.avc == nil {
		return nil, fmt.Errorf("no H264 video track")
	}
	target := tickAt(offset, idx.scales[idx.videoID])
	var keyframe *fragment
	for i := range idx.fragments {
		frag := &idx.fragments[i]
		video := frag.traf(idx.videoID)
		if video == nil {
			continue
		}
		if video.decodeTime > target {
			break
		}
		if video.isSync {
			keyframe = frag
		}
	}
	if keyframe == nil {
		return nil, fmt.Errorf("no keyframe at or before %s", offset)
	}

	c.mu.Lock()
	for _, entry := range c.thumbnails {
		if entry.offset == keyframe.moofOffset && entry.info != nil && sameRecordingVersion(entry.info, info) {
			c.mu.Unlock()
			return entry.data, nil
		}
	}
	c.mu.Unlock()

	unit, err := idx.thumbnailUnit(f, keyframe)
	if err != nil {
		return nil, err
	}
	dec := NewH264Decoder()
	if dec == nil {
		return nil, fmt.Errorf("OpenH264 unavailable")
	}
	defer dec.Close()
	picture := dec.DecodeKeyframeInto(unit, nil)
	if picture == nil {
		return nil, fmt.Errorf("decode produced no frame")
	}
	data, err := encodeJPEGThumbnail(picture, 320, 60)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	c.thumbnails[c.nextThumbnail] = thumbnail{info: info, offset: keyframe.moofOffset, data: data}
	c.nextThumbnail = (c.nextThumbnail + 1) % len(c.thumbnails)
	c.mu.Unlock()
	return data, nil
}

// Legacy segments can carry parameter sets as separate samples. Stop at
// the first random access picture and ignore interleaved audio.
func (idx *recordingIndex) thumbnailUnit(f *os.File, frag *fragment) ([]byte, error) {
	data, err := frag.readAVCFragment(f, nil)
	if err != nil {
		return nil, err
	}
	var parts fmp4.Parts
	if err := parts.Unmarshal(data); err != nil {
		return nil, err
	}
	sps, pps := idx.avc.SPS, idx.avc.PPS
	for _, part := range parts {
		for _, track := range part.Tracks {
			if uint32(track.ID) != idx.videoID {
				continue
			}
			for _, sample := range track.Samples {
				var au h264.AVCC
				if err := au.Unmarshal(sample.Payload); err != nil {
					return nil, err
				}
				sps, pps, _ = h264au.TrackParameterSets(au, sps, pps)
				if !h264.IsRandomAccess(au) {
					continue
				}
				unit := h264.AnnexB{sps, pps}
				for _, nal := range au {
					if h264.NALUType(nal[0]&31) == h264.NALUTypeIDR {
						unit = append(unit, nal)
					}
				}
				return unit.Marshal()
			}
		}
	}
	return nil, fmt.Errorf("no keyframe in video fragment")
}

// encodeJPEGThumbnail scales a YCbCr image to the target width and encodes as JPEG.
// The scaled picture stays in YCbCr all the way into image/jpeg, which encodes
// YCbCr directly; going through RGBA would convert YCbCr to RGB and then back.
func encodeJPEGThumbnail(img *image.YCbCr, targetWidth, quality int) ([]byte, error) {
	srcW := img.Rect.Dx()
	srcH := img.Rect.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, fmt.Errorf("invalid image dimensions: %dx%d", srcW, srcH)
	}

	targetH := targetWidth * srcH / srcW
	if targetH <= 0 {
		targetH = 1
	}

	out := image.NewYCbCr(image.Rect(0, 0, targetWidth, targetH), image.YCbCrSubsampleRatio420)
	scalePlaneNearest(out.Y, out.YStride, img.Y, img.YStride, srcW, srcH, targetWidth, targetH)
	// Match the JPEG encoder's 2x2 chroma subsampling: the old RGBA path
	// converted each target pixel and let the encoder average four values per
	// chroma block. Averaging the same four source chroma samples here keeps
	// that smoothing and avoids losing within-block colour detail.
	outCW, outCH := (targetWidth+1)/2, (targetH+1)/2
	for cy := 0; cy < outCH; cy++ {
		dy0 := cy * 2
		dy1 := min(dy0+1, targetH-1)
		row0 := (dy0 * srcH / targetH / 2) * img.CStride
		row1 := (dy1 * srcH / targetH / 2) * img.CStride
		for cx := 0; cx < outCW; cx++ {
			dx0 := cx * 2
			dx1 := min(dx0+1, targetWidth-1)
			col0 := (dx0 * srcW / targetWidth) / 2
			col1 := (dx1 * srcW / targetWidth) / 2
			cb := int(img.Cb[row0+col0]) + int(img.Cb[row0+col1]) + int(img.Cb[row1+col0]) + int(img.Cb[row1+col1])
			cr := int(img.Cr[row0+col0]) + int(img.Cr[row0+col1]) + int(img.Cr[row1+col0]) + int(img.Cr[row1+col1])
			out.Cb[cy*out.CStride+cx] = byte((cb + 2) >> 2)
			out.Cr[cy*out.CStride+cx] = byte((cr + 2) >> 2)
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: quality}); err != nil {
		return nil, fmt.Errorf("encode JPEG: %w", err)
	}
	return buf.Bytes(), nil
}
