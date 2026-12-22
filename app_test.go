package workbench

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/apitokens"
	"github.com/tp-life/workbench/core"
	"github.com/tp-life/workbench/features"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/syncer"
	"github.com/tp-life/workbench/workspace"
)

func TestTwoBrandedAppsRunSimultaneouslyInIsolation(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()

	appA, err := New(BrandConfig{
		AppID:          "alpha-desk",
		AppName:        "AlphaDesk",
		DefaultAddr:    "127.0.0.1:9601",
		DefaultDataDir: dirA,
		PrimaryColor:   "#2563eb",
	})
	if err != nil {
		t.Fatalf("new appA: %v", err)
	}
	defer appA.Close()

	appB, err := New(BrandConfig{
		AppID:          "beta-studio",
		AppName:        "BetaStudio",
		DefaultAddr:    "127.0.0.1:9602",
		DefaultDataDir: dirB,
		PrimaryColor:   "#0d9488",
	})
	if err != nil {
		t.Fatalf("new appB: %v", err)
	}
	defer appB.Close()

	// Verify second instance on same directory is blocked by datadir flock.
	_, lockErr := New(BrandConfig{
		AppID:          "alpha-desk",
		DefaultDataDir: dirA,
	})
	if lockErr == nil {
		t.Fatalf("expected second instance on dirA to fail with lock error")
	}

	hA := appA.BuildHandler()
	hB := appB.BuildHandler()

	reqA := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9601/api/health", nil)
	recA := httptest.NewRecorder()
	hA.ServeHTTP(recA, reqA)
	if recA.Code != http.StatusOK {
		t.Fatalf("expected 200 on appA /api/health, got %d", recA.Code)
	}
	var healthA map[string]any
	_ = json.Unmarshal(recA.Body.Bytes(), &healthA)
	if healthA["app"] != "alpha-desk" {
		t.Fatalf("unexpected appA identity: %v", healthA)
	}

	reqB := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9602/api/brand", nil)
	recB := httptest.NewRecorder()
	hB.ServeHTTP(recB, reqB)
	var brandB map[string]any
	_ = json.Unmarshal(recB.Body.Bytes(), &brandB)
	if brandB["app_id"] != "beta-studio" || brandB["session_cookie"] != "beta_studio_session" {
		t.Fatalf("unexpected appB brand payload: %v", brandB)
	}
}

type secretSettingsMod struct{}

func (secretSettingsMod) ID() string         { return "secretmod" }
func (secretSettingsMod) Mount(r chi.Router) {}
func (secretSettingsMod) Close() error       { return nil }
func (secretSettingsMod) Manifest() module.Manifest {
	return module.Manifest{
		ID:    "secretmod",
		Title: "SecretMod",
		SettingsSchema: []module.SettingField{
			{Key: "endpoint", Type: "text", Label: "Endpoint"},
			{Key: "api_key", Type: "secret", Label: "API Key"},
		},
	}
}

