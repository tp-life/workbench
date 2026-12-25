package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/features"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

type pageReq struct {
	Title string `json:"title"`
}
type pageRes struct {
	ID string `json:"id"`
}

var pagesCreate = broker.Cap[pageReq, pageRes]("pages.create.v1")

// readerMod consumes pages.create.v1 and is registered before its provider.
type readerMod struct{ h host.Context }

func (m *readerMod) ID() string       { return "reader" }
func (m *readerMod) Mount(chi.Router) {}
func (m *readerMod) Close() error     { return nil }
func (m *readerMod) Register(h host.Context) error {
	m.h = h
	return nil
}
func (m *readerMod) Manifest() module.Manifest {
	return module.Manifest{ID: "reader", Title: "Reader",
		Consumes:   []module.ConsumedCapability{{ID: pagesCreate.ID}},
		Subscribes: []string{"pages.purged"}}
}
func (m *readerMod) saveAsPage(title string) (string, error) {
	res, err := pagesCreate.Invoke(context.Background(), m.h.Broker(), m.h.ModuleID(), pageReq{Title: title})
	return res.ID, err
}

type stubAdapter struct{ mod string }

func (a stubAdapter) Module() string { return a.mod }
func (a stubAdapter) ExportAll(context.Context, syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	return nil, nil
}
func (a stubAdapter) ExportEntity(context.Context, string, string, syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	return nil, nil
}
func (a stubAdapter) ApplyRemote(context.Context, syncer.ChangeRecord, *store.SyncState, syncer.ApplyOpts) (syncer.ApplyResult, error) {
	return syncer.ApplyResult{}, nil
}
func (a stubAdapter) RestoreSnapshot(context.Context, []syncer.ChangeRecord, syncer.ApplyOpts) (syncer.RestoreResult, error) {
	return syncer.RestoreResult{}, nil
}

type lifecycleCounter struct {
	mu            sync.Mutex
	starts, stops int
}

func (l *lifecycleCounter) Start() { l.mu.Lock(); l.starts++; l.mu.Unlock() }
func (l *lifecycleCounter) Stop()  { l.mu.Lock(); l.stops++; l.mu.Unlock() }
func (l *lifecycleCounter) counts() (int, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.starts, l.stops
}

// pagesMod provides pages.create.v1, emits pages.purged and syncs with declared metadata.
type pagesMod struct{ lifecycleCounter }

func (m *pagesMod) ID() string       { return "pages" }
func (m *pagesMod) Mount(chi.Router) {}
func (m *pagesMod) Close() error     { return nil }
func (m *pagesMod) Register(h host.Context) error {
	return pagesCreate.Provide(h.Broker(), h.ModuleID(), module.CapabilitySpec{Title: "新建页面", Effect: "write"},
		func(_ context.Context, _ broker.Caller, req pageReq) (pageRes, error) {
			return pageRes{ID: "page:" + req.Title}, nil
		})
}
func (m *pagesMod) Manifest() module.Manifest {
	return module.Manifest{ID: "pages", Title: "Pages", Emits: []module.EventSpec{{Type: "pages.purged"}}}
}
func (m *pagesMod) SyncAdapter() syncer.Adapter { return stubAdapter{mod: "pages"} }
func (m *pagesMod) SyncMeta() syncer.ModuleMeta {
	return syncer.ModuleMeta{Title: "页面", Priority: 30, DefaultEnabled: true}
}
func (m *pagesMod) SyncRefreshEvents() []syncer.RefreshEvent {
	return []syncer.RefreshEvent{{Type: "pages.changed", Summary: "同步更新页面"}}
}

// shelfMod is a sub-module living under the pages feature switch.
type shelfMod struct{ lifecycleCounter }

func (m *shelfMod) ID() string        { return "shelf" }
func (m *shelfMod) Mount(r chi.Router) {
	r.Get("/shelf/ping", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
}
func (m *shelfMod) Close() error      { return nil }
func (m *shelfMod) FeatureID() string { return "pages" }
func (m *shelfMod) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{{ID: "shelf-recent", Title: "最近", Priority: 10}}
}
func (m *shelfMod) Register(h host.Context) error {
	return h.Broker().Provide(h.ModuleID(), module.CapabilitySpec{ID: "pages.shelf_list.v1", Title: "书架"},
		func(context.Context, broker.Caller, json.RawMessage) (any, error) { return []string{}, nil })
}

type memBlobs struct{ be *syncer.MemoryBackend }

func (p memBlobs) ModuleBlobChannel(context.Context, string) (syncer.Backend, []byte, error) {
	return p.be, make([]byte, 32), nil
}

