package workbench

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/dashbord/pkg/workbench/core"
	"github.com/tp-life/dashbord/pkg/workbench/module"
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
