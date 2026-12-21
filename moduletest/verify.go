// Package moduletest provides a one-call compliance verification suite for compiled Workbench Go modules.
// Every standalone module should run VerifyModule in its unit tests to guarantee framework conformance
// before release:
//  1. Manifest v2 contract: valid module ID, "<module>.<action>.v<N>" capability IDs, unique HomeBlock IDs & valid spans;
//  2. Split-schema migrations: idempotency, "<module_id>_" table namespace enforcement, downgrade guard (ErrModuleSchemaTooNew);
//  3. Lifecycle safety: repeated Start/Stop cycles do not panic or deadlock;
//  4. Feature gate isolation: disabling the module causes SampleGETRoute to return HTTP 409 (module_disabled)
//     and all declared capabilities on the Broker to return ErrCapabilityUnavailable.
package moduletest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench"
	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
)

// Spec configures a compliance test run for one compiled Workbench Go module.
type Spec struct {
	Factory              func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module
	ExpectedModuleID     string
	SampleGETRoute       string // e.g. "/api/schedule/settings"
	ExpectedCapabilities []string
}

var validSpans = map[int]bool{0: true, 3: true, 4: true, 6: true, 8: true, 12: true}

// VerifyModule runs the full Workbench module compliance suite against spec.Factory.
func VerifyModule(t *testing.T, spec Spec) {
	t.Helper()
	if spec.Factory == nil {
		t.Fatal("workbench/moduletest: Spec.Factory is required")
	}

	dir := t.TempDir()
	app, err := workbench.New(workbench.BrandConfig{
		AppID:          "moduletest",
		AppName:        "ModuleTest",
		DefaultAddr:    "127.0.0.1:19876",
		DefaultDataDir: dir,
	})
	if err != nil {
		t.Fatalf("workbench/moduletest: create app: %v", err)
	}
	defer app.Close()

	mod := spec.Factory(t, app.Store(), app.Events(), app.Broker())
	if mod == nil {
		t.Fatal("workbench/moduletest: Factory returned nil module")
	}
	modID := mod.ID()
	if modID == "" {
		t.Fatal("workbench/moduletest: Module.ID() must not be empty")
	}
	if spec.ExpectedModuleID != "" && modID != spec.ExpectedModuleID {
		t.Fatalf("workbench/moduletest: Module.ID() = %q, want %q", modID, spec.ExpectedModuleID)
	}

	// 1. Register & migration idempotency + namespace check.
	if err := app.Register(mod); err != nil {
		t.Fatalf("workbench/moduletest: App.Register failed: %v", err)
	}
	if mig, ok := mod.(module.Migrator); ok {
		migs := mig.Migrations()
		// Re-running MigrateModule must be a clean no-op.
		if err := app.Store().MigrateModule(modID, migs); err != nil {
			t.Fatalf("workbench/moduletest: second MigrateModule not idempotent: %v", err)
		}
		// Separate DB downgrade guard check.
		if len(migs) > 0 {
			verifyDowngradeGuard(t, modID, migs)
		}
	}

	// 2. Manifest v2 contract verification.
	man := module.Describe(mod)
	if man.ID != modID {
		t.Fatalf("workbench/moduletest: Manifest.ID=%q != Module.ID()=%q", man.ID, modID)
	}
	seenBlocks := map[string]bool{}
	for _, blk := range man.HomeBlocks {
		if blk.ID == "" {
			t.Fatalf("workbench/moduletest: HomeBlock has empty ID")
		}
		if seenBlocks[blk.ID] {
			t.Fatalf("workbench/moduletest: duplicate HomeBlock ID %q", blk.ID)
		}
		seenBlocks[blk.ID] = true
		if !validSpans[blk.DefaultSpan] {
			t.Fatalf("workbench/moduletest: HomeBlock %q has invalid DefaultSpan=%d (want 0|3|4|6|8|12)", blk.ID, blk.DefaultSpan)
		}
	}
	for _, capSpec := range man.Capabilities {
		if !broker.ValidCapabilityID(capSpec.ID) {
			t.Fatalf("workbench/moduletest: CapabilitySpec.ID %q does not match <module>.<action>.v<N>", capSpec.ID)
		}
	}

	// 3. Lifecycle Start/Stop repeated cycles.
	if lc, ok := mod.(module.Lifecycle); ok {
		lc.Start()
		lc.Stop()
		lc.Start()
		lc.Stop()
	}

	// 4. HTTP gate & Broker capability gate checks.
	handler := app.BuildHandler()
	if spec.SampleGETRoute != "" {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:19876"+spec.SampleGETRoute, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code == http.StatusConflict || rec.Code >= 500 {
			t.Fatalf("workbench/moduletest: enabled GET %s returned status %d (%s)", spec.SampleGETRoute, rec.Code, rec.Body.String())
		}
	}

	// Disable module via kernel API and verify HTTP 409 + Broker ErrCapabilityUnavailable.
	toggleBody, _ := json.Marshal(map[string]bool{"enabled": false})
	toggleReq := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:19876/api/modules/"+modID+"/toggle", bytes.NewReader(toggleBody))
	toggleReq.Header.Set("Origin", "http://127.0.0.1:19876")
	toggleRec := httptest.NewRecorder()
	handler.ServeHTTP(toggleRec, toggleReq)
	if toggleRec.Code != http.StatusOK {
		t.Fatalf("workbench/moduletest: disable module failed: status=%d body=%s", toggleRec.Code, toggleRec.Body.String())
	}

	if spec.SampleGETRoute != "" {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:19876"+spec.SampleGETRoute, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("workbench/moduletest: disabled GET %s returned %d, want 409 Conflict", spec.SampleGETRoute, rec.Code)
		}
	}

	for _, capID := range spec.ExpectedCapabilities {
		_, err := app.Broker().CallLocal(context.Background(), broker.BuiltinCaller("moduletest"), capID, json.RawMessage(`{}`))
		if !errors.Is(err, broker.ErrCapabilityUnavailable) {
			t.Fatalf("workbench/moduletest: disabled capability %q returned err=%v, want ErrCapabilityUnavailable", capID, err)
		}
	}
}

func verifyDowngradeGuard(t *testing.T, modID string, migs []module.Migration) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("downgrade guard cipher: %v", err)
	}
	st, err := wbstore.Open(filepath.Join(dir, "downgrade.db"), cip)
	if err != nil {
		t.Fatalf("downgrade guard store: %v", err)
	}
	defer st.Close()
	if err := st.MigrateModule(modID, migs); err != nil {
		t.Fatalf("downgrade guard initial migrate: %v", err)
	}
	if _, err := st.DB().Exec(`UPDATE _module_schema_versions SET version = 9999 WHERE module_id = ?`, modID); err != nil {
		t.Fatalf("bump module version: %v", err)
	}
	err = st.MigrateModule(modID, migs)
	if !errors.Is(err, wbstore.ErrModuleSchemaTooNew) {
		t.Fatalf("workbench/moduletest: expected ErrModuleSchemaTooNew when db version > binary, got %v", err)
	}
}
