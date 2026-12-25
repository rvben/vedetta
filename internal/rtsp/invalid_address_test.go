package rtsp

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The address holds the camera's password, and the parser quotes the address
// in its errors.
func TestInvalidAddressKeepsThePasswordOutOfTheLog(t *testing.T) {
	log := captureSlog(t)

	for _, url := range []string{"rtsp://viewer:hunter#two@192.0.2.1:554/s", "rtsp://viewer:hunter%zz@192.0.2.1/s"} {
		source := newSource(url, "", false)
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		source.Connect(ctx)
		cancel()
		if health := source.Health(); health.LastError == "" || strings.Contains(health.LastError, "hunter") {
			t.Errorf("last error of %s: %q", url, health.LastError)
		}
	}
	if text := log.String(); !strings.Contains(text, "RTSP connection error") || strings.Contains(text, "hunter") {
		t.Errorf("log: %s", text)
	}
}
