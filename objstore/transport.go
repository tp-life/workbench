package objstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Network path to the bucket: through the panel's proxy (proxyd) when it is available, otherwise —
// or when the proxy turns out not to work — directly. Transfers have no overall time limit, since
// a large file on a slow link legitimately takes minutes; they fail only when no connection can be
// made or no data moves for a while.

// ProxyResolver returns the address ("host:port") of a usable HTTP proxy, or an error when there is none.
type ProxyResolver func(ctx context.Context) (string, error)

// SetProxyResolver installs the proxy that clients made by New prefer.
func SetProxyResolver(r ProxyResolver) { sharedTransport.setResolver(r) }

var sharedTransport = newAutoTransport()

type proxyKey struct{}

// autoTransport is an http.RoundTripper that prefers the proxy and falls back to the direct network.
type autoTransport struct {
	direct, proxied *http.Transport

	proxyConnect  time.Duration // to get a connection through the proxy
	directConnect time.Duration
	idle          time.Duration // without any data moving
	uploadIdle    time.Duration // same for uploads: the last buffered megabytes drain unseen
	cacheFor      time.Duration // how long a resolved proxy address is reused
	avoidFor      time.Duration // how long a failed proxy is left alone

	mu         sync.Mutex
	resolver   ProxyResolver
	proxy      *url.URL
	proxyAt    time.Time
	avoidUntil time.Time
}

func newAutoTransport() *autoTransport {
	direct := http.DefaultTransport.(*http.Transport).Clone()
	proxied := direct.Clone()
	proxied.Proxy = func(r *http.Request) (*url.URL, error) {
		pu, _ := r.Context().Value(proxyKey{}).(*url.URL)
		return pu, nil
	}
	return &autoTransport{
		direct: direct, proxied: proxied,
		proxyConnect: 15 * time.Second, directConnect: 30 * time.Second,
		idle: time.Minute, uploadIdle: 2 * time.Minute,
		cacheFor: 30 * time.Second, avoidFor: 2 * time.Minute,
	}
}

func (t *autoTransport) setResolver(r ProxyResolver) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.resolver, t.proxy, t.proxyAt, t.avoidUntil = r, nil, time.Time{}, time.Time{}
}

// currentProxy returns the proxy to try first, nil for none.
func (t *autoTransport) currentProxy(ctx context.Context) *url.URL {
	t.mu.Lock()
	r, now := t.resolver, time.Now()
	if r == nil || now.Before(t.avoidUntil) {
		t.mu.Unlock()
		return nil
	}
	if now.Sub(t.proxyAt) < t.cacheFor {
		defer t.mu.Unlock()
		return t.proxy
	}
	t.mu.Unlock()

	rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var pu *url.URL
	if addr, err := r(rctx); err == nil && strings.TrimSpace(addr) != "" {
		addr = strings.TrimSpace(addr)
		if !strings.Contains(addr, "://") {
			addr = "http://" + addr
		}
		if u, err := url.Parse(addr); err == nil && u.Host != "" {
			pu = u
		}
	}
	if ctx.Err() != nil {
		return pu // the caller gave up: says nothing about the proxy
	}
	t.mu.Lock()
	t.proxy, t.proxyAt = pu, time.Now()
	t.mu.Unlock()
	return pu
}

func (t *autoTransport) avoidProxy() {
	t.mu.Lock()
	t.avoidUntil = time.Now().Add(t.avoidFor)
	t.mu.Unlock()
}

