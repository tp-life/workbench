package objstore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testNet is a storage server reachable as http://r2.example.com both directly and through a proxy.
type testNet struct {
	tr            *autoTransport
	client        *Client
	direct, proxy atomic.Int32
	handler       atomic.Value // func(w, r, viaProxy)
	proxyAddr     string
}

func newTestNet(t *testing.T) *testNet {
	n := &testNet{}
	n.handler.Store(func(w http.ResponseWriter, r *http.Request, _ bool) { _, _ = io.Copy(io.Discard, r.Body) })
	serve := func(c *atomic.Int32, via bool) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c.Add(1)
			n.handler.Load().(func(http.ResponseWriter, *http.Request, bool))(w, r, via)
		}))
		t.Cleanup(s.Close)
		return s
	}
	origin, proxy := serve(&n.direct, false), serve(&n.proxy, true)
	n.proxyAddr = strings.TrimPrefix(proxy.URL, "http://")
	n.tr = newAutoTransport()
	n.tr.direct.Proxy = nil
	n.tr.direct.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(origin.URL, "http://"))
	}
	n.tr.setResolver(func(context.Context) (string, error) { return n.proxyAddr, nil })
	c, err := New(Config{Endpoint: "http://r2.example.com", Bucket: "b", AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	c.SetHTTPClient(&http.Client{Transport: n.tr})
	n.client = c
	return n
}

func (n *testNet) want(t *testing.T, proxy, direct int32) {
	t.Helper()
	if n.proxy.Load() != proxy || n.direct.Load() != direct {
		t.Fatalf("proxy=%d direct=%d, want %d / %d", n.proxy.Load(), n.direct.Load(), proxy, direct)
	}
}

func TestTransportPrefersProxyThenFallsBack(t *testing.T) {
	ctx := context.Background()
	n := newTestNet(t)
	if err := n.client.PutPrivate(ctx, "a", []byte("x"), ""); err != nil {
		t.Fatal(err)
	}
	n.want(t, 1, 0)

	// No proxy available: the default network.
	n.tr.setResolver(func(context.Context) (string, error) { return "", errors.New("off") })
	if err := n.client.PutPrivate(ctx, "a", []byte("x"), ""); err != nil {
		t.Fatal(err)
	}
	n.want(t, 1, 1)

	// The proxy breaks in the middle of an upload: the whole file is sent again directly, and the
	// proxy is left alone for a while.
	data := bytes.Repeat([]byte("book"), 100_000)
	var got []byte
	n.handler.Store(func(w http.ResponseWriter, r *http.Request, via bool) {
		if via {
			_, _ = io.CopyN(io.Discard, r.Body, 1000)
			panic(http.ErrAbortHandler)
		}
		got, _ = io.ReadAll(r.Body)
	})
	n.tr.setResolver(func(context.Context) (string, error) { return n.proxyAddr, nil })
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for i, put := range []func() error{
		func() error { return n.client.PutPrivate(ctx, "a", data, "") },
		func() error { _, err := n.client.PutStream(ctx, "a", f, int64(len(data)), "", false); return err },
	} {
		n.tr.avoidUntil, got = time.Time{}, nil
		if err := put(); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("upload %d after fallback: %d bytes, %v", i, len(got), err)
		}
	}
	n.want(t, 3, 3)
	if err := n.client.PutPrivate(ctx, "a", data, ""); err != nil {
		t.Fatal(err)
	}
	n.want(t, 3, 4)

	// Creating a multipart upload may have gone through already: not repeated.
	n.tr.avoidUntil = time.Time{}
	if _, err := n.client.CreateMultipartUpload(ctx, "a", "", false); err == nil {
		t.Fatal("want the proxy error")
	}
	n.want(t, 4, 4)
}

func TestTransportProxyThatNeverConnects(t *testing.T) {
	n := newTestNet(t)
	// Accepts connections but never answers CONNECT.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	n.tr.proxyConnect = 100 * time.Millisecond
	r, _ := http.NewRequest(http.MethodGet, "https://r2.example.com/x", nil)
	r = r.WithContext(context.WithValue(r.Context(), proxyKey{}, &url.URL{Scheme: "http", Host: ln.Addr().String()}))
	if _, connected, err := n.tr.attempt(n.tr.proxied, r, nil, n.tr.proxyConnect); err == nil || connected || !strings.Contains(err.Error(), "没有连接上") {
		t.Fatalf("connected=%v err=%v", connected, err)
	}
}

// slowReader delivers one byte at a time with a delay.
type slowReader struct {
	left  int
	delay time.Duration
}

func (s *slowReader) Read(p []byte) (int, error) {
	if s.left == 0 {
		return 0, io.EOF
	}
	time.Sleep(s.delay)
	s.left--
	p[0] = 'x'
	return 1, nil
}

func TestTransportLimitsIdleTimeNotTotalTime(t *testing.T) {
	n := newTestNet(t)
	n.tr.setResolver(nil)
	n.tr.idle, n.tr.uploadIdle = 250*time.Millisecond, 250*time.Millisecond

	// Slow but moving, for longer than the idle limit: fine.
	r, _ := http.NewRequest(http.MethodPut, "http://r2.example.com/x", io.NopCloser(&slowReader{left: 20, delay: 25 * time.Millisecond}))
	start := time.Now()
	resp, err := n.tr.RoundTrip(r)
	if err != nil || time.Since(start) < 400*time.Millisecond {
		t.Fatalf("slow upload: %v after %s", err, time.Since(start))
	}
	_ = resp.Body.Close()

	release := make(chan struct{})
	defer close(release)
	// The storage never answers.
	n.handler.Store(func(_ http.ResponseWriter, r *http.Request, _ bool) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-release
	})
	if err := n.client.PutPrivate(context.Background(), "a", []byte("x"), ""); err == nil || !strings.Contains(err.Error(), "传输中断") {
		t.Fatalf("stalled upload: %v", err)
	}
	// A download stops halfway; a consumer pausing between reads is not a stall.
	n.handler.Store(func(w http.ResponseWriter, _ *http.Request, _ bool) {
		_, _ = io.WriteString(w, "half")
		w.(http.Flusher).Flush()
		<-release
	})
	res, err := n.client.GetStream(context.Background(), "a", "")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	time.Sleep(400 * time.Millisecond)
	b, err := io.ReadAll(res.Body)
	if string(b) != "half" || err == nil || !strings.Contains(err.Error(), "传输中断") {
		t.Fatalf("stalled download: %q %v", b, err)
	}
}

func TestLocalHost(t *testing.T) {
	for h, want := range map[string]bool{
		"127.0.0.1": true, "192.168.1.9": true, "100.100.1.2": true, "::1": true, "localhost": true, "minio": true, "nas.local": true,
		"a.r2.cloudflarestorage.com": false, "8.8.8.8": false,
	} {
		if localHost(h) != want {
			t.Errorf("%s: want %v", h, want)
		}
	}
}
