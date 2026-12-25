package camera

import (
	"bytes"
	"log/slog"
	"net"
	"strings"
	"testing"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &log
}

// The path of a webhook address is usually the only thing that protects it.
func TestDoorbellWebhookFailureKeepsTheAddressOutOfTheLog(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	for _, target := range []string{"http://" + addr + "/api/webhook/hush-hush", "http://user:hush-hush%zz@192.0.2.1/"} {
		log := captureLog(t)
		fireDoorbellWebhook(target, "front", "e", "")
		if text := log.String(); !strings.Contains(text, "doorbell webhook") || strings.Contains(text, "hush-hush") {
			t.Errorf("log: %s", text)
		}
	}
}
