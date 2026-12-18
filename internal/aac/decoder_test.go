package aac

import (
	"encoding/binary"
	"math"
	"os"
	"testing"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
)

// level measures how much of pcm is a tone at freq: 1 for a pure full-scale
// sine, 0 when the tone is absent.
func level(pcm []int16, rate int, freq float64) float64 {
	var re, im float64
	for i, s := range pcm {
		w := 2 * math.Pi * freq * float64(i) / float64(rate)
		re += float64(s) * math.Cos(w)
		im += float64(s) * math.Sin(w)
	}
	return 2 * math.Hypot(re, im) / float64(len(pcm)) / 32767
}

func TestDecoderReturnsMonoAudio(t *testing.T) {
	ensureFDKForTest(t)
	for _, tc := range []struct {
		name     string
		rate     int
		channels int
		config   mpeg4audio.AudioSpecificConfig
	}{
		{"mono", 16000, 1, mpeg4audio.AudioSpecificConfig{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 16000, ChannelConfig: 1}},
		{"stereo", 44100, 2, mpeg4audio.AudioSpecificConfig{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 44100, ChannelConfig: 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var enc fdkAACEncoder
			if rc := fdkAacEncOpen(&enc.handle, 0, uint32(tc.channels)); rc != fdkAACEncOK {
				t.Fatalf("aacEncOpen: 0x%x", rc)
			}
			defer enc.Close()
			enc.out = make([]byte, 8192)
			for _, kv := range [][2]uint32{
				{fdkParamAOT, fdkAOTAACLC}, {fdkParamSampleRate, uint32(tc.rate)},
				{fdkParamChannelMode, uint32(tc.channels)}, {fdkParamBitrate, 48000}, {fdkParamTransmux, fdkTTMP4Raw},
			} {
				if rc := fdkAacEncoderSetParam(enc.handle, kv[0], kv[1]); rc != fdkAACEncOK {
					t.Fatalf("set 0x%x: 0x%x", kv[0], rc)
				}
			}
			if rc := fdkAacEncEncode(enc.handle, nil, nil, nil, nil); rc != fdkAACEncOK {
				t.Fatalf("apply parameters: 0x%x", rc)
			}
			pcm := make([]int16, tc.rate*tc.channels)
			for i := range pcm {
				pcm[i] = int16(16000 * math.Sin(2*math.Pi*1000*float64(i/tc.channels)/float64(tc.rate)))
			}
			aus, err := enc.Encode(pcm)
			if err != nil {
				t.Fatal(err)
			}

			decodeTone(t, tc.config, aus, map[int]int{tc.rate: 1024})
		})
	}
}

// Distributions such as Ubuntu and Fedora ship a build of the library without
// spectral band replication. It decodes the core of an HE-AAC stream at half
// the rate, which must still be the same sound.
func TestDecoderPlaysHEAACWithEitherLibraryBuild(t *testing.T) {
	ensureFDKForTest(t)
	// One second of a 1 kHz tone at half of full scale, encoded by a full build
	// as mono HE-AAC at 48 kHz. Each access unit follows its 16-bit length.
	data, err := os.ReadFile("testdata/he-aac-1khz.bin")
	if err != nil {
		t.Fatal(err)
	}
	var aus [][]byte
	for len(data) > 0 {
		n := int(binary.BigEndian.Uint16(data))
		aus = append(aus, data[2:2+n])
		data = data[2+n:]
	}
	decodeTone(t, mpeg4audio.AudioSpecificConfig{
		Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 24000, ChannelConfig: 1,
		ExtensionType: mpeg4audio.ObjectTypeSBR, ExtensionSampleRate: 48000,
	}, aus, map[int]int{48000: 2048, 24000: 1024})
}

// decodeTone decodes aus and expects a clean 1 kHz tone at half of full scale.
// frames maps each acceptable output rate to its samples per access unit.
func decodeTone(t *testing.T, config mpeg4audio.AudioSpecificConfig, aus [][]byte, frames map[int]int) {
	t.Helper()
	asc, err := config.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	dec, err := NewDecoder(asc)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	var got []int16
	rate := 0
	for i, au := range aus {
		out, r, err := dec.Decode(au)
		if err != nil {
			t.Fatalf("access unit %d: %v", i, err)
		}
		if len(out) == 0 || len(out) != frames[r] || i > 0 && r != rate {
			t.Fatalf("access unit %d: %d samples at %d Hz, want one of %v", i, len(out), r, frames)
		}
		rate = r
		got = append(got, out...)
	}
	got = got[len(got)/2:]
	if l := level(got, rate, 1000); l < 0.4 || l > 0.6 {
		t.Errorf("1 kHz level %.3f, want about 0.49", l)
	}
	if l := level(got, rate, 3000); l > 0.02 {
		t.Errorf("unexpected 3 kHz level %.3f", l)
	}
}

func TestDecoderSurvivesBadInput(t *testing.T) {
	ensureFDKForTest(t)
	if _, err := NewDecoder(nil); err == nil {
		t.Error("missing configuration must be an error")
	}
	if _, err := NewDecoder([]byte{0xff, 0xff}); err == nil {
		t.Error("invalid configuration must be an error")
	}
	asc, err := mpeg4audio.AudioSpecificConfig{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 16000, ChannelConfig: 1}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	dec, err := NewDecoder(asc)
	if err != nil {
		t.Fatal(err)
	}
	for _, au := range [][]byte{nil, {0xff}, {1, 2, 3, 4, 5, 6, 7, 8}, make([]byte, 100000)} {
		if _, _, err := dec.Decode(au); err == nil {
			t.Errorf("%d bytes of garbage decoded without an error", len(au))
		}
	}
	// Damage must not poison the decoder for the good audio that follows.
	enc, err := New(16000, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	aus, err := enc.Encode(make([]int16, 16000))
	if err != nil {
		t.Fatal(err)
	}
	for i, au := range aus {
		pcm, _, err := dec.Decode(au)
		if err != nil || len(pcm) != 1024 {
			t.Fatalf("access unit %d after damage: %d samples, %v", i, len(pcm), err)
		}
	}
	dec.Close()
	dec.Close()
	if _, _, err := dec.Decode(aus[0]); err == nil {
		t.Error("a closed decoder must refuse input")
	}
}
