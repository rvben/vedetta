package rtsp

import (
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/pion/rtp"
)

// Consumer receives RTP packets from a Source.
type Consumer interface {
	OnVideoRTP(pkt *rtp.Packet)
	OnAudioRTP(pkt *rtp.Packet)
	OnDisconnect()
}

// TrackInfo describes a media track discovered via SDP.
type TrackInfo struct {
	Codec        string // "H264", "AAC", "PCMA", etc.
	ClockRate    int
	AACRTPRate   int // AAC transport clock, which can differ from the core rate
	IsVideo      bool
	PayloadType  uint8  // RTP payload type from upstream SDP
	SPS, PPS     []byte // H264-specific
	ChannelCount int    // Audio channel count (1=mono, 2=stereo)
	// AACFormat is the AAC stream as the camera described it: how access units
	// are packed into RTP and the codec configuration a decoder needs. Nil for
	// other codecs. Read-only.
	AACFormat *format.MPEG4Audio
}
