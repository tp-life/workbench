package connectors

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"html"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

/*
 * iframe mode. The program's own pages are proxied under
 * /connectors-embed/{id}/{token}/… and shown in a sandboxed iframe without allow-same-origin.
 *
 * Authentication: an opaque-origin document never sends the panel's SameSite=Strict session cookie
 * (and the global origin guard rejects its "Origin: null" requests), so embedded traffic carries
 * its own capability instead: a random token in the path, issued to the signed-in panel by
 * POST /api/connectors/dynamic/{id}/embed. Deviation from the plan's path-scoped
 * "SameSite=None; Secure" cookie: Secure cookies are refused on plain-HTTP LAN addresses, and a
 * path token keeps working there. The token
 *   - opens only this connector's embed path (never /api, never another connector);
 *   - expires after embedIdle without use and embedMax in total, and dies with the process;
 *   - is kept out of Referer headers (Referrer-Policy: no-referrer on every embedded response).
 *
 * Isolation: every embedded response carries "Content-Security-Policy: sandbox …" without
 * allow-same-origin, so the page stays opaque-origin even when opened in a new tab, and cannot
 * reach the panel's API or storage. Upstream cookies are dropped (the program authenticates the
 * panel through the injected connector credentials), and X-Frame-Options / frame-ancestors are
 * removed only here.
 *
 * Sub-path mounting: the program must declare ui.iframe_base_path_aware (relative URLs, or the
 * X-Forwarded-Prefix header sent with every request). HTML is never rewritten; only redirects that
 * point at the upstream itself are moved under the prefix.
 */

const (
	embedIdle        = 4 * time.Hour
	embedMax         = 24 * time.Hour
	maxEmbedSessions = 256
	embedRoot        = "/connectors-embed/"
	// embedSandbox: scripts, forms, popups, downloads and dialogs, never allow-same-origin
	// (same origin + scripts would be full access to the panel).
	embedSandbox = "sandbox allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads allow-modals"
)

type embedSession struct {
	id            string
	created, last time.Time
}

// embedTokens holds the live embed capabilities (memory only).
type embedTokens struct {
	mu  sync.Mutex
	m   map[string]*embedSession
	now func() time.Time
}

func (t *embedTokens) clock() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

func (t *embedTokens) expired(s *embedSession, now time.Time) bool {
	return now.Sub(s.last) > embedIdle || now.Sub(s.created) > embedMax
}

func (t *embedTokens) issue(id string) (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(buf)
	now := t.clock()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[string]*embedSession{}
	}
	var oldest string
	for k, s := range t.m {
		if t.expired(s, now) {
			delete(t.m, k)
		} else if oldest == "" || s.last.Before(t.m[oldest].last) {
			oldest = k
		}
	}
	if len(t.m) >= maxEmbedSessions && oldest != "" {
		delete(t.m, oldest)
	}
	t.m[tok] = &embedSession{id: id, created: now, last: now}
	return tok, nil
}

// check validates a token for connector id and extends its idle window.
func (t *embedTokens) check(id, tok string) bool {
	now := t.clock()
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.m[tok]
	if s == nil || s.id != id {
		return false
	}
	if t.expired(s, now) {
		delete(t.m, tok)
		return false
	}
	s.last = now
	return true
}

// revoke drops every token of connector id (deleted, disabled or re-trusted).
func (t *embedTokens) revoke(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, s := range t.m {
		if s.id == id {
			delete(t.m, k)
		}
	}
}

// IsEmbedPath reports whether an HTTP path belongs to the token-authenticated embed proxy (the
// panel's origin guard skips it: sandboxed pages send "Origin: null").
func IsEmbedPath(p string) bool { return strings.HasPrefix(p, embedRoot) }

// embedPrefix is the URL prefix of one embed session.
func embedPrefix(id, tok string) string { return embedRoot + id + "/" + tok }

// handleEmbedSession issues an embed URL for an enabled, trusted iframe-mode connector.
func (m *Module) handleEmbedSession(w http.ResponseWriter, r *http.Request) {
	e := m.activeEntry(w, chi.URLParam(r, "id"))
	if e == nil {
		return
	}
	if err := embeddable(e); err != nil {
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	tok, err := m.embeds.issue(e.c.ID)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	prefix := embedPrefix(e.c.ID, tok)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"url":          prefix + e.mf.UI.IframePath,
		"prefix":       prefix,
		"idle_seconds": int(embedIdle / time.Second),
	})
}

func embeddable(e *entry) error {
	switch {
	case e.mf == nil:
		return errors.New("还没有读到这个连接器的清单")
	case e.mf.UI.Mode != "iframe":
		return errors.New("这个连接器不是 iframe 模式")
	case !e.mf.UI.IframeBasePathAware:
		return errors.New("这个程序没有声明支持子路径挂载（ui.iframe_base_path_aware），只能直接打开它自己的地址")
	}
	return nil
}

func embedError(w http.ResponseWriter, code int, msg string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">` +
		`<body style="font:14px system-ui,sans-serif;color:#888;display:flex;align-items:center;justify-content:center;min-height:90vh;margin:0;padding:16px;text-align:center">` +
		`<p>` + html.EscapeString(msg) + `</p></body>`))
}

