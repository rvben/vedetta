package media

import (
	"bytes"
	"testing"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4/seekablebuffer"
)

type writeRecorder struct{ writes [][]byte }

func (w *writeRecorder) Write(p []byte) (int, error) {
	w.writes = append(w.writes, bytes.Clone(p))
	return len(p), nil
}

func TestWriteFragmentIssuesOneWrite(t *testing.T) {
	var video, audio []*fmp4.Sample
	for i := range 30 {
		video = append(video, &fmp4.Sample{
			Duration: 6000, PTSOffset: int32(i % 3), IsNonSyncSample: i > 0,
			Payload: bytes.Repeat([]byte{byte(i)}, 500+i),
		})
		audio = append(audio, &fmp4.Sample{Duration: 1024, Payload: bytes.Repeat([]byte{0xa0}, 100+i)})
	}
	part := &fmp4.Part{SequenceNumber: 7, Tracks: []*fmp4.PartTrack{
		{ID: 1, BaseTime: 90000, Samples: video},
		{ID: 2, BaseTime: 16000, Samples: audio},
	}}

	var want seekablebuffer.Buffer
	if err := part.Marshal(&want); err != nil {
		t.Fatal(err)
	}
	var got writeRecorder
	if err := writeFragment(&got, part); err != nil {
		t.Fatal(err)
	}
	if len(got.writes) != 1 {
		t.Fatalf("fragment took %d writes, want 1", len(got.writes))
	}
	if !bytes.Equal(got.writes[0], want.Bytes()) {
		t.Error("fragment differs from the one Part.Marshal produces")
	}
}
