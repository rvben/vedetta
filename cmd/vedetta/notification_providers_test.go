package main

import (
	"context"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/config"
	"github.com/rvben/vedetta/internal/notify"
	"github.com/rvben/vedetta/internal/recording"
	"github.com/rvben/vedetta/internal/snapshot"
	"github.com/rvben/vedetta/internal/storage"
)

func TestPushoverWorksWithoutWebPush(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credential")
	if err := os.WriteFile(path, []byte(strings.Repeat("a", 30)), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Notifications.Pushover = config.PushoverConfig{Enabled: true, AppTokenFile: path, UserKeyFile: path}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	provider := setupNotificationProviders(ctx, cfg, nil, os.Open)
	p, ok := provider.(*notify.Pushover)
	if !ok {
		t.Fatalf("Pushover must work without VAPID or browser subscriptions; got %T", provider)
	}
	cancel()
	p.Wait()
}

func TestNoNotificationProvidersIsNil(t *testing.T) {
	if got := setupNotificationProviders(context.Background(), config.Defaults(), nil, os.Open); got != nil {
		t.Fatalf("no providers must be nil, got %T", got)
	}
}

func TestPushoverChecksSnapshotDriveAtDelivery(t *testing.T) {
	attachments := make(chan bool, 1)
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(6 << 20); err != nil {
			t.Error(err)
			return
		}
		defer r.MultipartForm.RemoveAll()
		attachments <- len(r.MultipartForm.File["attachment"]) != 0
		_, _ = w.Write([]byte(`{"status":1}`))
	}))
	defer relay.Close()
	db, err := storage.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	dir := filepath.Join(t.TempDir(), "primary")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Recording.Path = t.TempDir()
	rec := recording.New(cfg.Recording, cfg.Events, nil, db, nil, dir, "", nil)
	path := filepath.Join(t.TempDir(), "credential")
	if err := os.WriteFile(path, []byte(strings.Repeat("a", 30)), 0600); err != nil {
		t.Fatal(err)
	}
	cfg.Notifications.Pushover = config.PushoverConfig{Enabled: true, AppTokenFile: path, UserKeyFile: path, APIURL: relay.URL}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := setupNotificationProviders(ctx, cfg, nil, rec.OpenEventMedia).(*notify.Pushover)
	defer func() { cancel(); p.Wait() }()
	ev := camera.Event{ID: "first", CameraName: "front", Timestamp: time.Now(), Label: "person", SnapshotAvailable: true, SnapshotPath: filepath.Join(dir, "first.jpg")}
	for _, online := range []bool{true, false} {
		if !online {
			if err := os.Rename(dir, dir+".saved"); err != nil {
				t.Fatal(err)
			}
		}
		if err := snapshot.SaveSnapshot(image.NewRGBA(image.Rect(0, 0, 20, 20)), ev.SnapshotPath, 85); err != nil {
			t.Fatal(err)
		}
		p.Enqueue(ev)
		select {
		case attached := <-attachments:
			if attached != online {
				t.Errorf("online=%v: attached=%v", online, attached)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no alert received")
		}
	}
}