// handleEmbed proxies /connectors-embed/{id}/{token}/{rest} to <effective_url>/{rest}.
func (m *Module) handleEmbed(w http.ResponseWriter, r *http.Request) {
	id, tok := chi.URLParam(r, "id"), chi.URLParam(r, "token")
	if !m.embeds.check(id, tok) {
		embedError(w, http.StatusUnauthorized, "嵌入会话已失效，请在面板里点「重新加载」。")
		return
	}
	e, err := m.load(id)
	if errors.Is(err, ErrNotFound) {
		embedError(w, http.StatusNotFound, "外部连接器不存在。")
		return
	}
	if err != nil {
		embedError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !m.active(*e) {
		embedError(w, http.StatusConflict, title(*e)+" 未在本机启用或需要重新确认。")
		return
	}
	if err := embeddable(e); err != nil {
		embedError(w, http.StatusConflict, err.Error())
		return
	}
	if err := m.precheck(e.effectiveURL()); err != nil {
		embedError(w, http.StatusForbidden, err.Error())
		return
	}
	target, err := url.Parse(e.effectiveURL())
	if err != nil {
		embedError(w, http.StatusBadGateway, err.Error())
		return
	}
	prefix := embedPrefix(id, tok)
	// The sandboxed page has an opaque origin: its own fetch() calls are cross-origin and need
	// CORS. Allowing any origin is safe here because the capability is the path token, not an
	// ambient cookie (whoever holds the token can call these URLs directly anyway).
	if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, PATCH, DELETE")
		if rh := r.Header.Get("Access-Control-Request-Headers"); rh != "" {
			h.Set("Access-Control-Allow-Headers", rh)
		}
		h.Set("Access-Control-Max-Age", "600")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.URL.Path == prefix {
		http.Redirect(w, r, prefix+"/", http.StatusFound)
		return
	}
	rest := chi.URLParam(r, "*")
	if raw := strings.SplitN(r.URL.EscapedPath(), prefix+"/", 2); len(raw) == 2 {
		rest = raw[1]
	}
	if rest == "__dashbord_embed_sdk.js" || rest == "sdk/dashbord-embed-sdk.js" {
		ServeEmbedSDK(w, r)
		return
	}
	basePath := strings.TrimRight(target.EscapedPath(), "/")
	proto := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		proto = "https"
	}
	c := e.c
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			out := pr.Out
			out.URL.Scheme, out.URL.Host = target.Scheme, target.Host
			raw := basePath + "/" + rest
			if p, err := url.PathUnescape(raw); err == nil {
				out.URL.Path, out.URL.RawPath = p, raw
			} else {
				out.URL.Path, out.URL.RawPath = raw, ""
			}
			out.URL.RawQuery = pr.In.URL.RawQuery
			out.Host = target.Host
			stripRequest(out.Header)
			authorize(out, c)
			out.Header.Set("X-Forwarded-Prefix", prefix)
			out.Header.Set("X-Forwarded-Host", pr.In.Host)
			out.Header.Set("X-Forwarded-Proto", proto)
		},
		Transport:     m.transport(),
		FlushInterval: -1,
		ModifyResponse: func(resp *http.Response) error {
			stripResponse(resp.Header)
			if resp.StatusCode == http.StatusSwitchingProtocols {
				return nil
			}
			h := resp.Header
			h.Set("Access-Control-Allow-Origin", "*")
			h.Set("Access-Control-Expose-Headers", "*")
			h.Del("X-Frame-Options")
			filterCSP(h)
			h.Add("Content-Security-Policy", embedSandbox+"; frame-ancestors 'self'")
			h.Set("Referrer-Policy", "no-referrer")
			if loc := h.Get("Location"); loc != "" {
				h.Set("Location", embedLocation(loc, target, basePath, prefix))
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return
			}
			embedError(w, http.StatusBadGateway, translateErr(e.effectiveURL(), err).Error())
		},
	}
	rp.ServeHTTP(w, r)
}

// filterCSP drops the frame-ancestors and sandbox directives of the program's own policy (the
// embed adds its own) and keeps everything else.
func filterCSP(h http.Header) {
	vals := h.Values("Content-Security-Policy")
	if len(vals) == 0 {
		return
	}
	h.Del("Content-Security-Policy")
	for _, v := range vals {
		var keep []string
		for _, d := range strings.Split(v, ";") {
			d = strings.TrimSpace(d)
			name := strings.ToLower(strings.SplitN(d, " ", 2)[0])
			if d == "" || name == "frame-ancestors" || name == "sandbox" {
				continue
			}
			keep = append(keep, d)
		}
		if len(keep) > 0 {
			h.Add("Content-Security-Policy", strings.Join(keep, "; "))
		}
	}
}

// embedLocation moves redirects aimed at the upstream itself (absolute URL, or an absolute path
// without the prefix) under the embed prefix; redirects to other sites are left alone.
func embedLocation(loc string, target *url.URL, basePath, prefix string) string {
	u, err := url.Parse(loc)
	if err != nil {
		return loc
	}
	if u.IsAbs() {
		if !strings.EqualFold(u.Host, target.Host) || u.Scheme != target.Scheme {
			return loc
		}
		u.Scheme, u.Host, u.User = "", "", nil
	} else if u.Host != "" || !strings.HasPrefix(u.Path, "/") {
		return loc // scheme-relative or relative: resolved against the embedded page already
	}
	p := u.EscapedPath()
	if strings.HasPrefix(p, prefix+"/") || p == prefix {
		return u.String()
	}
	if basePath != "" && (p == basePath || strings.HasPrefix(p, basePath+"/")) {
		p = strings.TrimPrefix(p, basePath)
	}
	out := prefix + p
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		out += "#" + u.EscapedFragment()
	}
	return out
}
