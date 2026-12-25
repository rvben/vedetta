package camera

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type endless struct{ sent atomic.Int64 }

func (e *endless) Read(p []byte) (int, error) {
	if e.sent.Load() > 64<<20 {
		return 0, io.EOF
	}
	e.sent.Add(int64(len(p)))
	return len(p), nil
}

type endlessTransport struct{ body *endless }

func (tr endlessTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(tr.body)}, nil
}

func TestONVIFAnswerIsBounded(t *testing.T) {
	const endpoint = "http://192.0.2.1/onvif"
	for name, ask := range map[string]func(*http.Client) error{
		"events": func(c *http.Client) error {
			_, err := (&OnvifEventSubscriber{httpClient: c}).soapRequest(t.Context(), endpoint, "", "", "")
			return err
		},
		"move": func(c *http.Client) error {
			_, err := (&PTZClient{httpClient: c, ptzURL: endpoint}).soapRequest("", "")
			return err
		},
		"profiles": func(c *http.Client) error {
			_, err := sendAuthRequest(c, endpoint, "", "", "u", "p", 0, false)
			return err
		},
	} {
		body := &endless{}
		err := ask(&http.Client{Transport: endlessTransport{body}})
		if err == nil || body.sent.Load() > 16<<20 {
			t.Errorf("%s: read %d MB, error %v", name, body.sent.Load()>>20, err)
		}
	}
}

type redirectAll struct{ to *url.URL }

func (tr redirectAll) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = tr.to.Scheme, tr.to.Host
	return http.DefaultTransport.RoundTrip(r)
}

// Some cameras answer a poll at once instead of holding it open.
func TestONVIFPollingIsPaced(t *testing.T) {
	var pulls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "CreatePullPointSubscription") {
			_, _ = io.WriteString(w, `<Envelope><Body><CreatePullPointSubscriptionResponse><SubscriptionReference><Address>http://192.0.2.1/pull</Address></SubscriptionReference></CreatePullPointSubscriptionResponse></Body></Envelope>`)
			return
		}
		if strings.Contains(string(body), "PullMessages") {
			pulls.Add(1)
		}
		_, _ = io.WriteString(w, `<Envelope><Body/></Envelope>`)
	}))
	defer srv.Close()
	to, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	s := &OnvifEventSubscriber{cameraName: "front", host: to.Hostname(), events: make(chan OnvifEvent, 1),
		httpClient: &http.Client{Transport: redirectAll{to}}, pullPointURL: srv.URL}
	ctx, cancel := context.WithTimeout(t.Context(), 1200*time.Millisecond)
	defer cancel()
	_ = s.subscribe(ctx)
	if n := pulls.Load(); n == 0 || n > 4 {
		t.Errorf("%d polls in 1.2 s", n)
	}
}
