package workbench_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"
)

var pingCap = broker.Cap[struct{}, struct{ OK bool }]("alpha.ping.v1")

type declProviderMod struct {
	declareCaps bool
	provideCap  bool
}

func (m *declProviderMod) ID() string   { return "alpha" }
func (m *declProviderMod) Close() error { return nil }
func (m *declProviderMod) Mount(r chi.Router) {
	r.Get("/alpha/items", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Post("/alpha/items", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
}
func (m *declProviderMod) Migrations() []module.Migration {
	return []module.Migration{{
		Version:    1,
		UpSQL:      `CREATE TABLE IF NOT EXISTS alpha_items (id TEXT PRIMARY KEY);`,
		CacheUpSQL: `CREATE TABLE IF NOT EXISTS alpha_cache (k TEXT PRIMARY KEY);`,
	}}
}
func (m *declProviderMod) Manifest() module.Manifest {
	man := module.Manifest{
		ManifestVersion: 2,
		ID:              "alpha",
		Title:           "Alpha",
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "skip summary"},
		},
	}
	if m.declareCaps {
		man.Capabilities = []module.CapabilitySpec{
			{ID: pingCap.ID, Title: "Ping Alpha", Effect: "read", Visibility: "public"},
		}
	}
	return man
}
func (m *declProviderMod) Register(h host.Context) error {
	_ = h.AI()
	if m.provideCap {
		spec := module.CapabilitySpec{ID: pingCap.ID, Title: "Ping Alpha", Effect: "read", Visibility: "public"}
		if m.declareCaps {
			spec = m.Manifest().MustCapability(pingCap.ID)
		}
		return pingCap.Provide(h.Broker(), m.ID(), spec, func(context.Context, broker.Caller, struct{}) (struct{ OK bool }, error) {
			return struct{ OK bool }{OK: true}, nil
		})
	}
	return nil
}

type declConsumerMod struct {
	declareConsume bool
	accessAI       bool
	declareAI      bool
	broker         *broker.Broker
}

func (m *declConsumerMod) ID() string   { return "beta" }
func (m *declConsumerMod) Close() error { return nil }
func (m *declConsumerMod) Mount(chi.Router) {}
func (m *declConsumerMod) Manifest() module.Manifest {
	man := module.Manifest{ManifestVersion: 2, ID: "beta", Title: "Beta"}
	if m.declareConsume {
		man.Consumes = []module.ConsumedCapability{{ID: pingCap.ID, Optional: true}}
	}
	if m.declareAI {
		man.RequiresHost = []module.HostRequirement{{Kind: "service", Name: "ai", Optional: true}}
	}
	return man
}
func (m *declConsumerMod) Register(h host.Context) error {
	m.broker = h.Broker()
	if m.accessAI {
		_ = h.AI()
	}
	return nil
}

func newTestApp(t *testing.T, opts ...workbench.Option) *workbench.App {
	t.Helper()
	base := []workbench.Option{workbench.WithoutSync(), workbench.WithoutExtensions()}
	app, err := workbench.New(workbench.BrandConfig{
		AppID:          "decl-test",
		AppName:        "Decl Test",
		DefaultDataDir: t.TempDir(),
	}, append(base, opts...)...)
	if err != nil {
		t.Fatalf("workbench.New: %v", err)
	}
	t.Cleanup(func() { _ = app.Close() })
	return app
}

func TestSurfaceIntrospectionAndModulesAPI(t *testing.T) {
	app := newTestApp(t)
	prov := &declProviderMod{declareCaps: false, provideCap: true}
	if err := app.Register(prov); err != nil {
		t.Fatalf("Register: %v", err)
	}
	man, ok := app.Manifest("alpha")
	if !ok {
		t.Fatal("missing alpha manifest")
	}
	if len(man.Capabilities) != 1 || man.Capabilities[0].ID != pingCap.ID {
		t.Fatalf("expected enriched Capabilities, got %+v", man.Capabilities)
	}
	if man.Surface == nil || man.Surface.RouteCount != 2 || len(man.Surface.RoutePrefixes) != 1 || man.Surface.RoutePrefixes[0] != "/alpha" {
		t.Fatalf("unexpected route surface: %+v", man.Surface)
	}
	if len(man.Surface.MainTables) != 1 || man.Surface.MainTables[0] != "alpha_items" {
		t.Fatalf("unexpected main tables: %+v", man.Surface.MainTables)
	}
	if len(man.Surface.CacheTables) != 1 || man.Surface.CacheTables[0] != "alpha_cache" {
		t.Fatalf("unexpected cache tables: %+v", man.Surface.CacheTables)
	}

	h := app.BuildHandler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:19876/api/modules", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/modules = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Manifests []module.Manifest `json:"manifests"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	var found *module.Manifest
	for i := range payload.Manifests {
		if payload.Manifests[i].ID == "alpha" {
			found = &payload.Manifests[i]
			break
		}
	}
	if found == nil || len(found.Capabilities) != 1 || found.Surface == nil || len(found.RequiresHost) != 1 {
		t.Fatalf("/api/modules alpha manifest missing enriched fields: %+v", found)
	}
}

func TestStrictDeclarationsEnforcement(t *testing.T) {
	t.Run("blocks undeclared consumer", func(t *testing.T) {
		app := newTestApp(t, workbench.WithStrictDeclarations(module.DeclarationEnforce))
		prov := &declProviderMod{declareCaps: true, provideCap: true}
		cons := &declConsumerMod{declareConsume: false}
		if err := app.Register(prov, cons); err != nil {
			t.Fatalf("Register: %v", err)
		}
		if _, err := pingCap.Invoke(context.Background(), cons.broker, cons.ID(), struct{}{}); !errors.Is(err, broker.ErrUndeclaredConsumer) {
			t.Fatalf("expected ErrUndeclaredConsumer, got %v", err)
		}
	})

	t.Run("allows declared consumer", func(t *testing.T) {
		app := newTestApp(t, workbench.WithStrictDeclarations(module.DeclarationEnforce))
		prov := &declProviderMod{declareCaps: true, provideCap: true}
		cons := &declConsumerMod{declareConsume: true}
		if err := app.Register(prov, cons); err != nil {
			t.Fatalf("Register: %v", err)
		}
		res, err := pingCap.Invoke(context.Background(), cons.broker, cons.ID(), struct{}{})
		if err != nil || !res.OK {
			t.Fatalf("expected OK, got %+v, err=%v", res, err)
		}
		if probs := app.ValidateTopology(); len(probs) != 0 {
			t.Fatalf("unexpected topology problems: %v", probs)
		}
	})

	t.Run("catches unprovided declared capability in ValidateTopology", func(t *testing.T) {
		app := newTestApp(t, workbench.WithStrictDeclarations(module.DeclarationEnforce))
		prov := &declProviderMod{declareCaps: true, provideCap: false}
		if err := app.Register(prov); err != nil {
			t.Fatalf("Register: %v", err)
		}
		if probs := app.ValidateTopology(); len(probs) == 0 {
			t.Fatal("expected ValidateTopology problem for declared-but-unprovided capability")
		}
	})

	t.Run("blocks undeclared host service access", func(t *testing.T) {
		app := newTestApp(t, workbench.WithStrictDeclarations(module.DeclarationEnforce))
		cons := &declConsumerMod{accessAI: true, declareAI: false}
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic on undeclared h.AI() under DeclarationEnforce")
			}
		}()
		_ = app.Register(cons)
	})
}