func (t *autoTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		// Closed here, once no attempt needs it any more.
		defer req.Body.Close()
	}
	var pu *url.URL
	if !localHost(req.URL.Hostname()) {
		pu = t.currentProxy(req.Context())
	}
	if pu == nil {
		resp, _, err := t.attempt(t.direct, req, req.Body, t.directConnect)
		return resp, err
	}
	preq := req.WithContext(context.WithValue(req.Context(), proxyKey{}, pu))
	resp, connected, perr := t.attempt(t.proxied, preq, req.Body, t.proxyConnect)
	if perr == nil {
		return resp, nil
	}
	if cerr := req.Context().Err(); cerr != nil {
		// Out of time while still waiting for the proxy: go direct next time.
		if !connected && errors.Is(cerr, context.DeadlineExceeded) {
			t.avoidProxy()
		}
		return nil, perr
	}
	t.avoidProxy()
	// Starting or completing a multipart upload is not repeatable once it may have been received.
	if connected && req.Method == http.MethodPost {
		return nil, perr
	}
	body := req.Body
	if body != nil && body != http.NoBody {
		if req.GetBody == nil {
			return nil, perr
		}
		var err error
		if body, err = req.GetBody(); err != nil {
			return nil, perr
		}
		defer body.Close()
	}
	resp, _, err := t.attempt(t.direct, req, body, t.directConnect)
	if err != nil {
		return nil, fmt.Errorf("%w（经代理也失败: %v）", err, perr)
	}
	return resp, nil
}

// attempt sends req once, giving up when it cannot connect in time or when data stops moving.
// connected reports whether a connection to the storage was made.
func (t *autoTransport) attempt(rt *http.Transport, req *http.Request, body io.ReadCloser, connect time.Duration) (_ *http.Response, connected bool, _ error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	idle := t.idle
	if body != nil && body != http.NoBody {
		idle = t.uploadIdle
	}
	// done: the response has arrived. The server may answer before the upload was read to its end,
	// and those late reads must not bring the timer back.
	var got, done atomic.Bool
	timer := time.AfterFunc(connect, func() {
		if done.Load() {
			return
		}
		if got.Load() {
			cancel(fmt.Errorf("传输中断：超过 %s 没有数据", idle))
		} else {
			cancel(fmt.Errorf("%s 内没有连接上", connect))
		}
	})
	r := req.Clone(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) {
		got.Store(true)
		timer.Reset(idle)
	}}))
	r.GetBody = nil // the transport must not restart the body behind our back
	if body != nil && body != http.NoBody {
		r.Body = &activeBody{r: body, touch: func() { timer.Reset(idle) }}
	} else {
		r.Body = nil
	}
	resp, err := rt.RoundTrip(r)
	done.Store(true)
	timer.Stop()
	if err != nil {
		if cause := context.Cause(ctx); cause != nil && req.Context().Err() == nil {
			err = cause
		}
		cancel(nil)
		return nil, got.Load(), err
	}
	resp.Body = &idleBody{rc: resp.Body, ctx: ctx, cancel: cancel, idle: t.idle}
	return resp, true, nil
}

// activeBody reports every read of an upload. It leaves closing to RoundTrip, which may still need
// the underlying body for another attempt.
type activeBody struct {
	r     io.Reader
	touch func()
}

func (b *activeBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.touch()
	return n, err
}
func (b *activeBody) Close() error { return nil }

// idleBody fails a download when one read waits too long. Time the consumer takes between reads
// (a paused video) does not count.
type idleBody struct {
	rc     io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	idle   time.Duration
}

func (b *idleBody) Read(p []byte) (int, error) {
	timer := time.AfterFunc(b.idle, func() { b.cancel(fmt.Errorf("传输中断：超过 %s 没有数据", b.idle)) })
	n, err := b.rc.Read(p)
	timer.Stop()
	if err != nil && err != io.EOF {
		if cause := context.Cause(b.ctx); cause != nil {
			err = cause
		}
	}
	return n, err
}

func (b *idleBody) Close() error {
	err := b.rc.Close()
	b.cancel(nil)
	return err
}

var tailnet = netip.MustParsePrefix("100.64.0.0/10")

// localHost reports storage on this machine or the local network (MinIO), which a proxy would not reach.
func localHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || tailnet.Contains(ip)
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".internal")
}
