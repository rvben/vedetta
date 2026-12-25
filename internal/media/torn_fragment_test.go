//go:build darwin || linux

package media

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/pion/rtp"
)

const tornFragmentEnv = "VEDETTA_TORN_FRAGMENT_DIR"

// A write that fails part of the way leaves the file as it was. Where that
// cannot be undone the segment takes no more media, which nobody could read.
func TestSegmentWriter_FailedWriteLeavesNoTrace(t *testing.T) {
	full := errors.New("no space left on device")
	sw := newTestVideoWriter(t, "torn.mp4")
	for i := range 3 {
		if err := sw.WriteVideo(h264TestPacket(uint16(i), uint32(i*9000), idrSlice)); err != nil {
			t.Fatal(err)
		}
	}
	before, err := os.ReadFile(sw.path)
	if err != nil || len(before) == 0 {
		t.Fatalf("%d bytes on disk, %v", len(before), err)
	}
	torn := func() error {
		if _, err := sw.f.Write([]byte("half a fragment")); err != nil {
			t.Fatal(err)
		}
		return full
	}
	if err := sw.appendWhole(torn); !errors.Is(err, full) {
		t.Fatalf("got %v, want the write error", err)
	}
	if after, err := os.ReadFile(sw.path); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the file went from %d to %d bytes (%v)", len(before), len(after), err)
	}
	if err := sw.WriteVideo(h264TestPacket(3, 27000, idrSlice)); err != nil {
		t.Errorf("the segment takes no media after an undone write: %v", err)
	}

	closed := func() error {
		err := torn()
		sw.f.Close()
		return err
	}
	if err := sw.appendWhole(closed); !errors.Is(err, full) || !errors.Is(err, os.ErrClosed) {
		t.Errorf("got %v, want the write error and why it was not undone", err)
	}
	if err := sw.WriteVideo(h264TestPacket(4, 36000, idrSlice)); !errors.Is(err, full) {
		t.Errorf("the segment takes media after a partial fragment: %v", err)
	}
}

// A write that stops part of the way, as on a disk that fills up, must not
// make the media recorded after it unreadable. The file size limit produces
// that short write on a real file. It covers the whole process, so the check
// runs in a child.
func TestSegmentWriter_ShortWriteKeepsLaterMediaReadable(t *testing.T) {
	if dir := os.Getenv(tornFragmentEnv); dir != "" {
		recordAcrossShortWrite(t, dir)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), tornFragmentEnv+"="+t.TempDir())
	if out, err := cmd.CombinedOutput(); err != nil || !bytes.Contains(out, []byte("--- PASS")) {
		t.Fatalf("%v\n%s", err, out)
	}
}

func recordAcrossShortWrite(t *testing.T, dir string) {
	signal.Ignore(syscall.SIGXFSZ)
	path := filepath.Join(dir, "segment.mp4")
	track := reliabilityVideoTrack()
	sw, err := NewSegmentWriter(path, track, nil)
	if err != nil {
		t.Fatal(err)
	}
	const frame = 3000
	ts := uint32(0)
	gop := func() (failed error) {
		for i := range 30 {
			nal := byte(0x41)
			if i == 0 {
				nal = 0x65
			}
			ts += frame
			err := sw.WriteVideo(&rtp.Packet{
				Header:  rtp.Header{PayloadType: 96, Marker: true, SequenceNumber: uint16(ts / frame), Timestamp: ts},
				Payload: append([]byte{nal, 0x88, 0x84}, bytes.Repeat([]byte{0x55}, 200)...),
			})
			if err != nil {
				failed = err
			}
		}
		return failed
	}
	for range 3 {
		if err := gop(); err != nil {
			t.Fatal(err)
		}
	}

	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	full := limit
	full.Cur = uint64(info.Size()) + 1500
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &full); err != nil {
		t.Fatal(err)
	}
	failed := gop()
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	if failed == nil {
		t.Fatal("the short write was not reported")
	}

	for range 3 {
		if err := gop(); err != nil {
			t.Fatalf("write after recovery: %v", err)
		}
	}
	want, err := sw.Close()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if info, err = file.Stat(); err != nil {
		t.Fatal(err)
	}
	got, err := RecordedVideoDuration(file, info.Size())
	if err != nil {
		t.Fatal(err)
	}
	if got < want-100*time.Millisecond {
		t.Fatalf("%v of the %v recorded can be read back", got, want)
	}
}
