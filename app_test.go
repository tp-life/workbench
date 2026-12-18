package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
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
