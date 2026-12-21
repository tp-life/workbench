package httpx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestWriteJSONAndErr(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, http.StatusCreated, map[string]string{"ok": "yes"})
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"ok":"yes"`) {
		t.Fatalf("WriteJSON = %d %s", rec.Code, rec.Body.String())
	}

	rec2 := httptest.NewRecorder()
	WriteErr(rec2, http.StatusInternalServerError, ErrNotFound)
	if rec2.Code != http.StatusNotFound {
		t.Fatalf("WriteErr(ErrNotFound) code = %d, want 404", rec2.Code)
	}
}

func TestCheckSameOriginAndLoopback(t *testing.T) {
	cases := []struct {
		name      string
		host      string
		origin    string
		fetchSite string
		want      bool
	}{
		{"no origin", "127.0.0.1:9527", "", "", true},
		{"exact match", "example.com:8080", "https://example.com:8080", "same-origin", true},
		{"cross-site header", "127.0.0.1:9527", "http://127.0.0.1:9527", "cross-site", false},
		{"evil origin", "127.0.0.1:9527", "https://evil.example", "", false},
		{"loopback equiv same port", "127.0.0.1:9527", "http://localhost:9527", "", true},
		{"loopback diff port", "127.0.0.1:9527", "http://localhost:5173", "", false},
		{"malformed origin", "127.0.0.1:9527", "://bad", "", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/api/test", nil)
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.fetchSite != "" {
			req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
		}
		if got := CheckSameOrigin(req); got != tc.want {
			t.Errorf("%s: CheckSameOrigin = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestViaTokenContext(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if ViaToken(req) {
		t.Fatal("default request should not be marked ViaToken")
	}
	req = req.WithContext(MarkViaToken(context.Background()))
	if !ViaToken(req) {
		t.Fatal("marked request must report ViaToken=true")
	}
}

func TestNetguardBlockedIP(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "172.16.5.1", "192.168.1.1", "::1", "fc00::1", "fe80::1"} {
		if !BlockedIP(netip.MustParseAddr(s)) {
			t.Errorf("expected %s to be blocked", s)
		}
	}
	for _, s := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		if BlockedIP(netip.MustParseAddr(s)) {
			t.Errorf("expected public IP %s to be allowed", s)
		}
	}
	ctrl := PublicOnlyControl(nil)
	if err := ctrl("tcp", "127.0.0.1:80", nil); !errors.Is(err, ErrPrivateAddress) {
		t.Fatalf("expected ErrPrivateAddress, got %v", err)
	}
	if err := ctrl("tcp", "1.1.1.1:443", nil); err != nil {
		t.Fatalf("expected public addr allowed, got %v", err)
	}
}
