// Package httpx provides JSON response helpers and CSRF/Origin guards for workbench HTTP endpoints.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
)

var ErrNotFound = errors.New("not_found")

func WriteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func WriteErr(w http.ResponseWriter, code int, err error) {
	if errors.Is(err, ErrNotFound) {
		code = http.StatusNotFound
	}
	WriteJSON(w, code, map[string]string{"error": err.Error()})
}

func CheckSameOrigin(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	oHost, oPort := splitHostPortDefault(u.Host, u.Scheme)
	rHost, rPort := splitHostPortDefault(r.Host, "http")
	return oPort == rPort && IsLoopbackHost(oHost) && IsLoopbackHost(rHost)
}

func splitHostPortDefault(hostport, scheme string) (string, string) {
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		return h, p
	}
	if strings.EqualFold(scheme, "https") || strings.EqualFold(scheme, "wss") {
		return hostport, "443"
	}
	return hostport, "80"
}

func IsLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	return ip != nil && ip.IsLoopback()
}

type viaTokenKey struct{}

func MarkViaToken(ctx context.Context) context.Context {
	return context.WithValue(ctx, viaTokenKey{}, true)
}

func ViaToken(r *http.Request) bool {
	v, _ := r.Context().Value(viaTokenKey{}).(bool)
	return v
}
