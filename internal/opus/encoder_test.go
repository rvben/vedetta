package opus

import (
	"errors"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/ebitengine/purego"
)

func requireOpus(t *testing.T) {
	t.Helper()
	if err := ensureLoaded(); err != nil {
		if os.Getenv("VEDETTA_REQUIRE_OPUS") == "1" {
			t.Fatalf("required libopus unavailable: %v", err)
		}
		t.Skip(err)
	}
}

// decodeAll decodes packets to 48 kHz mono with libopus itself.
func decodeAll(t *testing.T, packets [][]byte) []int16 {
	t.Helper()
	var handle uintptr
	for _, path := range append([]string{os.Getenv("OPUS_LIB")}, libPaths()...) {
		if path == "" {
			continue
		}
		if h, err := dlopen(path); err == nil {
			handle = h
			break
		}
	}
	var create func(rate, channels int32, err *int32) uintptr
	var destroy func(uintptr)
	var decode func(h uintptr, data *byte, n int32, pcm *int16, samples, fec int32) int32
	purego.RegisterLibFunc(&create, handle, "opus_decoder_create")
	purego.RegisterLibFunc(&destroy, handle, "opus_decoder_destroy")
	purego.RegisterLibFunc(&decode, handle, "opus_decode")
	var rc int32
	dec := create(48000, 1, &rc)
	if rc != 0 {
		t.Fatalf("opus_decoder_create: %d", rc)
	}
	defer destroy(dec)
	var out []int16
	buf := make([]int16, 5760)
	for _, p := range packets {
		n := decode(dec, &p[0], int32(len(p)), &buf[0], int32(len(buf)), 0)
		if n != 960 {
			t.Fatalf("packet decoded to %d samples, want 20 ms", n)
		}
		out = append(out, buf[:n]...)
	}
	return out
}

func TestEncodePreservesTone(t *testing.T) {
	requireOpus(t)
	for _, rate := range []int{8000, 12000, 16000, 24000, 48000} {
		enc, err := NewEncoder(rate)
		if err != nil {
			t.Fatal(err)
		}
		var packets [][]byte
		frame := make([]int16, rate/FramesPerSecond)
		for n := range 50 {
			for i := range frame {
				frame[i] = int16(16000 * math.Sin(2*math.Pi*1000*float64(n*len(frame)+i)/float64(rate)))
			}
			p, err := enc.Encode(frame)
			if err != nil {
				t.Fatal(err)
			}
			packets = append(packets, p)
		}
		enc.Close()
		enc.Close()
		if _, err := enc.Encode(frame); err == nil {
			t.Error("a closed encoder must refuse input")
		}
		pcm := decodeAll(t, packets)[24000:]
		var re, im float64
		for i, s := range pcm {
			w := 2 * math.Pi * 1000 * float64(i) / 48000
			re += float64(s) * math.Cos(w)
			im += float64(s) * math.Sin(w)
		}
		if level := 2 * math.Hypot(re, im) / float64(len(pcm)); level < 13000 || level > 19000 {
			t.Errorf("%d Hz input: 1 kHz amplitude %.0f, want about 16000", rate, level)
		}
	}
}

func TestEncoderRejectsMisuse(t *testing.T) {
	if _, err := NewEncoder(44100); err == nil {
		t.Error("44.1 kHz is not an Opus rate")
	}
	requireOpus(t)
	enc, err := NewEncoder(48000)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	for _, n := range []int{0, 959, 961} {
		if _, err := enc.Encode(make([]int16, n)); err == nil {
			t.Errorf("a frame of %d samples must be refused", n)
		}
	}
}

func TestMissingLibraryIsAnError(t *testing.T) {
	loadMu.Lock()
	attempt, oldErr, oldOpen, oldPaths := loadAttempt, loadErr, dlopen, libPathsFn
	loadAttempt, loadErr = false, nil
	tried := 0
	dlopen = func(string) (uintptr, error) { tried++; return 0, errors.New("absent") }
	libPathsFn = func() []string { return []string{"nowhere"} }
	loadMu.Unlock()
	t.Setenv("OPUS_LIB", "/custom/libopus")
	t.Cleanup(func() {
		loadMu.Lock()
		defer loadMu.Unlock()
		loadAttempt, loadErr, dlopen, libPathsFn = attempt, oldErr, oldOpen, oldPaths
	})
	for range 2 {
		if _, err := NewEncoder(48000); err == nil || !strings.Contains(err.Error(), "/custom/libopus") {
			t.Fatalf("got %v, want an error naming the paths tried", err)
		}
	}
	if tried != 2 {
		t.Errorf("library opened %d times, want one attempt per path", tried)
	}
}
