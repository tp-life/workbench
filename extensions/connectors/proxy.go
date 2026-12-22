package connectors

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

const (
	maxProxyBody  = 64 << 20 // buffered (non-streaming) upstream responses
	maxAssetBytes = 32 << 20
)

// strippedRequestHeaders never reach the upstream: the panel session, browser identity and
// forwarding headers (the upstream authenticates the panel through the injected credentials).
var strippedRequestHeaders = []string{"Cookie", "Authorization", "Origin", "Referer", "Forwarded", "X-Real-Ip", "Proxy-Authorization"}

func stripRequest(h http.Header) {
	for _, k := range strippedRequestHeaders {
		h.Del(k)
	}
	for k := range h {
		if strings.HasPrefix(k, "X-Dashbord-") || strings.HasPrefix(k, "X-Forwarded-") {
			h.Del(k)
		}
	}
}

func stripResponse(h http.Header) {
	h.Del("Set-Cookie")
	for k := range h {
		if strings.HasPrefix(k, "Access-Control-") {
			h.Del(k)
		}
	}
}

// activeEntry loads a connector that may serve traffic, writing the error response otherwise.
func (m *Module) activeEntry(w http.ResponseWriter, id string) *entry {
	e, err := m.load(id)
	if errors.Is(err, ErrNotFound) {
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{"error": "外部连接器不存在"})
		return nil
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return nil
	}
	if !m.active(*e) {
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{"error": title(*e) + " 未在本机启用或需要重新确认，请先在「扩展中心」中启用"})
		return nil
	}
	if err := m.precheck(e.effectiveURL()); err != nil {
		httpx.WriteJSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
		return nil
	}
	return e
}

// handleProxy forwards /api/x/{id}/{rest} to <effective_url><api_prefix>/{rest}:
// method, query, body and content type are kept and streamed; browser credentials are stripped
// and the connector's own credentials injected; SSE is flushed per event.
func (m *Module) handleProxy(w http.ResponseWriter, r *http.Request) {
	e := m.activeEntry(w, chi.URLParam(r, "id"))
	if e == nil {
		return
	}
	// WebSocket: the upgrade is tunnelled by the reverse proxy below with the same
	// header stripping and credential injection. The panel session cookie is ambient, so a
	// browser handshake must come from this panel's own origin (cross-site WebSocket hijacking);
	// the global origin guard checks the same, this keeps the proxy safe on its own.
	if isWebSocket(r) && !wsOriginOK(r) {
		httpx.WriteJSON(w, http.StatusForbidden, map[string]any{"error": "WebSocket 来源校验未通过"})
		return
	}
	target, err := url.Parse(e.effectiveURL())
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	rest := chi.URLParam(r, "*")
	if rawRest := strings.SplitN(r.URL.EscapedPath(), "/x/"+e.c.ID+"/", 2); len(rawRest) == 2 {
		rest = rawRest[1] // keep the client's escaping (e.g. %2F inside a segment)
	}
	prefix := ""
	if e.mf != nil {
		prefix = e.mf.APIPrefix
	}
	basePath := strings.TrimRight(target.EscapedPath(), "/") + prefix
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
		},
		Transport:     m.transport(),
		FlushInterval: -1,
		ModifyResponse: func(resp *http.Response) error {
			stripResponse(resp.Header)
			if resp.ContentLength > maxProxyBody && !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") &&
				!strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
				resp.Body.Close()
				return fmt.Errorf("上游响应超过 %d MiB 上限", maxProxyBody>>20)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return // client went away
			}
			httpx.WriteJSON(w, http.StatusBadGateway, map[string]any{"error": translateErr(e.effectiveURL(), err).Error()})
		},
	}
	rp.ServeHTTP(w, r)
}

func isWebSocket(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// wsOriginOK accepts handshakes without Origin (non-browser clients authenticated by token) and
// browser handshakes from the panel's own origin.
func wsOriginOK(r *http.Request) bool {
	if r.Header.Get("Origin") == "" {
		return !strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site")
	}
	return httpx.CheckSameOrigin(r)
}

// handleAsset serves /connectors-ui/{id}/{rev}/{path} from <effective_url><ui.base_path>/{path}.
// Only GET / HEAD, only enabled and trusted connectors, clean relative paths.
func (m *Module) handleAsset(w http.ResponseWriter, r *http.Request) {
	e := m.activeEntry(w, chi.URLParam(r, "id"))
	if e == nil {
		return
	}
	if e.mf == nil {
		http.Error(w, "connector manifest not loaded", http.StatusServiceUnavailable)
		return
	}
	rel := chi.URLParam(r, "*")
	if !plugins.SafeRelPath(rel) || path.Clean(rel) != rel {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	base := strings.TrimRight(e.effectiveURL()+e.mf.UI.BasePath, "/")
	req, err := http.NewRequestWithContext(r.Context(), r.Method, base+"/"+rel, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	authorize(req, e.c)
	resp, err := m.client(0).Do(req)
	if err != nil {
		http.Error(w, translateErr(e.effectiveURL(), err).Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		http.Error(w, fmt.Sprintf("upstream HTTP %d", resp.StatusCode), resp.StatusCode)
		return
	}
	if resp.ContentLength > maxAssetBytes {
		http.Error(w, "asset too large", http.StatusBadGateway)
		return
	}
	ct := resp.Header.Get("Content-Type")
	switch strings.ToLower(path.Ext(rel)) {
	case ".js", ".mjs":
		ct = "application/javascript; charset=utf-8"
	case ".css":
		ct = "text/css; charset=utf-8"
	case ".svg":
		ct = "image/svg+xml"
	case ".json", ".map":
		ct = "application/json; charset=utf-8"
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("X-Content-Type-Options", "nosniff")
	if e.l.DevMode {
		m.noteServed(e.c.ID, rel)
		h.Set("Cache-Control", "no-store")
	} else {
		h.Set("Cache-Control", "private, max-age=3600")
	}
	if resp.ContentLength >= 0 {
		h.Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(w, io.LimitReader(resp.Body, maxAssetBytes))
}
