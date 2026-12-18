// Package opus binds the Opus encoder (libopus) via purego. The shared library
// is loaded once, on first use, and its absence is an ordinary error so callers
// can carry on without sound.
package opus

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/ebitengine/purego"
)

const (
	opusOK               = 0
	opusApplicationAudio = 2049

	// FramesPerSecond fixes the frame length at 20 ms, the WebRTC default.
	FramesPerSecond = 50

	// The packet size libopus recommends providing room for.
	maxPacketBytes = 4000
)

var (
	loadMu      sync.Mutex
	loadAttempt bool
	loadErr     error

	encoderCreate  func(rate, channels, application int32, err *int32) uintptr
	encoderDestroy func(h uintptr)
	encode         func(h uintptr, pcm *int16, samples int32, out *byte, outSize int32) int32

	// Overridable for tests.
	dlopen = func(path string) (uintptr, error) {
		return purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	}
	libPathsFn = libPaths
)

func libPaths() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{
			"libopus.0.dylib",
			"/opt/homebrew/lib/libopus.0.dylib",
			"/usr/local/lib/libopus.0.dylib",
		}
	case "linux":
		return []string{
			"libopus.so.0",
			"/usr/lib/libopus.so.0",
			"/usr/lib/x86_64-linux-gnu/libopus.so.0",
			"/usr/lib/aarch64-linux-gnu/libopus.so.0",
			"/usr/local/lib/libopus.so.0",
		}
	default:
		return []string{"libopus.so"}
	}
}

// ensureLoaded loads libopus exactly once. Search order: OPUS_LIB env, then the
// platform's system paths.
func ensureLoaded() error {
	loadMu.Lock()
	defer loadMu.Unlock()
	if loadAttempt {
		return loadErr
	}
	loadAttempt = true

	paths := libPathsFn()
	if env := strings.TrimSpace(os.Getenv("OPUS_LIB")); env != "" {
		paths = append([]string{env}, paths...)
	}
	var attempts []string
	for _, path := range paths {
		handle, err := dlopen(path)
		if err == nil {
			err = bind(handle)
		}
		if err == nil {
			slog.Info("libopus loaded", "path", path)
			return nil
		}
		attempts = append(attempts, fmt.Sprintf("%s: %v", path, err))
	}
	loadErr = fmt.Errorf("libopus not found; set OPUS_LIB or install opus (attempts: %s)", strings.Join(attempts, "; "))
	slog.Warn("Opus encoding unavailable", "error", loadErr)
	return loadErr
}

func bind(handle uintptr) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("binding libopus symbols: %v", r)
		}
	}()
	purego.RegisterLibFunc(&encoderCreate, handle, "opus_encoder_create")
	purego.RegisterLibFunc(&encoderDestroy, handle, "opus_encoder_destroy")
	purego.RegisterLibFunc(&encode, handle, "opus_encode")
	return nil
}

// SupportedRate reports whether the encoder accepts PCM at this sample rate.
func SupportedRate(rate int) bool {
	switch rate {
	case 8000, 12000, 16000, 24000, 48000:
		return true
	}
	return false
}

// Encoder encodes mono PCM. Calls must be serialized by the owner.
type Encoder struct {
	handle       uintptr
	frameSamples int
	out          []byte
}

// NewEncoder builds a mono encoder. The bitrate is left to libopus, which
// derives it from the sample rate.
func NewEncoder(sampleRate int) (*Encoder, error) {
	if !SupportedRate(sampleRate) {
		return nil, fmt.Errorf("opus: unsupported sample rate %d", sampleRate)
	}
	if err := ensureLoaded(); err != nil {
		return nil, err
	}
	var rc int32
	handle := encoderCreate(int32(sampleRate), 1, opusApplicationAudio, &rc)
	if rc != opusOK || handle == 0 {
		return nil, fmt.Errorf("opus_encoder_create failed: %d", rc)
	}
	return &Encoder{
		handle:       handle,
		frameSamples: sampleRate / FramesPerSecond,
		out:          make([]byte, maxPacketBytes),
	}, nil
}

// Encode encodes exactly one 20 ms frame. The returned packet belongs to the
// caller.
func (e *Encoder) Encode(pcm []int16) ([]byte, error) {
	if e.handle == 0 {
		return nil, errors.New("opus encoder is closed")
	}
	if len(pcm) != e.frameSamples {
		return nil, fmt.Errorf("opus frame has %d samples, want %d", len(pcm), e.frameSamples)
	}
	n := encode(e.handle, &pcm[0], int32(len(pcm)), &e.out[0], int32(len(e.out)))
	if n <= 0 || int(n) > len(e.out) {
		return nil, fmt.Errorf("opus_encode failed: %d", n)
	}
	return append([]byte(nil), e.out[:n]...), nil
}

// Close releases the native encoder. It is safe to call more than once.
func (e *Encoder) Close() {
	if e.handle != 0 {
		encoderDestroy(e.handle)
		e.handle = 0
	}
}