func TestRegisterHostContextAndLateBinding(t *testing.T) {
	blobs := memBlobs{be: syncer.NewMemoryBackend()}
	app, err := New(BrandConfig{AppID: "reg-test", AppName: "RegTest", DefaultAddr: "127.0.0.1:9611", DefaultDataDir: t.TempDir()},
		WithFeatures(
			features.Feature{ID: "reader", Title: "Reader", DefaultEnabled: true},
			features.Feature{ID: "pages", Title: "Pages", DefaultEnabled: true}),
		WithProxyResolver(func(context.Context) (string, error) { return "http://proxy:1", nil }),
		WithBlobChannelProvider(blobs),
		WithDeviceInfoProvider(func() (string, string) { return "dev-1", "laptop" }))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	reader, pages, shelf := &readerMod{}, &pagesMod{}, &shelfMod{}
	if err := app.Register(reader, pages, shelf); err != nil {
		t.Fatal(err)
	}
	if reader.h == nil || reader.h.ModuleID() != "reader" {
		t.Fatal("Registrar did not receive its host context")
	}
	if p, _ := reader.h.ProxyResolver()(context.Background()); p != "http://proxy:1" {
		t.Fatalf("proxy resolver: %q", p)
	}
	if id, name := reader.h.DeviceInfo(); id != "dev-1" || name != "laptop" {
		t.Fatalf("device info: %q %q", id, name)
	}
	bs, err := reader.h.BlobChannel(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := bs.Put(context.Background(), "blobs/reader/x", []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if got, err := bs.Get(context.Background(), "blobs/reader/x"); err != nil || string(got) != "hello" {
		t.Fatalf("sealed roundtrip: %q %v", got, err)
	}
	if raw, _ := blobs.be.Get(context.Background(), "blobs/reader/x"); strings.Contains(string(raw), "hello") {
		t.Fatal("blob stored unsealed")
	}

	// The consumer was registered before the provider: the call binds late.
	app.BuildHandler()
	if id, err := reader.saveAsPage("t"); err != nil || id != "page:t" {
		t.Fatalf("late-bound invoke: %q %v", id, err)
	}

	// Sub-module follows its parent's switch: gating, routes, broker availability, lifecycle.
	ping := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		app.BuildHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9611/api/shelf/ping", nil))
		return rec
	}
	if rec := ping(); rec.Code != http.StatusNoContent {
		t.Fatalf("shelf route with pages on: %d %s", rec.Code, rec.Body.String())
	}
	if app.FeatureOf("shelf") != "pages" {
		t.Fatalf("feature of shelf: %q", app.FeatureOf("shelf"))
	}
	if !app.ModuleEnabled("shelf") || !broker.Available(app.Broker(), "pages.shelf_list.v1") {
		t.Fatal("shelf should be enabled")
	}
	if err := app.Features().Set("pages", false); err != nil {
		t.Fatal(err)
	}
	if app.ModuleEnabled("shelf") || broker.Available(app.Broker(), "pages.shelf_list.v1") || pagesCreate.Available(app.Broker()) {
		t.Fatal("shelf and pages capabilities should follow the pages switch")
	}
	if _, err := reader.saveAsPage("t"); !broker.IsUnavailable(err) {
		t.Fatalf("disabled provider: %v", err)
	}
	if rec := ping(); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"module":"pages"`) {
		t.Fatalf("shelf route with pages off: %d %s", rec.Code, rec.Body.String())
	}
	if _, stops := shelf.counts(); stops != 1 {
		t.Fatalf("shelf lifecycle not bound to the pages feature: stops=%d", stops)
	}
	if _, stops := pages.counts(); stops != 1 {
		t.Fatalf("pages lifecycle: stops=%d", stops)
	}

	// Home blocks default to the module's feature switch.
	blocks := app.HomeBlocks()
	if len(blocks) != 1 || blocks[0].FeatureID != "pages" {
		t.Fatalf("home blocks: %+v", blocks)
	}

	// Sync modules carry declared metadata and refresh events.
	sms := app.SyncModules()
	if len(sms) != 1 || sms[0].Meta == nil || sms[0].Meta.ID != "pages" || sms[0].Meta.Priority != 30 || len(sms[0].Refresh) != 1 {
		t.Fatalf("sync modules: %+v", sms)
	}

	if problems := app.ValidateTopology(); len(problems) != 0 {
		t.Fatalf("unexpected topology problems: %v", problems)
	}
}

// The default broker answers from the feature registry before the server is built: a module that is
// switched off must not look available to modules registering (or tests running) at that point.
func TestBrokerFollowsFeaturesBeforeServer(t *testing.T) {
	app, err := New(BrandConfig{AppID: "reg-early", AppName: "RegEarly", DefaultAddr: "127.0.0.1:9612", DefaultDataDir: t.TempDir()},
		WithFeatures(
			features.Feature{ID: "reader", Title: "Reader", DefaultEnabled: true},
			features.Feature{ID: "pages", Title: "Pages", DefaultEnabled: true}))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	reader, pages := &readerMod{}, &pagesMod{}
	if err := app.Register(reader, pages); err != nil {
		t.Fatal(err)
	}
	if !pagesCreate.Available(app.Broker()) {
		t.Fatal("pages.create.v1 should be available while pages is on")
	}
	if err := app.Features().Set("pages", false); err != nil {
		t.Fatal(err)
	}
	if pagesCreate.Available(app.Broker()) {
		t.Fatal("pages.create.v1 still available with pages off before the server was built")
	}
	if _, err := reader.saveAsPage("t"); !broker.IsUnavailable(err) {
		t.Fatalf("disabled provider before server: %v", err)
	}
}

func TestSyncRefreshEventsPublishedAfterMerge(t *testing.T) {
	app, err := New(BrandConfig{AppID: "refresh-test", AppName: "RefreshTest", DefaultAddr: "127.0.0.1:9612", DefaultDataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.Register(&pagesMod{}); err != nil {
		t.Fatal(err)
	}
	if eng := app.Sync(); eng == nil || eng.ModuleMeta("pages").Title != "页面" {
		t.Fatalf("engine did not take the module's sync metadata")
	}
	got := make(chan events.Event, 4)
	app.Bus().Tap(func(ev events.Event) {
		if ev.Type == "pages.changed" {
			got <- ev
		}
	})
	app.publishSyncNotice(syncer.Notice{Kind: syncer.NoticeModuleChanged, Module: "pages"})
	select {
	case ev := <-got:
		if ev.Summary != "同步更新页面" {
			t.Fatalf("refresh event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("refresh event not published")
	}
}

// badMod declares everything the topology check must catch.
type badMod struct{}

func (badMod) ID() string       { return "bad" }
func (badMod) Mount(chi.Router) {}
func (badMod) Close() error     { return nil }
func (badMod) Manifest() module.Manifest {
	return module.Manifest{ID: "bad",
		Consumes:   []module.ConsumedCapability{{ID: "ghost.thing.v1"}, {ID: "ghost.maybe.v1", Optional: true}, {ID: "not an id"}},
		Subscribes: []string{"bad.gone", "ghost.gone"},
		Emits:      []module.EventSpec{{Type: "Bad Event"}}}
}
func (badMod) Register(h host.Context) error {
	_ = h.Broker().Provide("bad", module.CapabilitySpec{ID: "other.steal.v1"}, func(context.Context, broker.Caller, json.RawMessage) (any, error) { return nil, nil })
	return h.Broker().ContributeExtension("bad", "nobody.items.v1", func(context.Context, broker.Caller, json.RawMessage) (any, error) { return nil, nil })
}

func TestValidateTopologyReportsProblems(t *testing.T) {
	app, err := New(BrandConfig{AppID: "topo-test", AppName: "TopoTest", DefaultAddr: "127.0.0.1:9613", DefaultDataDir: t.TempDir()}, WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.Register(badMod{}); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(app.ValidateTopology(), "\n")
	for _, want := range []string{
		"bad consumes unregistered capability ghost.thing.v1",
		`bad consumes malformed capability id "not an id"`,
		"bad subscribes to bad.gone, which no module emits",
		`bad emits malformed event type "Bad Event"`,
		"capability other.steal.v1 is provided by bad outside its namespace",
		"extension point nobody.items.v1 has contributions (bad) but no owner",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing problem %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "ghost.gone") {
		t.Errorf("subscription to an absent module reported: %s", got)
	}
	if strings.Contains(got, "ghost.maybe.v1") {
		t.Errorf("optional consumption reported: %s", got)
	}

	// Without a sync engine or provider the blob channel explains itself.
	h := app.HostContext("bad")
	if _, err := h.BlobChannel(context.Background(), ""); err == nil {
		t.Fatal("blob channel without sync should fail")
	}
	if h.BlobChannelHint("") == "" {
		t.Fatal("blob channel hint should explain")
	}
}

func TestRegisterExtensionPointsFromManifest(t *testing.T) {
	app, err := New(BrandConfig{AppID: "ext-pt-test", AppName: "ExtPt", DefaultAddr: "127.0.0.1:9614", DefaultDataDir: t.TempDir()}, WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	owner := &manifestMod{id: "planner", man: module.Manifest{ID: "planner",
		ExtensionPoints: []module.ExtensionPointSpec{{ID: "planner.items.v1", Title: "条目"}}}}
	if err := app.Register(owner); err != nil {
		t.Fatal(err)
	}
	pts := app.Broker().ListExtensionPoints()
	if len(pts) != 1 || pts[0].OwnerID != "planner" || !pts[0].Registered {
		t.Fatalf("extension points: %+v", pts)
	}
	bad := &manifestMod{id: "x", man: module.Manifest{ID: "x", ExtensionPoints: []module.ExtensionPointSpec{{ID: "nope"}}}}
	if err := app.Register(bad); err == nil {
		t.Fatal("invalid extension point id accepted")
	}
}

type manifestMod struct {
	id  string
	man module.Manifest
}

func (m *manifestMod) ID() string                { return m.id }
func (m *manifestMod) Mount(chi.Router)          {}
func (m *manifestMod) Close() error              { return nil }
func (m *manifestMod) Manifest() module.Manifest { return m.man }

// prefMod contributes one singleton to the shared "preferences" module.
type prefMod struct{}

func (prefMod) ID() string       { return "prefmod" }
func (prefMod) Mount(chi.Router) {}
func (prefMod) Close() error     { return nil }
func (prefMod) PrefSpecs() []syncer.PrefEntitySpec {
	return []syncer.PrefEntitySpec{{ID: "prefmod_settings", Label: "设置", Order: 55,
		Export: func(syncer.ExportOpts) (any, bool, error) { return map[string]int{"n": 1}, true, nil },
		Apply:  func(json.RawMessage, syncer.ApplyOpts) (bool, error) { return true, nil },
	}}
}

func TestRegisterCollectsPrefSpecs(t *testing.T) {
	app, err := New(BrandConfig{AppID: "pref-test", AppName: "PrefTest", DefaultAddr: "127.0.0.1:9614", DefaultDataDir: t.TempDir()}, WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.Register(prefMod{}); err != nil {
		t.Fatal(err)
	}
	if got := app.PrefSpecs(); len(got) != 1 || got[0].ID != "prefmod_settings" {
		t.Fatalf("PrefSpecs = %+v", got)
	}
	var order []string
	for _, sp := range app.Preferences().Specs() {
		order = append(order, sp.ID)
	}
	// Sorted by Order between the kernel's layout (70) and anything below 55.
	joined := strings.Join(order, ",")
	if !strings.Contains(joined, "prefmod_settings,workbench_layout") {
		t.Fatalf("preferences specs order: %s", joined)
	}
}

// followerMod implements module.FeatureFollower: its lifecycle follows "pages" while its HTTP
// routes, Broker capabilities and manifest stay ungated.
type followerMod struct{ lifecycleCounter }

func (m *followerMod) ID() string                 { return "infra" }
func (m *followerMod) Close() error               { return nil }
func (m *followerMod) LifecycleFeatureID() string { return "pages" }
func (m *followerMod) Mount(r chi.Router) {
	r.Get("/infra/ping", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
}
func (m *followerMod) Register(h host.Context) error {
	return h.Broker().Provide(h.ModuleID(), module.CapabilitySpec{ID: "infra.lookup.v1", Title: "查询"},
		func(context.Context, broker.Caller, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil })
}

// residentMod implements module.Starter (no Stop): started once when the App runs, in registration order.
type residentMod struct {
	id     string
	mu     *sync.Mutex
	order  *[]string
	starts int
}

func (m *residentMod) ID() string       { return m.id }
func (m *residentMod) Mount(chi.Router) {}
func (m *residentMod) Close() error     { return nil }
func (m *residentMod) Start() {
	m.mu.Lock()
	m.starts++
	*m.order = append(*m.order, m.id)
	m.mu.Unlock()
}

func TestFeatureFollowerAndResidentStarterLifecycle(t *testing.T) {
	app, err := New(BrandConfig{AppID: "follow-test", AppName: "FollowTest", DefaultAddr: "127.0.0.1:0", DefaultDataDir: t.TempDir()},
		WithoutSync(), WithoutExtensions(),
		WithFeatures(
			features.Feature{ID: "pages", Title: "Pages", DefaultEnabled: true},
			features.Feature{ID: "optional", Title: "Optional", DefaultEnabled: false},
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	var orderMu sync.Mutex
	var startOrder []string
	resA := &residentMod{id: "res-a", mu: &orderMu, order: &startOrder}
	resB := &residentMod{id: "res-b", mu: &orderMu, order: &startOrder}
	pages := &pagesMod{}
	follower := &followerMod{}
	optMod := &struct {
		manifestMod
		lifecycleCounter
	}{manifestMod: manifestMod{id: "optional", man: module.Manifest{ID: "optional", Title: "Optional"}}}

	if err := app.Register(resA, pages, follower, optMod, resB); err != nil {
		t.Fatal(err)
	}

	// BuildHandler binds FeatureFollower lifecycle to "pages" without gating its routes/capabilities.
	h := app.BuildHandler()
	if app.FeatureOf("infra") != "infra" {
		t.Fatalf("FeatureOf(infra) = %q, want infra (not gated by FeatureBinder)", app.FeatureOf("infra"))
	}
	if module.LifecycleFeatureOf(follower) != "pages" {
		t.Fatalf("LifecycleFeatureOf(infra) = %q, want pages", module.LifecycleFeatureOf(follower))
	}

	// Run starts resident Starters in registration order and enabled Lifecycles (each once), skipping disabled ones.
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	app.opts.startupLog = func(string) { close(ready) }
	runErr := make(chan error, 1)
	go func() { runErr <- app.Run(ctx) }()
	<-ready

	orderMu.Lock()
	gotOrder := strings.Join(startOrder, ",")
	startsA, startsB := resA.starts, resB.starts
	orderMu.Unlock()
	if gotOrder != "res-a,res-b" || startsA != 1 || startsB != 1 {
		t.Fatalf("resident starts: order=%q startsA=%d startsB=%d", gotOrder, startsA, startsB)
	}
	if s, _ := pages.counts(); s != 1 {
		t.Fatalf("pages starts = %d, want 1", s)
	}
	if s, _ := follower.counts(); s != 1 {
		t.Fatalf("follower starts = %d, want 1", s)
	}
	if s, _ := optMod.counts(); s != 0 {
		t.Fatalf("disabled optional module starts = %d, want 0", s)
	}

	// Turning "pages" OFF stops both pages and follower, while follower's HTTP route, Broker
	// capability, and /api/modules manifest remain available.
	if err := app.Features().Set("pages", false); err != nil {
		t.Fatal(err)
	}
	if _, stops := follower.counts(); stops != 1 {
		t.Fatalf("follower stops after pages off = %d, want 1", stops)
	}
	if !app.ModuleEnabled("infra") || !broker.Available(app.Broker(), "infra.lookup.v1") {
		t.Fatal("FeatureFollower capability should stay available when parent feature is off")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/infra/ping", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("FeatureFollower route with pages off = %d, want 204", rec.Code)
	}
	modRec := httptest.NewRecorder()
	h.ServeHTTP(modRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/modules", nil))
	var list struct {
		Manifests []module.Manifest `json:"manifests"`
	}
	_ = json.Unmarshal(modRec.Body.Bytes(), &list)
	for _, man := range list.Manifests {
		if man.ID == "infra" && !man.Enabled {
			t.Fatalf("FeatureFollower manifest disabled when pages off: %+v", man)
		}
	}

	// Turning "pages" back ON restarts follower; toggling optional ON starts it.
	if err := app.Features().Set("pages", true); err != nil {
		t.Fatal(err)
	}
	if s, _ := follower.counts(); s != 2 {
		t.Fatalf("follower starts after pages back on = %d, want 2", s)
	}
	if err := app.Features().Set("optional", true); err != nil {
		t.Fatal(err)
	}
	if s, _ := optMod.counts(); s != 1 {
		t.Fatalf("optional starts after toggle on = %d, want 1", s)
	}

	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not exit on cancel")
	}
}

func TestFeatureFollowerSkippedWhenParentDisabledAtStartup(t *testing.T) {
	app, err := New(BrandConfig{AppID: "follow-off", AppName: "FollowOff", DefaultAddr: "127.0.0.1:0", DefaultDataDir: t.TempDir()},
		WithoutSync(), WithoutExtensions(),
		WithFeatures(features.Feature{ID: "pages", Title: "Pages", DefaultEnabled: false}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	follower := &followerMod{}
	if err := app.Register(follower); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	app.opts.startupLog = func(string) { cancel() }
	if err := app.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if s, _ := follower.counts(); s != 0 {
		t.Fatalf("follower started %d times when parent feature disabled at startup, want 0", s)
	}
}
