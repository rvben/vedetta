package media

import (
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
)

// An unfinished keyframe can still have an older picture in the decoder.
// A delimiter can also turn out to precede a B-picture, which needs the
// preceding decode slots. Neither track can advance past the other yet.
func (sw *SegmentWriter) audioWaitingForVideo() bool {
	if !sw.pendingPicture.slice.mayStartGOP() || sw.audioCommittedThrough != sw.pendingPicture.order {
		return false
	}
	ts, buffered := sw.h264Decoder.BufferedTimestamp()
	return len(sw.pendingVideoSamples) > 0 || (buffered && ts != sw.pendingVideoTimestamp)
}

// Keep overflow on the recording volume. Unlink the private file before
// writing any media so even a crash leaves no orphaned audio.
func (sw *SegmentWriter) openAudioSpill() (*os.File, error) {
	dir := sw.dir
	if dir == nil {
		var err error
		dir, err = os.OpenRoot(filepath.Dir(sw.path))
		if err != nil {
			return nil, err
		}
		defer dir.Close()
	}
	name := ".audio-" + rand.Text()
	f, err := dir.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	if err := dir.Remove(name); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func (sw *SegmentWriter) spillAudio() error {
	if sw.audioSpill == nil {
		f, err := sw.openAudioSpill()
		if err != nil {
			return fmt.Errorf("open pending audio: %w", err)
		}
		sw.audioSpill = f
	}
	return sw.drainDeferredAudio(func(tracks []*fmp4.PartTrack) error {
		part := fmp4.Part{Tracks: tracks}
		if err := writeFragment(sw.audioSpill, &part); err != nil {
			return fmt.Errorf("buffer pending audio: %w", err)
		}
		// Exclude a torn final write from the replay. The corresponding
		// samples remain in memory until the segment can accept them.
		end, err := sw.audioSpill.Seek(0, io.SeekCurrent)
		if err != nil {
			return fmt.Errorf("locate pending audio: %w", err)
		}
		sw.spilledBytes = end
		return nil
	})
}

// The number of video parts before this audio is known only after the
// boundary settles. Assign sequence numbers here, preserving audio times.
func (sw *SegmentWriter) flushAudioSpill() error {
	f, size := sw.audioSpill, sw.spilledBytes
	sw.audioSpill, sw.spilledBytes = nil, 0
	defer func() {
		if err := f.Close(); err != nil {
			sw.failAudio(fmt.Errorf("close pending audio: %w", err))
		}
	}()
	info, err := f.Stat()
	if err != nil {
		sw.failAudio(fmt.Errorf("stat pending audio: %w", err))
		return nil
	}
	parts, _, err := completeRecordingFragments(f, min(size, info.Size()))
	if err != nil {
		sw.failAudio(fmt.Errorf("index pending audio: %w", err))
		return nil
	}
	var copied int64
	for _, part := range parts {
		if err := copyFragmentAdjusted(f, sw.f, part, sw.seqNum, nil); err != nil {
			sw.index = nil
			sw.spillErr = fmt.Errorf("write pending audio: %w", err)
			return sw.spillErr
		}
		if sw.index != nil {
			sw.publishFragment(part)
		}
		sw.seqNum++
		copied = part.mdatOffset + part.mdatSize
	}
	if copied != size {
		sw.failAudio(fmt.Errorf("incomplete pending audio: copied %d of %d bytes", copied, size))
	}
	return nil
}
