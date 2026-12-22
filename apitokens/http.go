package apitokens

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"
)

// Mount registers token management (GET/POST /api-tokens, DELETE /api-tokens/{id}, GET
// /api-tokens/scopes) and GET /token/self on the authenticated /api router. Management routes are
// never in the scoped-route table, so a token can never list, mint or revoke tokens.
func (s *Service) Mount(r chi.Router) {
	r.Get("/api-tokens", s.handleList)
	r.Post("/api-tokens", s.handleCreate)
	r.Delete("/api-tokens/{id}", s.handleDelete)
	r.Get("/api-tokens/scopes", s.handleScopes)
	r.Get("/token/self", s.handleSelf)
}

func (s *Service) handleList(w http.ResponseWriter, _ *http.Request) {
	list, err := s.List()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"tokens": list})
}

func (s *Service) handleScopes(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"scopes": nonNil(s.Scopes()), "extension_scopes": nonNil(s.ExtensionScopes()), "prefix": s.prefix()})
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	t, plain, err := s.Create(in.Name, in.Scopes)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"token": t, "secret": plain})
}

func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.Delete(chi.URLParam(r, "id")); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, ErrNotFound) {
			code = http.StatusNotFound
		}
		httpx.WriteErr(w, code, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleSelf(w http.ResponseWriter, r *http.Request) {
	t := FromContext(r.Context())
	if t == nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("这个接口只接受接入令牌"))
		return
	}
	body := map[string]any{"name": t.Name, "scopes": t.Scopes}
	if s.SelfInfo != nil {
		for k, v := range s.SelfInfo(t) {
			if _, fixed := body[k]; !fixed {
				body[k] = v
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, body)
}

// ---------------------------------------------------------------- request helpers

type ctxKey struct{}

// FromContext returns the token that authorized the request (nil for session requests).
func FromContext(ctx context.Context) *Token {
	t, _ := ctx.Value(ctxKey{}).(*Token)
	return t
}

// FromRequest returns a bearer token carrying this service's prefix ("" otherwise).
func (s *Service) FromRequest(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		if tok := strings.TrimSpace(h[7:]); strings.HasPrefix(tok, s.prefix()) {
			return tok
		}
	}
	return ""
}

// Authorize validates a scoped token for this request against the scoped-route table. It writes the
// error response and returns nil when the request must stop; otherwise the returned request carries
// the token (FromContext) and is marked as token-authenticated (httpx.ViaToken).
func (s *Service) Authorize(w http.ResponseWriter, r *http.Request, tok string) *http.Request {
	scope := s.ScopeForRoute(r.Method, r.URL.Path)
	if scope == "" {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("接入令牌不能访问这个接口"))
		return nil
	}
	if scope == "*" {
		scope = "" // any valid token
	}
	t, err := s.Verify(tok, scope)
	switch {
	case errors.Is(err, ErrScope):
		httpx.WriteErr(w, http.StatusForbidden, ErrScope)
		return nil
	case err != nil:
		httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{"error": "接入令牌无效或已撤销", "token_invalid": true})
		return nil
	}
	return r.WithContext(httpx.MarkViaToken(context.WithValue(r.Context(), ctxKey{}, t)))
}

// IsExtensionOrigin reports whether origin is a browser extension page / service worker.
func IsExtensionOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "chrome-extension", "moz-extension", "safari-web-extension":
		return u.Host != ""
	}
	return false
}

// ExtensionCORS answers browser-extension origins on /api/: it allows the origin without
// credentials, answers preflights, and requires a scoped token (cookies are never relied on). It
// returns true when it handled the request completely (preflight or rejection) and false when the
// caller should continue to the token-authenticated handler. Non-extension requests are untouched
// (handled reports false and no headers are written).
func (s *Service) ExtensionCORS(w http.ResponseWriter, r *http.Request) (handled, extension bool) {
	origin := r.Header.Get("Origin")
	if !IsExtensionOrigin(origin) || !strings.HasPrefix(r.URL.Path, "/api/") {
		return false, false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Vary", "Origin")
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		w.WriteHeader(http.StatusNoContent)
		return true, true
	}
	if s.FromRequest(r) == "" {
		httpx.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "浏览器扩展需要使用接入令牌"})
		return true, true
	}
	return false, true
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}
