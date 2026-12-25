package proxy

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxPools = 256
	slotWait = 10 * time.Second
)

type poolKey struct {
	profile string
	config  Config
	proxied bool
}

type requestSlots struct {
	ch        chan struct{}
	poolCount int
}

func (s *requestSlots) wait(ctx context.Context) error {
	if s == nil {
		return nil
	}
	timer := time.NewTimer(slotWait)
	defer timer.Stop()
	select {
	case s.ch <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ErrProxyBusy
	}
}

type pool struct {
	transport *http.Transport
	slots     *requestSlots // nil for unlimited proxies
	lastUsed  time.Time
	active    int
}

// Dispatcher owns provider-facing HTTP pools. It is safe for concurrent use.
type Dispatcher struct {
	mu    sync.Mutex
	pools map[poolKey]*pool
	slots map[Config]*requestSlots
	roots *tls.Config
}

func NewDispatcher() *Dispatcher { return newDispatcher(nil) }

// A trust configuration is used by tests with local, self-signed fixtures.
// The production constructor always uses the operating system trust roots.
func newDispatcher(roots *tls.Config) *Dispatcher {
	return &Dispatcher{pools: make(map[poolKey]*pool), slots: make(map[Config]*requestSlots), roots: roots}
}

// Available is an advisory capacity check for dynamic route selection.
// RoundTrip still acquires the real slot against the selected route.
func (d *Dispatcher) Available(route Route) bool {
	if d == nil || route.ProfileID == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pools == nil {
		return false
	}
	if route.Proxy == nil {
		p := d.pools[poolKey{profile: route.ProfileID}]
		return p == nil || len(p.slots.ch) < cap(p.slots.ch)
	}
	if Validate(*route.Proxy) != nil {
		return false
	}
	slots := d.slots[*route.Proxy]
	return slots == nil || len(slots.ch) < cap(slots.ch)
}

// RoundTrip never follows a redirect or retries on a different route.
func (d *Dispatcher) RoundTrip(req *http.Request, route Route) (*http.Response, error) {
	if req == nil || req.URL == nil || req.URL.Scheme != "https" || req.URL.Opaque != "" ||
		req.URL.User != nil || req.URL.Host == "" || route.ProfileID == "" || d == nil {
		closeRequest(req)
		return nil, ErrInvalidRoute
	}
	if err := req.Context().Err(); err != nil {
		closeRequest(req)
		return nil, err
	}
	key := poolKey{profile: route.ProfileID}
	if route.Proxy != nil {
		key.config, key.proxied = *route.Proxy, true
	}
	active, err := d.acquire(key)
	if err != nil {
		closeRequest(req)
		return nil, err
	}
	if err := active.slots.wait(req.Context()); err != nil {
		d.release(active, false)
		closeRequest(req)
		return nil, err
	}
	// A new request can fail before a connection is ready. Once the transport
	// hands it a connection, the caller cannot infer whether it was delivered.
	var ready atomic.Bool
	ctx := httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(conn httptrace.GotConnInfo) {
			ready.Store(true)
			if key.proxied && !conn.Reused {
				_ = conn.Conn.SetDeadline(time.Time{})
			}
		},
	})
	outbound := req.Clone(ctx)
	for header := range outbound.Header {
		if strings.EqualFold(header, "Proxy-Authorization") {
			delete(outbound.Header, header)
		}
	}
	resp, err := active.transport.RoundTrip(outbound)
	if err != nil {
		d.release(active, true)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if key.proxied && !ready.Load() {
			if ConnectionLost(err) {
				return nil, ErrProxyNetwork
			}
			return nil, ErrProxyUnavailable
		}
		return nil, ErrUpstreamUnavailable
	}
	resp.Body = &leasedBody{ReadCloser: resp.Body, release: func() { d.release(active, true) }}
	return resp, nil
}

func closeRequest(req *http.Request) {
	if req != nil && req.Body != nil {
		_ = req.Body.Close()
	}
}

func (d *Dispatcher) acquire(key poolKey) (*pool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pools == nil {
		return nil, ErrInvalidRoute
	}
	if active := d.pools[key]; active != nil {
		active.active++
		return active, nil
	}
	var ep endpoint
	if key.proxied {
		var err error
		ep, err = parseEndpoint(key.config)
		if err != nil {
			return nil, err
		}
	}
	if len(d.pools) >= maxPools && !d.evict() {
		return nil, ErrProxyBusy
	}
	var slots *requestSlots
	if !key.proxied {
		slots = &requestSlots{ch: make(chan struct{}, directConcurrent)}
	} else if key.config.MaxConcurrent > 0 {
		slots = d.slots[key.config]
		if slots == nil {
			slots = &requestSlots{ch: make(chan struct{}, key.config.MaxConcurrent)}
			d.slots[key.config] = slots
		}
		slots.poolCount++
	}
	active := &pool{
		transport: newTransport(ep, d.roots),
		slots:     slots,
		lastUsed:  time.Now(),
		active:    1,
	}
	d.pools[key] = active
	return active, nil
}

// Evict only pools without active and waiting requests. Evicting a busy
// profile would allow a second pool to bypass the shared request limit.
func (d *Dispatcher) evict() bool {
	var oldest *pool
	var key poolKey
	for candidate, entry := range d.pools {
		if entry.active == 0 && (oldest == nil || entry.lastUsed.Before(oldest.lastUsed)) {
			key, oldest = candidate, entry
		}
	}
	if oldest == nil {
		return false
	}
	oldest.transport.CloseIdleConnections()
	delete(d.pools, key)
	if key.proxied && oldest.slots != nil {
		oldest.slots.poolCount--
		if oldest.slots.poolCount == 0 {
			delete(d.slots, key.config)
		}
	}
	return true
}

func (d *Dispatcher) release(p *pool, holdsSlot bool) {
	if holdsSlot && p.slots != nil {
		<-p.slots.ch
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	p.active--
	p.lastUsed = time.Now()
}

func (d *Dispatcher) CloseIdleConnections() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, p := range d.pools {
		p.transport.CloseIdleConnections()
	}
}

type leasedBody struct {
	io.ReadCloser
	once    sync.Once
	release func()
}

func (b *leasedBody) Read(dst []byte) (int, error) {
	n, err := b.ReadCloser.Read(dst)
	if err != nil {
		b.once.Do(b.release)
	}
	return n, err
}

func (b *leasedBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(b.release)
	return err
}
