package config

import (
	"strings"
	"testing"
	"time"
)

func zoneConfig(enterDelay string) string {
	cfg := `
cameras:
  - name: front_door
    url: rtsp://192.0.2.10/stream
    zones:
      - name: path
        points: [[0, 0.75], [0.62, 0.75], [0.62, 1], [0, 1]]
        labels: [person]
        track_presence: true
`
	if enterDelay != "" {
		cfg += "        enter_delay: " + enterDelay + "\n"
	}
	return cfg
}

func TestZoneEnterDelay_Parses(t *testing.T) {
	for _, tc := range []struct {
		yaml string
		want *time.Duration
	}{
		{"", nil},
		{"0s", durationPtr(0)},
		{"1500ms", durationPtr(1500 * time.Millisecond)},
		{"1m", durationPtr(time.Minute)},
	} {
		cfg, err := Load(writeConfig(t, zoneConfig(tc.yaml)))
		if err != nil {
			t.Fatalf("enter_delay %q: Load: %v", tc.yaml, err)
		}
		got := cfg.Cameras[0].Zones[0].EnterDelay
		switch {
		case tc.want == nil && got != nil:
			t.Errorf("enter_delay unset: got %v, want nil so the default applies", *got)
		case tc.want != nil && (got == nil || *got != *tc.want):
			t.Errorf("enter_delay %q: got %v, want %v", tc.yaml, got, *tc.want)
		}
	}
}

func TestZoneEnterDelay_RejectsOutOfRange(t *testing.T) {
	for _, value := range []string{"-1s", "61s"} {
		_, err := Load(writeConfig(t, zoneConfig(value)))
		if err == nil || !strings.Contains(err.Error(), "enter_delay") {
			t.Errorf("enter_delay %q: err = %v, want an enter_delay range error", value, err)
		}
	}
}

func durationPtr(d time.Duration) *time.Duration { return &d }
