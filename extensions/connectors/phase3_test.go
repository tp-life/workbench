package connectors

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// wsUpstream serves a manifest (esm or iframe), an echo WebSocket at /api/ws and, for iframe mode,
// a page at / that echoes the forwarding headers it received.
type wsUpstream struct {
	*httptest.Server
	mu      sync.Mutex
	mode    string
	aware   bool
	lastHdr http.Header
}

func newWSUpstream(t *testing.T, mode string, aware bool) *wsUpstream {
	u := &wsUpstream{mode: mode, aware: aware}
	up := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" }}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		u.mu.Lock()
		u.lastHdr = r.Header.Clone()
		mode, aware := u.mode, u.aware
		u.mu.Unlock()
		switch r.URL.Path {
		case DefaultManifestPath:
			ui := map[string]any{"entry": "index.js"}
			if mode == "iframe" {
				ui = map[string]any{"mode": "iframe", "iframe_path": "/app/", "iframe_base_path_aware": aware}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "live-tool", "name": "Live Tool", "version": "1.0.0", "health_path": "/healthz", "api_prefix": "/api",
				"ui": ui, "contributes": map[string]any{"page": map[string]any{"title": "实时"}}, "permissions": []string{},
			})
		case "/healthz":
			_, _ = w.Write([]byte("ok"))
		case "/api/ws", "/ws":
			c, err := up.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer c.Close()
			for {
				mt, msg, err := c.ReadMessage()
				if err != nil {
					return
				}
				_ = c.WriteMessage(mt, append([]byte("echo:"), msg...))
			}
		case "/app/":
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; sandbox allow-same-origin")
			w.Header().Set("Set-Cookie", "sid=1")
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<base href=\"" + r.Header.Get("X-Forwarded-Prefix") + "/app/\">page"))
		case "/app/login":
			http.Redirect(w, r, "/app/", http.StatusFound)
		case "/app/abs":
			http.Redirect(w, r, "http://"+r.Host+"/app/?x=1", http.StatusFound)
		case "/app/away":
			http.Redirect(w, r, "https://example.com/elsewhere", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(u.Close)
	return u
}

