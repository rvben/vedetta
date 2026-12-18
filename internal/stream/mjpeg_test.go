package stream

import (
	"bufio"
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func makeTestImage() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{R: 128, G: 64, B: 32, A: 255})
		}
	}
	return img
}

func newTestServer(t *testing.T, handler http.Handler) (ts *httptest.Server) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Skipf("loopback listener unavailable in this environment: %v", r)
		}
	}()
	return httptest.NewServer(handler)
}

func TestMJPEGHandlerProducesValidMultipart(t *testing.T) {
	img := makeTestImage()
	handler := MJPEGHandler(func() *image.RGBA { return img })

	ts := newTestServer(t, handler)
	defer ts.Close()

	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(ts.URL)
	if err != nil {
		t.Fatalf("failed to GET MJPEG stream: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	contentType := resp.Header.Get("Content-Type")
	if !strings.Contains(contentType, "multipart/x-mixed-replace") {
		t.Fatalf("expected multipart content type, got: %s", contentType)
	}
	if !strings.Contains(contentType, mjpegBoundary) {
		t.Fatalf("content type missing boundary, got: %s", contentType)
	}

	scanner := bufio.NewScanner(resp.Body)
	foundJPEGHeader := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.Contains(line, "Content-Type: image/jpeg") {
			foundJPEGHeader = true
			break
		}
	}
	if !foundJPEGHeader {
		t.Fatal("did not find JPEG content type header in MJPEG stream")
	}
}

func TestMJPEGHandlerNilSnapshot(t *testing.T) {
	handler := MJPEGHandler(func() *image.RGBA { return nil })

	ts := newTestServer(t, handler)
	defer ts.Close()

	client := &http.Client{Timeout: 1 * time.Second}
	resp, err := client.Get(ts.URL)
	if err != nil {
		t.Fatalf("failed to GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	contentType := resp.Header.Get("Content-Type")
	if !strings.Contains(contentType, "multipart/x-mixed-replace") {
		t.Fatalf("expected multipart content type, got: %s", contentType)
	}
}

func TestMJPEGHandlerRGB24ProducesValidMultipart(t *testing.T) {
	const w, h = 64, 64
	frameSize := w * h * 3
	rgb24 := make([]byte, frameSize)
	for i := 0; i < w*h; i++ {
		rgb24[i*3+0] = 128
		rgb24[i*3+1] = 64
		rgb24[i*3+2] = 32
	}

	snapshotFn := func(dst []byte) (int, int, bool) {
		copy(dst, rgb24)
		return w, h, true
	}

	handler := MJPEGHandlerRGB24(snapshotFn, frameSize)

	ts := newTestServer(t, handler)
	defer ts.Close()

	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(ts.URL)
	if err != nil {
		t.Fatalf("failed to GET MJPEG stream: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	contentType := resp.Header.Get("Content-Type")
	if !strings.Contains(contentType, "multipart/x-mixed-replace") {
		t.Fatalf("expected multipart content type, got: %s", contentType)
	}
	if !strings.Contains(contentType, mjpegBoundary) {
		t.Fatalf("content type missing boundary, got: %s", contentType)
	}

	scanner := bufio.NewScanner(resp.Body)
	foundJPEGHeader := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.Contains(line, "Content-Type: image/jpeg") {
			foundJPEGHeader = true
			break
		}
	}
	if !foundJPEGHeader {
		t.Fatal("did not find JPEG content type header in RGB24 MJPEG stream")
	}
}

func TestMJPEGHandlerRGB24NoFrame(t *testing.T) {
	snapshotFn := func(dst []byte) (int, int, bool) {
		return 0, 0, false
	}

	handler := MJPEGHandlerRGB24(snapshotFn, 64*64*3)

	ts := newTestServer(t, handler)
	defer ts.Close()

	client := &http.Client{Timeout: 1 * time.Second}
	resp, err := client.Get(ts.URL)
	if err != nil {
		t.Fatalf("failed to GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	contentType := resp.Header.Get("Content-Type")
	if !strings.Contains(contentType, "multipart/x-mixed-replace") {
		t.Fatalf("expected multipart content type, got: %s", contentType)
	}
}

func TestAppendFrameHeader(t *testing.T) {
	header := appendFrameHeader(nil, 12345)
	s := string(header)

	if !strings.Contains(s, "--"+mjpegBoundary) {
		t.Fatalf("header missing boundary: %q", s)
	}
	if !strings.Contains(s, "Content-Type: image/jpeg") {
		t.Fatalf("header missing content type: %q", s)
	}
	if !strings.Contains(s, "Content-Length: 12345") {
		t.Fatalf("header missing content length: %q", s)
	}
}

func TestRGB24ToRGBA(t *testing.T) {
	src := []byte{255, 128, 0, 0, 64, 192}
	dst := make([]byte, 8)
	rgb24ToRGBA(src, dst, 2)

	expected := []byte{255, 128, 0, 255, 0, 64, 192, 255}
	for i, b := range expected {
		if dst[i] != b {
			t.Fatalf("byte %d: got %d, want %d", i, dst[i], b)
		}
	}
}

func BenchmarkRGB24ToRGBA(b *testing.B) {
	const w, h = 640, 360
	src := make([]byte, w*h*3)
	state := uint32(1)
	for i := range src {
		state = state*1664525 + 1013904223
		src[i] = uint8(state >> 24)
	}
	dst := make([]byte, w*h*4)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		rgb24ToRGBA(src, dst, w*h)
	}
}

func BenchmarkMJPEGRGB24Encode(b *testing.B) {
	const w, h = 640, 360
	src := make([]byte, w*h*3)
	state := uint32(1)
	for i := range src {
		state = state*1664525 + 1013904223
		src[i] = uint8(state >> 24)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	opts := &jpeg.Options{Quality: 75}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		rgb24ToRGBA(src, img.Pix, w*h)
		buf.Reset()
		if err := jpeg.Encode(&buf, img, opts); err != nil {
			b.Fatal(err)
		}
	}
}

func TestRGB24ToRGBAWordPath(t *testing.T) {
	for _, n := range []int{4, 5, 8, 9, 17} {
		src := make([]byte, n*3)
		for i := range src {
			src[i] = byte(i*29 + 7)
		}
		dst := make([]byte, n*4)
		rgb24ToRGBA(src, dst, n)
		for i := 0; i < n; i++ {
			o := i * 4
			if dst[o] != src[i*3] || dst[o+1] != src[i*3+1] || dst[o+2] != src[i*3+2] || dst[o+3] != 255 {
				t.Fatalf("n=%d pixel %d: got %v", n, i, dst[o:o+4])
			}
		}
	}
}
