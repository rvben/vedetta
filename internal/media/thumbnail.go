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

	rgba := image.NewRGBA(image.Rect(0, 0, targetWidth, targetH))
	for dy := 0; dy < targetH; dy++ {
		sy := dy * srcH / targetH
		for dx := 0; dx < targetWidth; dx++ {
			sx := dx * srcW / targetWidth

			yi := sy*img.YStride + sx
			ci := (sy/2)*img.CStride + (sx / 2)

			yy := int(img.Y[yi])
			cbb := int(img.Cb[ci]) - 128
			crr := int(img.Cr[ci]) - 128

			r := yy + ((91881*crr + 32768) >> 16)
			g := yy - ((22554*cbb + 46802*crr + 32768) >> 16)
			b := yy + ((116130*cbb + 32768) >> 16)

			if r < 0 {
				r = 0
			} else if r > 255 {
				r = 255
			}
			if g < 0 {
				g = 0
			} else if g > 255 {
				g = 255
			}
			if b < 0 {
				b = 0
			} else if b > 255 {
				b = 255
			}

			off := dy*rgba.Stride + dx*4
			rgba.Pix[off] = byte(r)
			rgba.Pix[off+1] = byte(g)
			rgba.Pix[off+2] = byte(b)
			rgba.Pix[off+3] = 255
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, rgba, &jpeg.Options{Quality: quality}); err != nil {
		return nil, fmt.Errorf("encode JPEG: %w", err)
	}
	return buf.Bytes(), nil
}
