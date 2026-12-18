package aac

import (
	"math"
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
	const aotHE = 5
	for _, tc := range []struct {
		name     string
		aot      uint32
		rate     int
		channels int
		config   mpeg4audio.AudioSpecificConfig
		frame    int
	}{
		{"mono", fdkAOTAACLC, 16000, 1, mpeg4audio.AudioSpecificConfig{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 16000, ChannelConfig: 1}, 1024},
		{"stereo", fdkAOTAACLC, 44100, 2, mpeg4audio.AudioSpecificConfig{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 44100, ChannelConfig: 2}, 1024},
		{"spectral band replication", aotHE, 48000, 1, mpeg4audio.AudioSpecificConfig{
			Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 24000, ChannelConfig: 1,
			ExtensionType: mpeg4audio.ObjectTypeSBR, ExtensionSampleRate: 48000,
		}, 2048},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var enc fdkAACEncoder
			if rc := fdkAacEncOpen(&enc.handle, 0, uint32(tc.channels)); rc != fdkAACEncOK {
				t.Fatalf("aacEncOpen: 0x%x", rc)
			}
			defer enc.Close()
			enc.out = make([]byte, 8192)
			for _, kv := range [][2]uint32{
				{fdkParamAOT, tc.aot}, {fdkParamSampleRate, uint32(tc.rate)},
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

			asc, err := tc.config.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			dec, err := NewDecoder(asc)
			if err != nil {
				t.Fatal(err)
			}
			defer dec.Close()
			var got []int16
			for i, au := range aus {
				out, rate, err := dec.Decode(au)
				if err != nil {
					t.Fatalf("access unit %d: %v", i, err)
				}
				if rate != tc.rate || len(out) != tc.frame {
					t.Fatalf("access unit %d: %d samples at %d Hz, want %d at %d Hz", i, len(out), rate, tc.frame, tc.rate)
				}
				got = append(got, out...)
			}
			got = got[len(got)/2:]
			if l := level(got, tc.rate, 1000); l < 0.4 || l > 0.6 {
				t.Errorf("1 kHz level %.3f, want about 0.49", l)
			}
			if l := level(got, tc.rate, 3000); l > 0.02 {
				t.Errorf("unexpected 3 kHz level %.3f", l)
			}
		})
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
