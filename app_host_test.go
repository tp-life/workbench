package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/activity"
	"github.com/tp-life/workbench/apitokens"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/moduledata"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// fakeAuth admits a bearer "letmein" and a public /api/inbound/* route; everything else is denied.
type fakeAuth struct{}

func (fakeAuth) MountPublic(r chi.Router) {
	r.Get("/api/auth/status", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"host_auth":true}`)) })
}
func (fakeAuth) Mount(r chi.Router) {
	r.Put("/settings/panel", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
}
func (fakeAuth) Admit(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/api/inbound/") }
func (fakeAuth) Authenticated(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer letmein"
}
func (fakeAuth) Deny(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, `{"auth_required":true}`, http.StatusUnauthorized)
}
func (fakeAuth) PrepareSetup() string { return "setup-xyz" }

// hostMod mounts an inbound route, lists an extra manifest and records the API handler it gets.
type hostMod struct{ api *http.Handler }

func (hostMod) ID() string   { return "hostmod" }
func (hostMod) Close() error { return nil }
func (hostMod) Mount(r chi.Router) {
	r.Post("/inbound/hook", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) })
}
func (hostMod) Manifests() []module.Manifest {
	return []module.Manifest{{ID: "hostmod-tool", Title: "Tool", Enabled: true}}
}
func (m hostMod) SetAPIHandler(h http.Handler) { *m.api = h }

func TestAppOnHostOwnedServices(t *testing.T) {
	dir := t.TempDir()
	cip, _ := crypto.LoadOrCreate(filepath.Join(dir, "host.key"))
	st, err := store.Open(filepath.Join(dir, "host.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	bus := events.New()
	var guarded int
	var api http.Handler

	app, err := New(BrandConfig{AppID: "host-test", AppName: "HostTest", DefaultAddr: "127.0.0.1:9611", DefaultDataDir: dir},
		WithExistingStore(st), WithBus(bus), WithAuthProvider(fakeAuth{}), WithoutKernelRecords(), WithoutExtensions(),
		WithOriginPolicy(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { guarded++; next.ServeHTTP(w, r) })
		}),
		WithHealthExtender(func(b map[string]any) { b["schema_version"] = 27; b["console_addr"] = "127.0.0.1:1" }))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	if app.Store() != st || app.Bus() != bus {
		t.Fatal("host store / bus not used")
	}
	if err := app.Register(hostMod{api: &api}); err != nil {
		t.Fatal(err)
	}
	h := app.BuildHandler()
	do := func(method, path, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:9611"+path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := do(http.MethodGet, "/api/health", ""); !strings.Contains(rec.Body.String(), `"schema_version":27`) || !strings.Contains(rec.Body.String(), "console_addr") {
		t.Fatalf("health: %s", rec.Body.String())
	}
	if rec := do(http.MethodGet, "/api/auth/status", ""); rec.Body.String() != `{"host_auth":true}` {
		t.Fatalf("host auth status not mounted: %s", rec.Body.String())
	}
	if rec := do(http.MethodGet, "/api/modules", ""); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "auth_required") {
		t.Fatalf("unauthenticated /api/modules: %d %s", rec.Code, rec.Body.String())
	}
	rec := do(http.MethodGet, "/api/modules", "Bearer letmein")
	var mods struct {
		Manifests []module.Manifest `json:"manifests"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &mods)
	found := false
	for _, m := range mods.Manifests {
		found = found || m.ID == "hostmod-tool"
	}
	if rec.Code != http.StatusOK || !found {
		t.Fatalf("modules with provider manifests: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/inbound/hook", ""); rec.Code != http.StatusAccepted {
		t.Fatalf("admitted route: %d", rec.Code)
	}
	if rec := do(http.MethodPut, "/api/settings/panel", "Bearer letmein"); rec.Code != http.StatusNoContent {
		t.Fatalf("protected auth route: %d", rec.Code)
	}
	if rec := do(http.MethodGet, "/api/collections/v1/x/y/", "Bearer letmein"); rec.Code == http.StatusOK {
		t.Fatalf("records API still mounted: %d", rec.Code)
	}
	if rec := do(http.MethodGet, "/api/host", "Bearer letmein"); !strings.Contains(rec.Body.String(), `"local_client":`) {
		t.Fatalf("host info: %s", rec.Body.String())
	}
	if guarded == 0 || api == nil {
		t.Fatalf("origin policy ran %d times, api handler set: %v", guarded, api != nil)
	}
	if app.server.PrepareSetup() != "setup-xyz" {
		t.Fatal("PrepareSetup not delegated")
	}

	// The host owns the store: closing the App leaves it open.
	_ = app.Close()
	if _, _, err := st.GetSetting("x"); err != nil {
		t.Fatalf("host store closed by App.Close: %v", err)
	}
}

