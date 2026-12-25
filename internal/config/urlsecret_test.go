package config

import (
	"errors"
	"testing"
)

// RTSP URLs embed credentials as userinfo (rtsp://user:pass@host/path).
// StripURLCredentials must remove the userinfo for safe display in the camera
// management UI while reporting whether any credentials were present, so the
// frontend can show a "credentials hidden" indicator without ever receiving
// the secret.
func TestStripURLCredentials(t *testing.T) {
	tests := []struct {
		name     string
		raw      string
		want     string
		wantCred bool
	}{
		{"user and password", "rtsp://admin:s3cret@cam.lan:554/stream1", "rtsp://cam.lan:554/stream1", true},
		{"username only", "rtsp://admin@cam.lan/stream1", "rtsp://cam.lan/stream1", true},
		{"no credentials", "rtsp://cam.lan:554/stream1", "rtsp://cam.lan:554/stream1", false},
		{"empty stays empty", "", "", false},
		{"preserves query and path", "rtsp://u:p@cam.lan/live?channel=1", "rtsp://cam.lan/live?channel=1", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, gotCred := StripURLCredentials(tt.raw)
			if got != tt.want || gotCred != tt.wantCred {
				t.Fatalf("StripURLCredentials(%q) = (%q, %v), want (%q, %v)",
					tt.raw, got, gotCred, tt.want, tt.wantCred)
			}
		})
	}
}

// An unparseable URL must not crash and must report no credentials: the caller
// will surface it to the UI unchanged, never as a leaked secret.
func TestStripURLCredentials_Unparseable(t *testing.T) {
	got, gotCred := StripURLCredentials("://not a url")
	if gotCred {
		t.Fatalf("unparseable URL must report no credentials, got cred=true (%q)", got)
	}
}

// An empty userinfo ("rtsp://@host") names no credentials, so the UI must not
// claim that a secret is stored.
func TestStripURLCredentials_EmptyUserinfo(t *testing.T) {
	got, gotCred := StripURLCredentials("rtsp://@cam.lan/stream1")
	if got != "rtsp://cam.lan/stream1" || gotCred {
		t.Fatalf("StripURLCredentials = (%q, %v), want (%q, false)", got, gotCred, "rtsp://cam.lan/stream1")
	}
}

// MergeURLCredentials backs the write-only credential model: the UI edits the
// stripped URL and sends it back without userinfo. The server splices the
// stored userinfo back onto it only while it still points at the address the
// secret belongs to. A URL for any other address has to bring its own
// credentials, or the hidden secret would be sent to whatever host was typed.
func TestMergeURLCredentials(t *testing.T) {
	const stored = "rtsp://admin:s3cret@cam.lan/stream1"
	tests := []struct {
		name    string
		newURL  string
		oldURL  string
		want    string
		wantErr bool
	}{
		{name: "same url keeps the secret", newURL: "rtsp://cam.lan:554/stream1", oldURL: "rtsp://admin:s3cret@cam.lan:554/stream1", want: "rtsp://admin:s3cret@cam.lan:554/stream1"},
		{name: "new path keeps the secret", newURL: "rtsp://cam.lan/stream2?a=1", oldURL: stored, want: "rtsp://admin:s3cret@cam.lan/stream2?a=1"},
		{name: "host case does not matter", newURL: "RTSP://Cam.LAN/stream1", oldURL: stored, want: "rtsp://admin:s3cret@Cam.LAN/stream1"},
		{name: "rtsp default port written out", newURL: "rtsp://cam.lan:554/stream1", oldURL: stored, want: "rtsp://admin:s3cret@cam.lan:554/stream1"},
		{name: "rtsp default port left out", newURL: "rtsp://cam.lan/stream1", oldURL: "rtsp://admin:s3cret@cam.lan:554/stream1", want: stored},
		{name: "rtsps default port written out", newURL: "rtsps://cam.lan:322/stream1", oldURL: "rtsps://admin:s3cret@cam.lan/stream1", want: "rtsps://admin:s3cret@cam.lan:322/stream1"},
		{name: "same ipv6 host", newURL: "rtsp://[2001:DB8::1]/stream1", oldURL: "rtsp://admin:s3cret@[2001:db8::1]:554/stream1", want: "rtsp://admin:s3cret@[2001:DB8::1]/stream1"},

		{name: "other host", newURL: "rtsp://other.lan/stream1", oldURL: stored, wantErr: true},
		{name: "host that extends the stored one", newURL: "rtsp://cam.lan.example/stream1", oldURL: stored, wantErr: true},
		{name: "other port", newURL: "rtsp://cam.lan:8554/stream1", oldURL: stored, wantErr: true},
		{name: "encrypted to plain on the same port", newURL: "rtsp://cam.lan:7441/stream1", oldURL: "rtsps://admin:s3cret@cam.lan:7441/stream1", wantErr: true},
		{name: "no host at all", newURL: "rtsp:cam.lan/stream1", oldURL: stored, wantErr: true},
		{name: "stored username without password", newURL: "rtsp://other.lan/stream1", oldURL: "rtsp://admin@cam.lan/stream1", wantErr: true},

		{name: "new credentials on the same host", newURL: "rtsp://newuser:newpass@cam.lan/stream1", oldURL: stored, want: "rtsp://newuser:newpass@cam.lan/stream1"},
		{name: "new credentials on another host", newURL: "rtsp://newuser:newpass@other.lan/stream1", oldURL: stored, want: "rtsp://newuser:newpass@other.lan/stream1"},
		{name: "empty userinfo clears the secret on another host", newURL: "rtsp://@other.lan/stream1", oldURL: stored, want: "rtsp://other.lan/stream1"},
		{name: "empty userinfo clears the secret on the same host", newURL: "rtsp://:@cam.lan/stream1", oldURL: stored, want: "rtsp://cam.lan/stream1"},
		{name: "nothing stored: any address is fine", newURL: "rtsp://other.lan/stream1", oldURL: "rtsp://cam.lan/stream1", want: "rtsp://other.lan/stream1"},
		{name: "no stored url", newURL: "rtsp://other.lan/stream1", oldURL: "", want: "rtsp://other.lan/stream1"},
		{name: "empty new url stays empty", newURL: "", oldURL: stored, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := MergeURLCredentials(tt.newURL, tt.oldURL)
			if tt.wantErr {
				if !errors.Is(err, ErrCredentialsRequired) || got != "" {
					t.Fatalf("MergeURLCredentials(%q, %q) = (%q, %v), want ErrCredentialsRequired",
						tt.newURL, tt.oldURL, got, err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("MergeURLCredentials(%q, %q) = (%q, %v), want %q",
					tt.newURL, tt.oldURL, got, err, tt.want)
			}
		})
	}
}
