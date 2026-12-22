package workbench

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/core"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/syncer"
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

func (secretSettingsMod) ID() string          { return "secretmod" }
func (secretSettingsMod) Mount(r chi.Router)  {}
func (secretSettingsMod) Close() error        { return nil }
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
	if len(modsResp.Modules) != 1 || modsResp.Modules[0].ID != syncer.RecordsModule || modsResp.Modules[0].Title != "自定义结构化数据" {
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
