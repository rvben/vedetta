package rtsp

import (
	"context"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// SanitizeURL removes credentials from an RTSP URL for safe logging.
func SanitizeURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "rtsp://***@<invalid>"
	}
	if u.User == nil {
		// Continue to query/fragment redaction even without userinfo.
	} else {
		u.User = nil
	}
	if u.RawQuery != "" {
		q := u.Query()
		changed := false
		for key := range q {
			lower := strings.ToLower(key)
			if strings.Contains(lower, "pass") || strings.Contains(lower, "token") ||
				strings.Contains(lower, "secret") || strings.Contains(lower, "key") ||
				strings.Contains(lower, "sig") {
				q.Set(key, "REDACTED")
				changed = true
			}
		}
		if changed {
			u.RawQuery = q.Encode()
		}
	}
	u.Fragment = ""
	return u.String()
}

// Hub manages one Source per RTSP URL, ensuring a single connection per stream.
type Hub struct {
	// Pace new connections until video arrives or the startup slot expires.
	// A stalled camera cannot hold the next one until its RTSP timeout.
	starts  chan struct{}
	mu      sync.Mutex
	sources map[string]*managedSource
	ctx     context.Context
	cancel  context.CancelFunc

	// reconnectSinks maps an RTSP URL to the per-camera counters that want every
	// reconnect on that URL. Registration is independent of source creation: a
	// Source created later (by recording, snapshot, or detect, whichever opens
	// the stream first) is wired up from this registry, and a Source recreated
	// after Remove re-wires the same sinks, keeping the counters monotonic. One
	// URL can map to several counters because multiple cameras may share it.
	reconnectSinks map[string][]*atomic.Int64

	// transports maps an RTSP URL to its configured lower transport ("udp" or
	// "auto"). Registration is independent of source creation: the Hub shares
	// one Source per URL and any subsystem (recording, streaming, detect) may
	// open it first, so the transport cannot live on the first caller. Whoever
	// creates the Source consults this registry. Empty/"tcp" URLs are absent
	// and fall back to the default transport.
	transports map[string]string

	// onDemand marks URLs whose stream is published only while the camera is
	// awake. Registered from config for the same reason as transports: the Hub
	// shares one Source per URL and any subsystem may open it first, so the
	// policy cannot live on whichever caller happens to win the race.
	onDemand map[string]bool

	// held marks URLs whose cameras are switched off. A Source for one exists
	// so subsystems can attach to it, but it is not dialed until Release, so
	// no viewer can turn a camera back on by opening its stream.
	held map[string]bool
}

type managedSource struct {
	source *Source
	// cancel is nil while the URL is held and the Source is not dialed.
	cancel context.CancelFunc
}

func (ms *managedSource) stop() {
	if ms.cancel != nil {
		ms.cancel()
	}
}

// NewHub creates a new RTSP hub.
func NewHub(ctx context.Context) *Hub {
	ctx, cancel := context.WithCancel(ctx)
	return &Hub{
		starts:         make(chan struct{}, 4),
		sources:        make(map[string]*managedSource),
		reconnectSinks: make(map[string][]*atomic.Int64),
		transports:     make(map[string]string),
		onDemand:       make(map[string]bool),
		held:           make(map[string]bool),
		ctx:            ctx,
		cancel:         cancel,
	}
}

// RegisterOnDemand marks a URL as published only part of the time, so the
// Source created for it later retries on a short constant interval and treats
// absence as normal. Call before any consumer opens the stream.
func (h *Hub) RegisterOnDemand(url string) {
	if url == "" {
		return
	}
	h.mu.Lock()
	h.onDemand[url] = true
	h.mu.Unlock()
}

// RegisterTransport records the lower transport ("udp" or "auto") to use for a
// URL. Call before any consumer opens the stream; the Source created later (by
// whichever subsystem connects first) reads this registry. "tcp" and empty are
// the default and need no registration.
func (h *Hub) RegisterTransport(url, transport string) {
	if transport == "" || transport == "tcp" {
		return
	}
	h.mu.Lock()
	h.transports[url] = transport
	h.mu.Unlock()
}

// GetOrCreate returns the Source for the given URL using the default (TCP)
// transport, creating and connecting it if needed.
func (h *Hub) GetOrCreate(url string) *Source {
	return h.GetOrCreateWithTransport(url, "")
}

