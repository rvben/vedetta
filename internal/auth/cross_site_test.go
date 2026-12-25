package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rvben/vedetta/internal/config"
)

// A sign-in proxy adds its header to every request of a signed-in browser,
// also to those that another website makes it send.
func TestProxySignInRefusesChangesFromOtherWebsites(t *testing.T) {
	c := New(config.AuthConfig{
		Users: []config.AuthUser{{Username: "admin", PasswordHash: "unused"}},
		Proxy: config.ProxyAuthConfig{Header: "Remote-User"},
	}, config.APIConfig{TrustedProxies: []string{"10.0.0.1/32"}, AllowedOrigins: []string{"https://home.example.com"}}, nil)
	defer c.Close()

	for _, tc := range []struct {
		name    string
		method  string
		headers map[string]string
		want    bool
	}{
		{"own page", "DELETE", map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://cams.example.com"}, true},
		{"own page over plain HTTP", "POST", map[string]string{"Origin": "http://cams.example.com"}, true},
		{"own page, proxy renames the host", "POST", map[string]string{"Origin": "https://public.example.com", "X-Forwarded-Host": "public.example.com"}, true},
		{"allowed website", "POST", map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "https://home.example.com"}, true},
		{"program", "POST", nil, true},
		{"reading", "GET", map[string]string{"Sec-Fetch-Site": "cross-site"}, true},
		{"other website", "POST", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://other.example.net"}, false},
		{"neighbouring website", "POST", map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "https://blog.example.com"}, false},
		{"other website over plain HTTP", "POST", map[string]string{"Origin": "http://other.example.net"}, false},
		{"page without an origin", "POST", map[string]string{"Origin": "null"}, false},
	} {
		req := httptest.NewRequest(tc.method, "http://cams.example.com/api/events", http.NoBody)
		req.RemoteAddr = "10.0.0.1:1234"
		req.Header.Set("Remote-User", "alice")
		for k, v := range tc.headers {
			req.Header.Set(k, v)
		}
		principal, err := c.Authenticate(req)
		if err != nil || principal == nil {
			t.Fatalf("%s: %v, %v", tc.name, principal, err)
		}
		if got := c.RequireCSRF(req, principal); got != tc.want {
			t.Errorf("%s: allowed = %v, want %v", tc.name, got, tc.want)
		}
	}
}
