package features

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "wb.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

type lc struct{ starts, stops int }

func (l *lc) Start() { l.starts++ }
func (l *lc) Stop()  { l.stops++ }

var catalog = []Feature{
	{ID: "home", Title: "首页", Locked: true, DefaultEnabled: true},
	{ID: "alpha", Title: "Alpha", DefaultEnabled: true},
	{ID: "beta", Title: "Beta", DefaultEnabled: false},
}

func TestRegistryPersistsLocallyWithoutSyncChange(t *testing.T) {
	st := openStore(t)
	bus := events.New()
	r := New(NewKernelLocal(st), bus, catalog...)
	if !r.Enabled("home") || !r.Enabled("alpha") || r.Enabled("beta") || !r.Enabled("unregistered") {
		t.Fatalf("defaults: %+v", r.List())
	}
	l := &lc{}
	r.Bind("alpha", l)
	r.StartEnabled()
	if l.starts != 1 {
		t.Fatalf("StartEnabled: %+v", l)
	}
	var changed []string
	r.OnChange = func(id string, on bool) { changed = append(changed, id) }
	if err := r.Set("alpha", false); err != nil {
		t.Fatal(err)
	}
	if err := r.Set("alpha", false); err != nil { // no-op: lifecycle not stopped twice
		t.Fatal(err)
	}
	if l.stops != 1 || len(changed) != 2 {
		t.Fatalf("lifecycle %+v changed %v", l, changed)
	}
	if err := r.Set("home", false); err != ErrLocked {
		t.Fatalf("locked: %v", err)
	}
	if err := r.Set("nope", true); err != ErrNotFound {
		t.Fatalf("unknown: %v", err)
	}
	// Overrides survive a restart; modules added later pick up their saved override.
	_ = r.Set("gamma", true)
	r2 := New(NewKernelLocal(st), nil, catalog...)
	if r2.Enabled("alpha") {
		t.Fatal("override not persisted")
	}
	if err := r.Set("beta", true); err != nil {
		t.Fatal(err)
	}
	r3 := New(NewKernelLocal(st), nil, catalog[:2]...)
	r3.Add(Feature{ID: "beta", Title: "Beta"})
	if !r3.Enabled("beta") {
		t.Fatal("Add did not apply saved override")
	}
	// features_local is machine-local: nothing queued for sync.
	var n int
	_ = st.DB().QueryRow(`SELECT COUNT(*) FROM sync_outbox`).Scan(&n)
	if n != 0 {
		t.Fatalf("features_local emitted %d sync changes", n)
	}
}

func TestGateAndRoutes(t *testing.T) {
	r := New(nil, nil, catalog...)
	rt := chi.NewRouter()
	rt.Route("/api", func(api chi.Router) {
		r.Mount(api)
		api.With(r.Gate("beta")).Get("/beta/ping", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	})
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/beta/ping", nil))
	if rec.Code != http.StatusConflict || !bytes.Contains(rec.Body.Bytes(), []byte("module_disabled")) {
		t.Fatalf("gate: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/features/beta", bytes.NewBufferString(`{"enabled":true}`)))
	if rec.Code != 200 {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/beta/ping", nil))
	if rec.Code != 204 {
		t.Fatalf("gate open: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/features/home", bytes.NewBufferString(`{"enabled":false}`)))
	if rec.Code != 400 {
		t.Fatalf("locked: %d", rec.Code)
	}
}

func TestCapabilitiesAndCapGate(t *testing.T) {
	caps := NewCapabilities(true, false)
	caps.RestrictedHint = "设置 HOST_ALLOW_EXEC=1"
	caps.Register("local.shell", "本机终端", true, nil)
	caps.Register("tool.x", "工具 X", false, func() (CapStatus, string) { return CapUnavailable, "未安装" })
	caps.Register("plain", "普通", false, nil)
	if caps.ExecAllowed() || caps.Available("local.shell") || caps.Available("tool.x") || !caps.Available("plain") || !caps.Available("unknown") {
		t.Fatalf("caps: %+v", caps.List())
	}
	if cp := caps.Get("local.shell"); cp.Status != CapRestricted || cp.Hint != "设置 HOST_ALLOW_EXEC=1" {
		t.Fatalf("restricted: %+v", cp)
	}
	g := NewCapGate(caps,
		CapRule{Pattern: "/local/*", Cap: "local.shell"},
		CapRule{Method: http.MethodPost, Pattern: "/things/{id}/run", Cap: "tool.x"},
	)
	for _, c := range []struct{ m, p, want string }{
		{"GET", "/local", "local.shell"},
		{"DELETE", "/local/a/b", "local.shell"},
		{"POST", "/things/42/run", "tool.x"},
		{"GET", "/things/42/run", ""},
		{"POST", "/things/42/run/x", ""},
		{"GET", "/localx", ""},
	} {
		if got := g.For(c.m, c.p); got != c.want {
			t.Errorf("For(%s %s) = %q, want %q", c.m, c.p, got, c.want)
		}
	}
	h := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/things/1/run", nil))
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusForbidden || body["code"] != "capability_unavailable" || body["capability"] != "tool.x" {
		t.Fatalf("blocked: %d %v", rec.Code, body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/other", nil))
	if rec.Code != 204 {
		t.Fatalf("pass-through: %d", rec.Code)
	}
	if desk := NewCapabilities(false, false); !desk.ExecAllowed() || !desk.Available(CapExec) {
		t.Fatal("desktop profile restricts exec")
	}
}
