// Package aac provides the shared native AAC-LC encoder for live playback
// and recording, and the AAC decoder for outputs that cannot carry AAC. Calls
// on an encoder or decoder must be serialized by its owner.
package aac

type Encoder interface {
	// Encode consumes pcm synchronously. The caller can reuse it on return.
	Encode(pcm []int16) ([][]byte, error)
	Close()
}

// RecordingEncoder additionally exposes priming and end-of-stream draining.
type RecordingEncoder interface {
	Encoder
	Delay() int
	Flush() ([][]byte, error)
}

func New(sampleRate, channels int) (RecordingEncoder, error) {
	return newFDKAACEncoder(sampleRate, channels)
}
