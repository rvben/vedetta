package auth

import (
	"net/http/httptest"
	"testing"
)

// A proxy that appends to X-Forwarded-For passes on whatever the client put
// in front. Only the part added by trusted proxies says where a request came
// from.
func TestClientIPIgnoresAddressesTheClientClaims(t *testing.T) {
	c := newProxyChecker(t, "", []string{"10.0.0.0/24"})
	for _, tc := range []struct {
		name    string
		headers []string
		want    string
	}{
		{"single hop", []string{"203.0.113.7"}, "203.0.113.7"},
		{"claimed address in front", []string{"198.51.100.1, 203.0.113.7"}, "203.0.113.7"},
		{"second trusted proxy", []string{"198.51.100.1, 203.0.113.7, 10.0.0.9"}, "203.0.113.7"},
		{"repeated header", []string{"198.51.100.1", "203.0.113.7"}, "203.0.113.7"},
		{"claimed trusted address", []string{"10.0.0.50, 203.0.113.7"}, "203.0.113.7"},
		{"client inside the trusted range", []string{"10.0.0.50"}, "10.0.0.50"},
		{"with a port", []string{"198.51.100.1, 203.0.113.7:4711"}, "203.0.113.7"},
		{"IPv6 with a port", []string{"[2001:db8::7]:4711"}, "2001:db8::7"},
		{"IPv6 in brackets", []string{"[2001:db8::7]"}, "2001:db8::7"},
		{"trusted proxy with a port", []string{"203.0.113.7:4711, 10.0.0.9:80"}, "203.0.113.7"},
		{"unreadable hop", []string{"198.51.100.1, unknown"}, "10.0.0.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = "10.0.0.1:4000"
			for _, h := range tc.headers {
				r.Header.Add("X-Forwarded-For", h)
			}
			if got := c.ClientIP(r); got != tc.want {
				t.Fatalf("client IP %q, want %q", got, tc.want)
			}
		})
	}
}

// Changing the claimed address must not give a caller new login attempts.
func TestLoginLimitHoldsAcrossClaimedAddresses(t *testing.T) {
	c := newProxyChecker(t, "", []string{"10.0.0.1/32"})
	for i := range maxFailures {
		r := httptest.NewRequest("POST", "/api/auth/login", nil)
		r.RemoteAddr = "10.0.0.1:4000"
		r.Header.Set("X-Forwarded-For", "198.51.100."+string(rune('0'+i))+", 203.0.113.7")
		c.Check("alice", "wrong", c.ClientIP(r))
	}
	r := httptest.NewRequest("POST", "/api/auth/login", nil)
	r.RemoteAddr = "10.0.0.1:4000"
	r.Header.Set("X-Forwarded-For", "198.51.100.200, 203.0.113.7")
	if ok, _ := c.reserveLoginAttempt(c.ClientIP(r), "alice"); ok {
		t.Fatal("a new claimed address reset the login limit")
	}
}
