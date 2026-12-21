package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/workspace"
)

type memIdemStore struct {
	mu   sync.Mutex
	rows map[string]IdempotentResponse
}

func (m *memIdemStore) GetIdempotentResponse(key string) (*IdempotentResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[key]
	if !ok {
		return nil, nil
	}
	cp := r
	return &cp, nil
}

func (m *memIdemStore) SaveIdempotentResponse(r IdempotentResponse) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]IdempotentResponse{}
	}
	m.rows[r.Key] = r
	return nil
}

func (m *memIdemStore) PurgeIdempotency() (int64, error) { return 0, nil }

type demoMod struct {
	hits int
}

func (d *demoMod) ID() string   { return "demo" }
func (d *demoMod) Close() error { return nil }
func (d *demoMod) Mount(r chi.Router) {
	r.Post("/demo/ping", func(w http.ResponseWriter, _ *http.Request) {
		d.hits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"hits":` + string(rune('0'+d.hits)) + `}`))
	})
}

func newTestServer(t *testing.T, requireAuth bool, mod *demoMod) (*Server, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "core.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	bus := events.New()
	t.Cleanup(bus.Close)
	brk := broker.New(nil, func() bool { return true })
	ws := workspace.New(st, nil, mod)
	srv := New(BrandInfo{
		AppID:         "test-hub",
		AppName:       "TestHub",
		Version:       "1.0.0",
		SessionCookie: "test_hub_session",
		Profile:       "desktop",
		RequireAuth:   requireAuth,
		DataDir:       dir,
	}, st, bus, brk, ws, mod)
	srv.AllowedHosts = []string{"hub.example.test"}
	srv.TrustedProxies = ParseTrustedProxies("10.0.0.1")
	srv.Idempotency = &memIdemStore{}
	return srv, srv.Router()
}

func TestHostAndOriginGuardAndTrustedProxies(t *testing.T) {
	_, h := newTestServer(t, false, &demoMod{})

	// Unknown Host blocked (DNS rebinding guard)
	req := httptest.NewRequest(http.MethodGet, "http://evil.example/api/health", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("evil host status = %d, want 403", rec.Code)
	}

	// Explicitly allowed Host passes
	req2 := httptest.NewRequest(http.MethodGet, "http://hub.example.test/api/health", nil)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("allowed host status = %d, want 200", rec2.Code)
	}

	// Cross-origin POST blocked
	req3 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9527/api/demo/ping", nil)
	req3.Header.Set("Origin", "https://attacker.example")
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST status = %d, want 403", rec3.Code)
	}

	// Trusted proxy ClientIP & IsSecureRequest
	trusted := ParseTrustedProxies("10.0.0.0/24")
	proxied := httptest.NewRequest(http.MethodGet, "/", nil)
	proxied.RemoteAddr = "10.0.0.5:4321"
	proxied.Header.Set("X-Forwarded-For", "203.0.113.9, 10.0.0.2")
	proxied.Header.Set("X-Forwarded-Proto", "https")
	if ip := ClientIP(proxied, trusted); ip != "203.0.113.9" {
		t.Fatalf("ClientIP via trusted proxy = %q", ip)
	}
	if !IsSecureRequest(proxied, trusted) {
		t.Fatal("expected IsSecureRequest=true via trusted proxy")
	}

	untrusted := httptest.NewRequest(http.MethodGet, "/", nil)
	untrusted.RemoteAddr = "198.51.100.7:4321"
	untrusted.Header.Set("X-Forwarded-For", "1.2.3.4")
	untrusted.Header.Set("X-Forwarded-Proto", "https")
	if ip := ClientIP(untrusted, trusted); ip != "198.51.100.7" {
		t.Fatalf("untrusted XFF must be ignored, got %q", ip)
	}
	if IsSecureRequest(untrusted, trusted) {
		t.Fatal("untrusted X-Forwarded-Proto must be ignored")
	}
}

func TestSetupTokenAuthRateLimitAndModuleToggle(t *testing.T) {
	mod := &demoMod{}
	srv, h := newTestServer(t, true, mod)
	tok := srv.PrepareSetup()
	if tok == "" {
		t.Fatal("expected setup token when RequireAuth=true and no password")
	}

	// Unauthenticated /api/host rejected
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/host", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth /api/host = %d, want 401", rec.Code)
	}

	// 5 wrong passwords trigger rate limit (429) on 6th attempt
	for i := 0; i < DefaultLoginMaxFailures; i++ {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/auth/login", strings.NewReader(`{"password":"wrong"}`))
		r.RemoteAddr = "127.0.0.1:12345"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("wrong attempt %d = %d, want 401", i, w.Code)
		}
	}
	rLocked := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/auth/login", strings.NewReader(`{"password":"`+tok+`"}`))
	rLocked.RemoteAddr = "127.0.0.1:12345"
	wLocked := httptest.NewRecorder()
	h.ServeHTTP(wLocked, rLocked)
	if wLocked.Code != http.StatusTooManyRequests {
		t.Fatalf("locked IP status = %d, want 429", wLocked.Code)
	}

	// Fresh IP logs in with one-time setup token
	rOK := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/auth/login", strings.NewReader(`{"password":"`+tok+`"}`))
	rOK.RemoteAddr = "127.0.0.2:12345"
	wOK := httptest.NewRecorder()
	h.ServeHTTP(wOK, rOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("setup login = %d %s", wOK.Code, wOK.Body.String())
	}
	cookies := wOK.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != "test_hub_session" {
		t.Fatalf("expected session cookie, got %+v", cookies)
	}
	cookie := cookies[0]

	// Authenticated Idempotency-Key replay
	doPing := func(key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/demo/ping", nil)
		req.AddCookie(cookie)
		req.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	w1 := doPing("idem-key-12345")
	w2 := doPing("idem-key-12345")
	if w1.Code != 200 || w2.Code != 200 || w2.Header().Get("Idempotent-Replayed") != "true" || mod.hits != 1 {
		t.Fatalf("idempotency failed: w1=%d w2=%d replayed=%q hits=%d", w1.Code, w2.Code, w2.Header().Get("Idempotent-Replayed"), mod.hits)
	}

	// Toggle module off -> 409 Conflict
	toggleBody, _ := json.Marshal(map[string]bool{"enabled": false})
	reqTog := httptest.NewRequest(http.MethodPut, "http://127.0.0.1/api/modules/demo/toggle", bytes.NewReader(toggleBody))
	reqTog.AddCookie(cookie)
	wTog := httptest.NewRecorder()
	h.ServeHTTP(wTog, reqTog)
	if wTog.Code != http.StatusOK {
		t.Fatalf("toggle status = %d", wTog.Code)
	}
	wDisabled := doPing("idem-key-99999")
	if wDisabled.Code != http.StatusConflict {
		t.Fatalf("disabled module status = %d, want 409", wDisabled.Code)
	}
}