// GetOrCreateWithTransport returns the Source for the given URL, creating and
// connecting it with the given lower transport ("tcp", "udp", or "auto"; empty
// defaults to tcp) if it does not already exist. The transport is applied only
// at creation; because the Hub shares one Source per URL, an existing Source
// keeps the transport it was first created with.
func (h *Hub) GetOrCreateWithTransport(url, transport string) *Source {
	h.mu.Lock()
	defer h.mu.Unlock()

	if ms, ok := h.sources[url]; ok {
		return ms.source
	}

	// An explicit transport wins; otherwise fall back to the per-URL registry so
	// a plain GetOrCreate (recorder, stream consumer) still uses the camera's
	// configured transport regardless of which subsystem opens the stream first.
	if transport == "" {
		transport = h.transports[url]
	}

	src := newSource(url, transport, h.onDemand[url])
	for _, sink := range h.reconnectSinks[url] {
		src.AddReconnectSink(sink)
	}

	ms := &managedSource{source: src}
	h.sources[url] = ms
	if !h.held[url] {
		h.dialLocked(ms)
	}

	slog.Info("RTSP hub created source", "url", SanitizeURL(url), "held", h.held[url])
	return src
}

// dialLocked starts connecting ms. h.mu must be held.
func (h *Hub) dialLocked(ms *managedSource) {
	src := ms.source
	srcCtx, srcCancel := context.WithCancel(h.ctx)
	ms.cancel = srcCancel

	go func() {
		// On-demand streams have short publication windows. Never queue
		// them or a reconnect behind a burst of ordinary camera starts.
		if !src.onDemand {
			select {
			case h.starts <- struct{}{}:
				// The first packet and the timer can race. A late picture
				// must never release a different source's slot.
				src.releaseStart = sync.OnceFunc(func() { <-h.starts })
				time.AfterFunc(500*time.Millisecond, src.releaseStart)
			case <-srcCtx.Done():
				return
			}
		}
		src.Connect(srcCtx)
	}()
}

// Hold disconnects url and keeps it disconnected until Release. A Source asked
// for in the meantime is handed out without being dialed.
func (h *Hub) Hold(url string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if url == "" || h.held[url] {
		return
	}
	h.held[url] = true
	h.removeLocked(url)
}

// Release lifts a Hold and connects the Source that was asked for meanwhile.
func (h *Hub) Release(url string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.held[url] {
		return
	}
	delete(h.held, url)
	if ms, ok := h.sources[url]; ok && ms.cancel == nil {
		h.dialLocked(ms)
	}
}

// RegisterReconnectSink records that the given counter wants every reconnect on
// url, and wires it onto the live Source if one already exists. The registration
// outlives individual Sources, so a Source created or recreated later (after
// Remove) picks the sink up automatically. Idempotent per (url, sink) so a
// camera restart cannot double-register.
func (h *Hub) RegisterReconnectSink(url string, sink *atomic.Int64) {
	if url == "" || sink == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, existing := range h.reconnectSinks[url] {
		if existing == sink {
			return
		}
	}
	h.reconnectSinks[url] = append(h.reconnectSinks[url], sink)
	if ms, ok := h.sources[url]; ok {
		ms.source.AddReconnectSink(sink)
	}
}

// Get returns the Source for the given URL, or nil if it doesn't exist.
func (h *Hub) Get(url string) *Source {
	h.mu.Lock()
	defer h.mu.Unlock()

	if ms, ok := h.sources[url]; ok {
		return ms.source
	}
	return nil
}

// Health returns the connection health of the Source for url. The second
// return is false when no Source exists for that URL, which is a different fact
// from a Source that has never connected: nothing has tried yet, so callers
// must not read the zero value as "never connected".
func (h *Hub) Health(url string) (SourceHealth, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if ms, ok := h.sources[url]; ok {
		return ms.source.Health(), true
	}
	return SourceHealth{}, false
}

// Remove disconnects and removes the Source for the given URL.
// If no consumers remain, this frees the RTSP connection slot on the camera.
func (h *Hub) Remove(url string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.removeLocked(url)
}

func (h *Hub) removeLocked(url string) {
	if ms, ok := h.sources[url]; ok {
		ms.stop()
		delete(h.sources, url)
		slog.Info("RTSP hub removed source", "url", SanitizeURL(url))
	}
}

// SetSourceForTest inserts a pre-built Source for url without dialing it, so
// tests can drive consumers against a seeded source instead of a live camera.
// The cancel is a no-op because the test owns the source's lifetime. Test-only.
func (h *Hub) SetSourceForTest(url string, src *Source) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sources[url] = &managedSource{source: src, cancel: func() {}}
}

// Close disconnects all sources and shuts down the hub.
func (h *Hub) Close() {
	h.cancel()

	h.mu.Lock()
	defer h.mu.Unlock()

	for url, ms := range h.sources {
		ms.stop()
		delete(h.sources, url)
	}

	slog.Info("RTSP hub closed")
}