func TestSecretSettingsEncryptedAndMasked(t *testing.T) {
	app, err := New(BrandConfig{
		AppID:          "sec-test",
		AppName:        "SecTest",
		DefaultAddr:    "127.0.0.1:9603",
		DefaultDataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer app.Close()
	if err := app.Register(secretSettingsMod{}); err != nil {
		t.Fatalf("register: %v", err)
	}
	h := app.BuildHandler()

	put := func(values map[string]any) {
		body, _ := json.Marshal(map[string]any{"module_id": "secretmod", "values": values})
		req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:9603/api/settings", bytes.NewReader(body))
		req.Header.Set("Origin", "http://127.0.0.1:9603")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT /api/settings status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	get := func() map[string]any {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9603/api/settings", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/settings status=%d", rec.Code)
		}
		var out struct {
			ModuleSettings map[string]map[string]any `json:"module_settings"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.ModuleSettings["secretmod"]
	}

	// 1. Save plaintext + secret.
	put(map[string]any{"endpoint": "https://api.example.com", "api_key": "sk-super-secret-123"})

	// Verify plaintext row never contains the secret.
	plainJSON, _, _ := app.Store().GetSetting("module_settings_json")
	if strings.Contains(plainJSON, "sk-super-secret-123") {
		t.Fatalf("secret leaked into plaintext module_settings_json: %s", plainJSON)
	}

	// Verify GET returns masked placeholder.
	got := get()
	if got["endpoint"] != "https://api.example.com" || got["api_key"] != core.SecretMaskPlaceholder {
		t.Fatalf("expected masked api_key, got %#v", got)
	}

	// 2. Resubmitting placeholder preserves the original decrypted secret.
	put(map[string]any{"endpoint": "https://api2.example.com", "api_key": core.SecretMaskPlaceholder})
	srvSettings := app.server.GetModuleSettings("secretmod")
	if srvSettings["endpoint"] != "https://api2.example.com" || srvSettings["api_key"] != "sk-super-secret-123" {
		t.Fatalf("placeholder did not preserve stored secret: %#v", srvSettings)
	}

	// 3. Clearing secret removes it.
	put(map[string]any{"endpoint": "https://api2.example.com", "api_key": ""})
	gotAfterClear := get()
	if _, exists := gotAfterClear["api_key"]; exists {
		t.Fatalf("expected cleared secret to be absent, got %#v", gotAfterClear)
	}
}

func TestAppWithoutSyncDisablesSyncRoutes(t *testing.T) {
	app, err := New(BrandConfig{
		AppID:          "no-sync-app",
		AppName:        "NoSync",
		DefaultAddr:    "127.0.0.1:9604",
		DefaultDataDir: t.TempDir(),
	}, WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	h := app.BuildHandler()
	if app.Sync() != nil {
		t.Fatalf("expected app.Sync() == nil with WithoutSync")
	}
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9604/api/sync/status", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on /api/sync/status with WithoutSync, got %d", rec.Code)
	}
}

func TestAppSyncWiringOptionsAndDefaults(t *testing.T) {
	setupCalled := false
	app, err := New(BrandConfig{
		AppID:          "sync-wired",
		AppName:        "SyncWired",
		DefaultAddr:    "127.0.0.1:9605",
		DefaultDataDir: t.TempDir(),
	},
		WithSyncModuleMeta(syncer.ModuleMeta{
			ID:             syncer.RecordsModule,
			Title:          "自定义结构化数据",
			DefaultEnabled: true,
			Order:          5,
		}),
		WithSyncSetup(func(e *syncer.Engine) { setupCalled = true }),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	h := app.BuildHandler()
	if app.Sync() == nil || !setupCalled {
		t.Fatalf("expected sync engine initialized and setup hook called")
	}

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9605/api/sync/modules", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/sync/modules status=%d body=%s", rec.Code, rec.Body.String())
	}
	var modsResp struct {
		Modules []syncer.ModuleMeta `json:"modules"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &modsResp); err != nil {
		t.Fatal(err)
	}
	byID := map[string]syncer.ModuleMeta{}
	for _, m := range modsResp.Modules {
		byID[m.ID] = m
	}
	if len(modsResp.Modules) != 4 || byID["plugins"].Title != "前端插件" || byID["connectors"].DefaultEnabled || byID[syncer.RecordsModule].Title != "自定义结构化数据" || !byID[syncer.PreferencesModule].DefaultEnabled {
		t.Fatalf("unexpected modules response: %+v", modsResp.Modules)
	}

	reqSet := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9605/api/sync/settings", nil)
	recSet := httptest.NewRecorder()
	h.ServeHTTP(recSet, reqSet)
	if recSet.Code != http.StatusOK {
		t.Fatalf("GET /api/sync/settings status=%d body=%s", recSet.Code, recSet.Body.String())
	}
	var cfg map[string]any
	if err := json.Unmarshal(recSet.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	wantPrefix := strings.Trim(app.Brand().SyncPrefix, "/")
	if cfg["prefix"] != wantPrefix || wantPrefix == "" {
		t.Fatalf("expected brand SyncPrefix %q, got %v", wantPrefix, cfg["prefix"])
	}
}

func TestAppAIServiceMountedAndOptional(t *testing.T) {
	app, err := New(BrandConfig{AppID: "ai-test", AppName: "AITest", DefaultAddr: "127.0.0.1:9605", DefaultDataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer app.Close()
	if app.AI() == nil {
		t.Fatal("App.AI() is nil by default")
	}
	h := app.BuildHandler()
	body := `{"provider":"openai","base_url":"https://llm.example/v1","model":"m","api_key":"sk-secret","via_proxy":false}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "http://127.0.0.1:9605/api/ai/settings", strings.NewReader(body)))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "sk-secret") || !strings.Contains(rec.Body.String(), `"has_key":true`) {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}
	cfg, err := app.AI().Settings()
	if err != nil || cfg.APIKey != "sk-secret" || !app.AI().Configured() {
		t.Fatalf("stored settings: %v %+v", err, cfg)
	}
	// The key is sealed at rest, never stored in the plain value column.
	var plain string
	_ = app.Store().DB().QueryRow(`SELECT COALESCE(value, '') FROM app_settings WHERE key = 'ai'`).Scan(&plain)
	if strings.Contains(plain, "sk-secret") {
		t.Fatalf("API key stored in plaintext: %q", plain)
	}

	off, err := New(BrandConfig{AppID: "ai-off", AppName: "AIOff", DefaultAddr: "127.0.0.1:9606", DefaultDataDir: t.TempDir()}, WithoutAI())
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer off.Close()
	if off.AI() != nil {
		t.Fatal("WithoutAI still built a service")
	}
	rec = httptest.NewRecorder()
	off.BuildHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9606/api/ai/settings", nil))
	if rec.Code == http.StatusOK {
		t.Fatalf("WithoutAI still serves /api/ai/settings: %d", rec.Code)
	}
}

// scopedMod exposes one token route, one capability-gated route and a feature switch.
type scopedMod struct{ starts, stops int }

func (*scopedMod) ID() string   { return "things" }
func (*scopedMod) Close() error { return nil }
func (*scopedMod) Start()       {}
func (*scopedMod) Stop()        {}
func (*scopedMod) Mount(r chi.Router) {
	r.Post("/things", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) })
	r.Get("/things", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Post("/things/run", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
}
func (*scopedMod) TokenScopes() []apitokens.ScopeSpec {
	return []apitokens.ScopeSpec{{ID: "things:write", Title: "写入", ExtensionDefault: true}}
}
func (*scopedMod) TokenRoutes() []apitokens.ScopeRoute {
	return []apitokens.ScopeRoute{{Method: http.MethodPost, Path: `^/api/things$`, Scope: "things:write"}}
}
func (*scopedMod) CapabilityRules() []features.CapRule {
	return []features.CapRule{{Method: http.MethodPost, Pattern: "/things/run", Cap: "things.exec"}}
}

func TestAppTokensCapabilitiesAndFeatures(t *testing.T) {
	app, err := New(BrandConfig{AppID: "tok-test", AppName: "TokTest", DefaultAddr: "127.0.0.1:9607", DefaultDataDir: t.TempDir()},
		WithTokenPrefix("tt_"),
		WithFeatures(features.Feature{ID: "things", Title: "Things", DefaultEnabled: true}))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	app.Capabilities().Register("things.exec", "执行", false, func() (features.CapStatus, string) { return features.CapUnavailable, "未安装" })
	if err := app.Register(&scopedMod{}); err != nil {
		t.Fatal(err)
	}
	h := app.BuildHandler()
	do := func(method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:9607"+path, strings.NewReader(body))
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	rec := do(http.MethodPost, "/api/api-tokens", `{"name":"ext","scopes":["things:write"]}`, nil)
	var created struct {
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if rec.Code != 200 || !strings.HasPrefix(created.Secret, "tt_") {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	bearer := map[string]string{"Authorization": "Bearer " + created.Secret}
	if rec := do(http.MethodPost, "/api/things", "", bearer); rec.Code != http.StatusCreated {
		t.Fatalf("scoped route: %d %s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodGet, "/api/things", "", bearer); rec.Code != http.StatusForbidden {
		t.Fatalf("unscoped route with token: %d", rec.Code)
	}
	if rec := do(http.MethodGet, "/api/api-tokens", "", bearer); rec.Code != http.StatusForbidden {
		t.Fatalf("token management via token: %d", rec.Code)
	}
	if rec := do(http.MethodGet, "/api/token/self", "", bearer); rec.Code != 200 || !strings.Contains(rec.Body.String(), "things:write") {
		t.Fatalf("self: %d %s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodPost, "/api/things", "", map[string]string{"Authorization": "Bearer tt_revoked"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", rec.Code)
	}
	// Browser extension origin: preflight, token required, credentials never allowed.
	ext := map[string]string{"Origin": "chrome-extension://abcdef"}
	if rec := do(http.MethodOptions, "/api/things", "", ext); rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "chrome-extension://abcdef" {
		t.Fatalf("preflight: %d %v", rec.Code, rec.Header())
	}
	if rec := do(http.MethodPost, "/api/things", "", ext); rec.Code != http.StatusForbidden {
		t.Fatalf("extension without token: %d", rec.Code)
	}
	ext["Authorization"] = bearer["Authorization"]
	if rec := do(http.MethodPost, "/api/things", "", ext); rec.Code != http.StatusCreated || rec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("extension with token: %d %v", rec.Code, rec.Header())
	}
	// Capability gate from the module's rules.
	if rec := do(http.MethodPost, "/api/things/run", "", nil); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "capability_unavailable") {
		t.Fatalf("capability gate: %d %s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodGet, "/api/capabilities", "", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "things.exec") {
		t.Fatalf("capabilities: %d %s", rec.Code, rec.Body)
	}
	// Feature switch gates the module; the legacy toggle route is an alias.
	if rec := do(http.MethodPut, "/api/modules/things/toggle", `{"enabled":false}`, nil); rec.Code != 200 {
		t.Fatalf("toggle: %d %s", rec.Code, rec.Body)
	}
	if app.Features().Enabled("things") {
		t.Fatal("toggle alias did not reach the feature registry")
	}
	if rec := do(http.MethodGet, "/api/things", "", nil); rec.Code != http.StatusConflict {
		t.Fatalf("disabled module: %d", rec.Code)
	}
	if rec := do(http.MethodPut, "/api/features/things", `{"enabled":true}`, nil); rec.Code != 200 {
		t.Fatalf("features put: %d", rec.Code)
	}
	if rec := do(http.MethodGet, "/api/things", "", nil); rec.Code != 200 {
		t.Fatalf("re-enabled module: %d", rec.Code)
	}
}

func TestAppExtensionsMountedAndOptional(t *testing.T) {
	app, err := New(BrandConfig{AppID: "ext-test", AppName: "ExtTest", DefaultAddr: "127.0.0.1:9607", DefaultDataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer app.Close()
	if app.Extensions() == nil {
		t.Fatal("App.Extensions() is nil by default")
	}
	h := app.BuildHandler()
	for _, p := range []string{"/api/plugins", "/api/connectors/dynamic", "/sdk/dashbord-embed-sdk.js"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9607"+p, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", p, rec.Code, rec.Body.String())
		}
	}

	off, err := New(BrandConfig{AppID: "ext-off", AppName: "ExtOff", DefaultAddr: "127.0.0.1:9608", DefaultDataDir: t.TempDir()}, WithoutExtensions())
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer off.Close()
	if off.Extensions() != nil {
		t.Fatal("WithoutExtensions still built the host")
	}
	oh := off.BuildHandler()
	rec := httptest.NewRecorder()
	oh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9608/api/plugins", nil))
	if rec.Code == http.StatusOK {
		t.Fatalf("WithoutExtensions still serves /api/plugins: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	oh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9608/sdk/dashbord-embed-sdk.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("embed SDK without extensions: %d", rec.Code)
	}
	var n int
	_ = off.Store().DB().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('plugins','plugin_kv','dynamic_connectors')`).Scan(&n)
	if n != 0 {
		t.Fatalf("WithoutExtensions created %d extension tables", n)
	}
}

// WithWorkspace swaps the default home engine for the host's module (here a workspace.Home with an
// explicit order), which then serves /api/workspace/* including the rail order; the rail order is
// a kernel preferences item.
func TestAppWithWorkspaceAndSidebarPreference(t *testing.T) {
	var built *workspace.Home
	app, err := New(BrandConfig{AppID: "ws-test", AppName: "WsTest", DefaultAddr: "127.0.0.1:9609", DefaultDataDir: t.TempDir()},
		WithWorkspace(func(a *App) module.Module {
			built = workspace.NewHome(a.Store(), nil)
			built.SetHomeOrder("alerts", "intro", "activity")
			return built
		}))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer app.Close()
	h := app.BuildHandler()
	if built == nil {
		t.Fatal("workspace factory not called")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9609/api/workspace/layout", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"intro"`) {
		t.Fatalf("layout from host workspace: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9609/api/workspace/sidebar", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("sidebar: %d %s", rec.Code, rec.Body.String())
	}
	found := false
	for _, sp := range app.Preferences().Specs() {
		found = found || sp.ID == "sidebar_order"
	}
	if !found {
		t.Fatal("preferences adapter lacks sidebar_order")
	}
}
