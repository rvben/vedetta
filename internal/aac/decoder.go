package aac

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Decoder turns raw AAC access units into mono PCM. Calls must be serialized
// by the owner.
type Decoder interface {
	// Decode consumes one access unit and returns its samples and their rate.
	// The samples are only valid until the next call. An access unit that is
	// damaged can return concealed samples together with an error; callers
	// should use them, because they keep the audio clock intact.
	Decode(au []byte) (pcm []int16, sampleRate int, err error)
	Close()
}

// NewDecoder builds a decoder for the stream described by audioSpecificConfig,
// the MPEG-4 configuration a camera announces in its SDP. Multichannel audio is
// mixed down to mono.
func NewDecoder(audioSpecificConfig []byte) (Decoder, error) {
	return newFDKAACDecoder(audioSpecificConfig)
}

// FDK AAC_DECODER_ERROR codes. Errors in the decode range still produce a
// valid, concealed output frame.
const (
	fdkAACDecOK               = 0x0000
	fdkAACDecNotEnoughBits    = 0x1002
	fdkAACDecDecodeErrorStart = 0x4000
	fdkAACDecDecodeErrorEnd   = 0x4FFF
)

// The largest frame any AAC profile produces is 4096 samples for each of at
// most eight channels.
const fdkDecOutputSamples = 4096 * 8

// fdkStreamInfo mirrors the leading members of CStreamInfo, the only ones read
// here. The library owns the memory.
type fdkStreamInfo struct {
	sampleRate, frameSize, numChannels int32
}

var (
	fdkDecBound bool

	fdkAacDecOpen          func(transport int32, layers uint32) uintptr
	fdkAacDecClose         func(h uintptr)
	fdkAacDecConfigRaw     func(h uintptr, conf *unsafe.Pointer, length *uint32) int32
	fdkAacDecFill          func(h uintptr, buf *unsafe.Pointer, size, valid *uint32) int32
	fdkAacDecDecodeFrame   func(h uintptr, pcm *int16, samples int32, flags uint32) int32
	fdkAacDecGetStreamInfo func(h uintptr) *fdkStreamInfo
)

// ensureFDKDecoder binds the decoder symbols on first use. They are kept apart
// from the encoder's, so an encode-only build of the library keeps encoding.
func ensureFDKDecoder() (err error) {
	if !ensureFDK() {
		return fdkLoadErr
	}
	fdkMu.Lock()
	defer fdkMu.Unlock()
	if fdkDecBound {
		return nil
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("binding libfdk-aac decoder symbols: %v", r)
		}
	}()
	purego.RegisterLibFunc(&fdkAacDecOpen, fdkLib, "aacDecoder_Open")
	purego.RegisterLibFunc(&fdkAacDecClose, fdkLib, "aacDecoder_Close")
	purego.RegisterLibFunc(&fdkAacDecConfigRaw, fdkLib, "aacDecoder_ConfigRaw")
	purego.RegisterLibFunc(&fdkAacDecFill, fdkLib, "aacDecoder_Fill")
	purego.RegisterLibFunc(&fdkAacDecDecodeFrame, fdkLib, "aacDecoder_DecodeFrame")
	purego.RegisterLibFunc(&fdkAacDecGetStreamInfo, fdkLib, "aacDecoder_GetStreamInfo")
	fdkDecBound = true
	return nil
}

type fdkAACDecoder struct {
	handle uintptr
	out    []int16
}

func newFDKAACDecoder(asc []byte) (*fdkAACDecoder, error) {
	if len(asc) == 0 {
		return nil, errors.New("AAC decoder needs an AudioSpecificConfig")
	}
	if err := ensureFDKDecoder(); err != nil {
		return nil, err
	}
	handle := fdkAacDecOpen(fdkTTMP4Raw, 1)
	if handle == 0 {
		return nil, errors.New("aacDecoder_Open failed")
	}
	d := &fdkAACDecoder{handle: handle, out: make([]int16, fdkDecOutputSamples)}

	conf, size := unsafe.Pointer(&asc[0]), uint32(len(asc))
	rc := fdkAacDecConfigRaw(handle, &conf, &size)
	runtime.KeepAlive(asc)
	if rc != fdkAACDecOK {
		d.Close()
		return nil, fmt.Errorf("aacDecoder_ConfigRaw failed: 0x%x", rc)
	}
	return d, nil
}

func (d *fdkAACDecoder) Decode(au []byte) ([]int16, int, error) {
	if d.handle == 0 {
		return nil, 0, errors.New("AAC decoder is closed")
	}
	if len(au) == 0 {
		return nil, 0, errors.New("empty AAC access unit")
	}
	buf, size, left := unsafe.Pointer(&au[0]), uint32(len(au)), uint32(len(au))
	rc := fdkAacDecFill(d.handle, &buf, &size, &left)
	runtime.KeepAlive(au)
	if rc != fdkAACDecOK {
		return nil, 0, fmt.Errorf("aacDecoder_Fill failed: 0x%x", rc)
	}
	if left != 0 {
		return nil, 0, fmt.Errorf("AAC access unit of %d bytes does not fit the decoder", len(au))
	}

	rc = fdkAacDecDecodeFrame(d.handle, &d.out[0], int32(len(d.out)), 0)
	if rc == fdkAACDecNotEnoughBits {
		return nil, 0, errors.New("truncated AAC access unit")
	}
	concealed := rc >= fdkAACDecDecodeErrorStart && rc <= fdkAACDecDecodeErrorEnd
	if rc != fdkAACDecOK && !concealed {
		return nil, 0, fmt.Errorf("aacDecoder_DecodeFrame failed: 0x%x", rc)
	}
	info := fdkAacDecGetStreamInfo(d.handle)
	if info == nil || info.numChannels <= 0 || info.sampleRate <= 0 ||
		info.frameSize <= 0 || int(info.frameSize)*int(info.numChannels) > len(d.out) {
		return nil, 0, errors.New("AAC decoder returned an invalid frame description")
	}
	pcm, rate := mixToMono(d.out, int(info.frameSize), int(info.numChannels)), int(info.sampleRate)
	if concealed {
		return pcm, rate, fmt.Errorf("damaged AAC access unit concealed: 0x%x", rc)
	}
	return pcm, rate, nil
}

// mixToMono averages interleaved channels in place. The library's own downmix
// adds them up, which clips whenever both sides carry the same loud sound.
func mixToMono(pcm []int16, frames, channels int) []int16 {
	if channels > 1 {
		for i := range frames {
			sum := 0
			for _, s := range pcm[i*channels : (i+1)*channels] {
				sum += int(s)
			}
			pcm[i] = int16(sum / channels)
		}
	}
	return pcm[:frames]
}

func (d *fdkAACDecoder) Close() {
	if d.handle != 0 {
		fdkAacDecClose(d.handle)
		d.handle = 0
	}
}