// lifeMod records lifecycle calls and declares a migration the host owns.
type lifeMod struct{ started, closed *int }

func (lifeMod) ID() string { return "lifemod" }
func (m lifeMod) Close() error {
	*m.closed++
	return nil
}
func (lifeMod) Mount(r chi.Router) {
	r.Get("/lifemod/ping", func(w http.ResponseWriter, _ *http.Request) {})
}
func (m lifeMod) Start() { *m.started++ }
func (m lifeMod) Stop()  {}
func (lifeMod) Migrations() []module.Migration {
	return []module.Migration{{Version: 1, UpSQL: `CREATE TABLE lifemod_items (id TEXT PRIMARY KEY)`}}
}

func TestAppHostOwnedLifecycleSchemaAndBrand(t *testing.T) {
	dir := t.TempDir()
	cip, _ := crypto.LoadOrCreate(filepath.Join(dir, "host.key"))
	st, err := store.Open(filepath.Join(dir, "host.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	t.Setenv("HOSTB_ADDR", "127.0.0.1:1") // the host's own resolution wins
	bus := events.New()
	hub := activity.New(activity.NewSQLStore(st.DB()), bus)
	tokens := apitokens.New(st.DB())
	tokens.Prefix = "hb_"
	var started, closed int
	app, err := New(BrandConfig{AppID: "hostb", DefaultDataDir: dir},
		WithExistingStore(st), WithBus(bus), WithActivityHub(hub), WithTokenService(tokens),
		WithHostLifecycle(), WithHostSchema(), WithoutKernelSettings(), WithoutExtensions(), WithoutSync(),
		WithStartupLogger(func(string) {}),
		WithBrandOverrides(func(rb *ResolvedBrand) {
			rb.ListenAddr, rb.Profile, rb.AllowExec = "127.0.0.1:9733", ProfileServer, true
		}))
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Register(lifeMod{&started, &closed}); err != nil {
		t.Fatal(err)
	}
	if b := app.Brand(); b.ListenAddr != "127.0.0.1:9733" || !b.IsServer() || !b.AllowExec {
		t.Fatalf("brand overrides not applied: %+v", b)
	}
	if app.Tokens() != tokens {
		t.Fatal("injected token service not used")
	}
	var n int
	_ = st.DB().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'lifemod_items'`).Scan(&n)
	if n != 0 {
		t.Fatal("WithHostSchema: Register must not run module migrations")
	}
	h := app.BuildHandler()
	for _, p := range []string{"/api/settings", "/api/modules/lifemod/toggle"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9733"+p, nil)
		req.RemoteAddr = "127.0.0.1:5000"
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status %d, want it absent", p, rec.Code)
		}
	}
	if started != 0 {
		t.Fatalf("WithHostLifecycle: module started %d times by the App", started)
	}
	_ = app.Close()
	_ = app.Close()
	if closed != 1 {
		t.Fatalf("module closed %d times, want once (Close is idempotent)", closed)
	}
}

type fakeBlobChannel struct{}

func (fakeBlobChannel) ModuleBlobChannel(context.Context, string) (syncer.Backend, []byte, error) {
	return nil, nil, errors.New("sync off")
}

// A host-provided records service (wired to the host's own sync engine) serves the records API.
func TestAppWithHostModuleData(t *testing.T) {
	dir := t.TempDir()
	cip, _ := crypto.LoadOrCreate(filepath.Join(dir, "host.key"))
	st, err := store.Open(filepath.Join(dir, "host.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := moduledata.New(st, dir)
	svc.Blobs = fakeBlobChannel{}
	app, err := New(BrandConfig{AppID: "host-md", DefaultAddr: "127.0.0.1:9612", DefaultDataDir: dir},
		WithExistingStore(st), WithAuthProvider(fakeAuth{}), WithoutExtensions(), WithoutSync(), WithModuleData(svc))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	h := app.BuildHandler()
	if app.Blobs() != svc {
		t.Fatal("host records service not used")
	}
	if _, ok := svc.Blobs.(fakeBlobChannel); !ok {
		t.Fatal("host blob channel replaced")
	}
	req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:9612/api/collections/v1/demo/items/r1", strings.NewReader(`{"data":{"title":"x"}}`))
	req.Header.Set("Authorization", "Bearer letmein")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"r1"`) {
		t.Fatalf("PUT record: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := st.GetModuleRecord("demo", "items", "r1", false); err != nil {
		t.Fatalf("record not stored: %v", err)
	}
}
