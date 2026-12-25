package config

import (
	"errors"
	"net/url"
	"strings"
)

// ErrCredentialsRequired reports that a URL without credentials points at
// another address than the one the stored credentials were entered for.
var ErrCredentialsRequired = errors.New("the new address needs its own credentials")

// StripURLCredentials removes the userinfo (user:password) from a URL so it can
// be displayed in the management UI without leaking the secret, and reports
// whether any credentials were present. The rest of the URL (scheme, host,
// path, query) is preserved verbatim so the stripped value round-trips back
// through MergeURLCredentials. An unparseable URL is returned unchanged with
// hasCredentials=false.
func StripURLCredentials(raw string) (clean string, hasCredentials bool) {
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw, false
	}
	if u.User == nil {
		return raw, false
	}
	hasCredentials = urlHasCredentials(u)
	u.User = nil
	return u.String(), hasCredentials
}

// MergeURLCredentials reconstitutes a URL's credentials for the write-only
// credential model. The UI edits the credential-stripped URL and sends it back
// without userinfo; to keep the stored secret, the old URL's userinfo is
// spliced onto the new URL.
//
// The secret belongs to the address it was entered for. A new URL without
// userinfo that points at another scheme, host or port returns
// ErrCredentialsRequired, so an edit cannot send a password the editor never
// saw to a host of their choice.
//
// If the new URL already carries userinfo the operator is setting new
// credentials, so it is returned unchanged. An empty userinfo ("rtsp://@host")
// states that the address needs no credentials. An empty or unparseable new URL
// is returned as-is.
func MergeURLCredentials(newURL, oldURL string) (string, error) {
	if newURL == "" {
		return newURL, nil
	}
	nu, err := url.Parse(newURL)
	if err != nil {
		return newURL, nil
	}
	if nu.User != nil {
		if urlHasCredentials(nu) {
			return newURL, nil
		}
		nu.User = nil
		return nu.String(), nil
	}
	ou, err := url.Parse(oldURL)
	if err != nil || !urlHasCredentials(ou) {
		return newURL, nil
	}
	if !sameURLAddress(nu, ou) {
		return "", ErrCredentialsRequired
	}
	nu.User = ou.User
	return nu.String(), nil
}

func urlHasCredentials(u *url.URL) bool {
	if u.User == nil {
		return false
	}
	password, _ := u.User.Password()
	return u.User.Username() != "" || password != ""
}

// sameURLAddress reports whether two URLs reach the same service: equal scheme,
// host and port, with a scheme's default port equal to leaving it out.
func sameURLAddress(a, b *url.URL) bool {
	return a.Scheme == b.Scheme &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		urlPort(a) == urlPort(b)
}

func urlPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch u.Scheme {
	case "rtsp":
		return "554"
	case "rtsps":
		return "322"
	}
	return ""
}