func TestManifestIframeMode(t *testing.T) {
	mf, err := ParseManifest([]byte(`{"id":"my-tool","name":"T","version":"1.0.0","ui":{"mode":"iframe","iframe_base_path_aware":true},"permissions":["notify"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if mf.UI.IframePath != "/" || mf.UI.Entry != "" || len(mf.Permissions) != 0 || mf.Contributes.Page == nil || mf.Contributes.Page.Title != "T" {
		t.Fatalf("iframe normalization: %+v page=%+v", mf.UI, mf.Contributes.Page)
	}
	for name, raw := range map[string]string{
		"iframe widgets": `{"id":"my-tool","name":"T","version":"1.0.0","ui":{"mode":"iframe"},"contributes":{"widgets":[{"id":"w","title":"W"}]}}`,
		"bad mode":       `{"id":"my-tool","name":"T","version":"1.0.0","ui":{"mode":"html"}}`,
		"iframe scheme":  `{"id":"my-tool","name":"T","version":"1.0.0","ui":{"mode":"iframe","iframe_path":"//evil/x"}}`,
	} {
		if _, err := ParseManifest([]byte(raw)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func dialWS(t *testing.T, srv *httptest.Server, path, origin string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	hdr := http.Header{}
	if origin != "" {
		hdr.Set("Origin", origin)
	}
	return websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+path, hdr)
}

func echo(t *testing.T, c *websocket.Conn) string {
	t.Helper()
	if err := c.WriteMessage(websocket.TextMessage, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, msg, err := c.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	return string(msg)
}

func TestWebSocketPassthrough(t *testing.T) {
	up := newWSUpstream(t, "esm", false)
	_, h, _ := newTestModule(t)
	create(t, h, up.URL)
	srv := httptest.NewServer(h)
	defer srv.Close()

	// Same-origin browser handshake: tunnelled with the connector's credentials, no browser identity.
	c, resp, err := dialWS(t, srv, "/api/x/live-tool/ws", srv.URL)
	if err != nil {
		t.Fatalf("dial: %v %v", err, resp)
	}
	if got := echo(t, c); got != "echo:hi" {
		t.Fatalf("echo: %q", got)
	}
	c.Close()
	up.mu.Lock()
	if up.lastHdr.Get("Origin") != "" || up.lastHdr.Get("Cookie") != "" {
		t.Fatalf("browser identity leaked upstream: %v", up.lastHdr)
	}
	up.mu.Unlock()

	// Cross-site handshake (WebSocket hijacking) is refused.
	if _, resp, err := dialWS(t, srv, "/api/x/live-tool/ws", "http://evil.example"); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site handshake: %v %v", err, resp)
	}
	// Non-browser clients (no Origin) are fine: they authenticate with the panel token.
	c, _, err = dialWS(t, srv, "/api/x/live-tool/ws", "")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

func TestIframeEmbed(t *testing.T) {
	up := newWSUpstream(t, "iframe", true)
	m, h, _ := newTestModule(t)
	v := create(t, h, up.URL)
	if v["ui_mode"] != "iframe" || v["iframe_embeddable"] != true || v["iframe_path"] != "/app/" {
		t.Fatalf("view: %v", v)
	}
	if pages := m.VisiblePages(); len(pages) != 1 || pages[0] != "connector:live-tool" {
		t.Fatalf("pages: %v", pages)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	rec, out := call(t, h, http.MethodPost, "/api/connectors/dynamic/live-tool/embed", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("embed session: %d %s", rec.Code, rec.Body.String())
	}
	pageURL, prefix := out["url"].(string), out["prefix"].(string)
	if !strings.HasPrefix(pageURL, "/connectors-embed/live-tool/") || pageURL != prefix+"/app/" {
		t.Fatalf("embed url: %v", out)
	}

	// The page: proxied with credentials and the prefix, sandboxed, framable by the panel only.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+pageURL, nil)
	req.Header.Set("Cookie", "dashbord_session=abc")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), prefix+"/app/") {
		t.Fatalf("page: %d %s", resp.StatusCode, body)
	}
	up.mu.Lock()
	if up.lastHdr.Get("Cookie") != "" || up.lastHdr.Get("X-Forwarded-Prefix") != prefix {
		t.Fatalf("upstream headers: %v", up.lastHdr)
	}
	up.mu.Unlock()
	if resp.Header.Get("X-Frame-Options") != "" || resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("response headers: %v", resp.Header)
	}
	csp := strings.Join(resp.Header.Values("Content-Security-Policy"), " | ")
	if !strings.Contains(csp, "default-src 'self'") || strings.Contains(csp, "frame-ancestors 'none'") ||
		strings.Contains(csp, "allow-same-origin") || !strings.Contains(csp, "sandbox allow-scripts") || !strings.Contains(csp, "frame-ancestors 'self'") {
		t.Fatalf("csp: %s", csp)
	}

	// The page's own fetch() is cross-origin (opaque origin): CORS by token, preflight answered.
	if resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("embed CORS: %v", resp.Header)
	}
	rec, _ = call(t, h, http.MethodOptions, prefix+"/api/messages", nil, "Origin", "null", "Access-Control-Request-Method", "POST", "Access-Control-Request-Headers", "content-type")
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Headers") != "content-type" || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("preflight: %d %v", rec.Code, rec.Header())
	}
	if rec, _ := call(t, h, http.MethodOptions, "/connectors-embed/live-tool/wrong/api/messages", nil, "Access-Control-Request-Method", "POST"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("preflight with a wrong token: %d", rec.Code)
	}

	// Redirects back to the upstream stay under the prefix; others are untouched.
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for path, want := range map[string]string{"/app/login": prefix + "/app/", "/app/abs": prefix + "/app/?x=1", "/app/away": "https://example.com/elsewhere"} {
		resp, err := noFollow.Get(srv.URL + prefix + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got := resp.Header.Get("Location"); got != want {
			t.Errorf("%s: Location %q, want %q", path, got, want)
		}
	}

	// WebSocket inside the embed: the sandboxed page sends "Origin: null"; the token authenticates.
	c, resp2, err := dialWS(t, srv, prefix+"/ws", "null")
	if err != nil {
		t.Fatalf("embed ws: %v %v", err, resp2)
	}
	if got := echo(t, c); got != "echo:hi" {
		t.Fatalf("embed echo: %q", got)
	}
	c.Close()

	// A wrong token, or the token on another connector, opens nothing; the API stays closed.
	tok := strings.TrimPrefix(prefix, "/connectors-embed/live-tool/")
	for _, p := range []string{"/connectors-embed/live-tool/wrong/app/", "/connectors-embed/other/" + tok + "/app/"} {
		if rec, _ := call(t, h, http.MethodGet, p, nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}

	// Idle expiry.
	now := time.Now()
	m.embeds.now = func() time.Time { return now.Add(embedIdle + time.Minute) }
	if rec, _ := call(t, h, http.MethodGet, pageURL, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired token: %d", rec.Code)
	}
	m.embeds.now = nil

	// Deleting the connector revokes its embeds.
	_, out = call(t, h, http.MethodPost, "/api/connectors/dynamic/live-tool/embed", nil)
	pageURL = out["url"].(string)
	if rec, _ := call(t, h, http.MethodDelete, "/api/connectors/dynamic/live-tool", nil); rec.Code != http.StatusOK {
		t.Fatalf("delete: %d", rec.Code)
	}
	if rec, _ := call(t, h, http.MethodGet, pageURL, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("token after delete: %d", rec.Code)
	}
}

func TestIframeNotBasePathAware(t *testing.T) {
	up := newWSUpstream(t, "iframe", false)
	_, h, _ := newTestModule(t)
	v := create(t, h, up.URL)
	if v["ui_mode"] != "iframe" || v["iframe_embeddable"] == true {
		t.Fatalf("view: %v", v)
	}
	if rec, _ := call(t, h, http.MethodPost, "/api/connectors/dynamic/live-tool/embed", nil); rec.Code != http.StatusConflict {
		t.Fatalf("embed without base-path awareness: %d", rec.Code)
	}
	// esm connectors have no embed either.
	up2 := newWSUpstream(t, "esm", false)
	_, h2, _ := newTestModule(t)
	create(t, h2, up2.URL)
	if rec, _ := call(t, h2, http.MethodPost, "/api/connectors/dynamic/live-tool/embed", nil); rec.Code != http.StatusConflict {
		t.Fatalf("embed on esm: %d", rec.Code)
	}
}

func TestEmbedLocation(t *testing.T) {
	target, _ := url.Parse("http://127.0.0.1:9090/sub")
	p := "/connectors-embed/x/tok"
	for in, want := range map[string]string{
		"/sub/login":                       p + "/login",
		"/login":                           p + "/login",
		p + "/a":                           p + "/a",
		"http://127.0.0.1:9090/sub/a?b=1":  p + "/a?b=1",
		"http://other:9090/a":              "http://other:9090/a",
		"next":                             "next",
		"//evil.example/a":                 "//evil.example/a",
		"http://127.0.0.1:9090/sub/a#frag": p + "/a#frag",
	} {
		if got := embedLocation(in, target, "/sub", p); got != want {
			t.Errorf("%s → %s, want %s", in, got, want)
		}
	}
}
