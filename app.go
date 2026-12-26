package workbench

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/tp-life/workbench/activity"
	"github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/apitokens"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/core"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/datadir"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/extensions"
	"github.com/tp-life/workbench/features"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/moduledata"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
	"github.com/tp-life/workbench/workspace"
)

type Option func(*options)

type options struct {
	parentPID   int
	masterKeyFD int
	extraBlocks []module.HomeBlockSpec
	workspace   func(a *App) module.Module

	// Host-provided services (see WithExistingStore and friends).
	existingStore *store.Store
	bus           *events.Bus
	caps          *features.Capabilities
	activityStore activity.Store
	activityHub   *activity.Hub
	aiService     *ai.Service
	featureReg    *features.Registry
	brokerSvc     *broker.Broker
	auth          core.AuthProvider
	originGuard   func(http.Handler) http.Handler
	healthExt     func(map[string]any)
	idempotency   core.IdempotencyStore
	noRecords     bool
	moduleData    *moduledata.Service
	tokenSvc      *apitokens.Service
	hostLifecycle bool
	hostSchema    bool
	noSettings    bool
	brandOverride func(*ResolvedBrand)
	startupLog    func(setupToken string)
	beforeMigrate func(moduleID string, db *sql.DB) error
	noSync        bool
	syncMeta      []syncer.ModuleMeta
	syncSetup     func(*syncer.Engine)
	activitySetup func(*activity.Hub)
	noAI          bool
	noExtensions  bool
	tokenPrefix   string
	featureCat    []features.Feature
	capRules      []features.CapRule
	proxyResolver func(context.Context) (string, error)
	blobProvider  syncer.BlobChannelProvider
	deviceInfo    func() (id, name string)
	strictDecl    module.DeclarationMode
}

// WithoutSync disables the built-in multi-device sync engine (no /api/sync/* routes, no adapters driven).
func WithoutSync() Option {
	return func(o *options) { o.noSync = true }
}

// WithSyncModuleMeta overrides sync module metadata (title, order, default selection, priority)
// supplied by adapters that implement syncer.Describer.
func WithSyncModuleMeta(meta ...syncer.ModuleMeta) Option {
	return func(o *options) { o.syncMeta = append(o.syncMeta, meta...) }
}

// WithSyncSetup runs fn on the sync engine after adapters are registered and before it starts
// (e.g. to mount extra preview routes or wrap Notify).
func WithSyncSetup(fn func(*syncer.Engine)) Option {
	return func(o *options) { o.syncSetup = fn }
}

// WithBeforeMigrate registers a hook executed right before a module's SQLite migrations run.
func WithBeforeMigrate(fn func(moduleID string, db *sql.DB) error) Option {
	return func(o *options) { o.beforeMigrate = fn }
}

// WithParentPID instructs the host process to shut down gracefully if parentPID exits (used by Tauri desktop shells).
func WithParentPID(pid int) Option {
	return func(o *options) { o.parentPID = pid }
}

// WithMasterKeyFD reads the 32-byte master key from an inherited pipe fd instead of master.key on disk.
func WithMasterKeyFD(fd int) Option {
	return func(o *options) { o.masterKeyFD = fd }
}

// WithExtraHomeBlocks registers declarative home blocks from a distro.json manifest.
// WithTokenPrefix sets the prefix of issued API tokens (default apitokens.DefaultPrefix). Changing it
// later invalidates every issued token.
func WithTokenPrefix(prefix string) Option {
	return func(o *options) { o.tokenPrefix = prefix }
}

// WithFeatures declares per-device module switches (GET/PUT /api/features, persisted machine-local
// in features_local). Modules in the catalog are gated by their switch and their Lifecycle is
// started/stopped on toggle.
func WithFeatures(catalog ...features.Feature) Option {
	return func(o *options) { o.featureCat = append(o.featureCat, catalog...) }
}

// WithCapRules maps /api routes to host capabilities (403 capability_unavailable when missing).
// Modules may also declare rules by implementing CapRuleProvider.
func WithCapRules(rules ...features.CapRule) Option {
	return func(o *options) { o.capRules = append(o.capRules, rules...) }
}

// CapRuleProvider is implemented by modules whose routes need a host capability.
type CapRuleProvider interface {
	CapabilityRules() []features.CapRule
}

// WithoutAI disables the built-in AI service (no /api/ai/* routes, App.AI() returns nil).
func WithoutAI() Option {
	return func(o *options) { o.noAI = true }
}

// WithoutExtensions disables the runtime extension host (frontend plugins and dynamic external
// connectors: no /api/plugins, /api/connectors/dynamic, plugin-host routes, no "plugins" /
// "connectors" sync modules; App.Extensions() returns nil).
func WithoutExtensions() Option {
	return func(o *options) { o.noExtensions = true }
}

// WithActivitySetup customizes the activity hub before it starts (Persist policy, Decorate hook,
// OnChange callback).
func WithActivitySetup(fn func(*activity.Hub)) Option {
	return func(o *options) { o.activitySetup = fn }
}

// WithExistingStore runs the App on a store the host already opened (and owns): the App then takes
// no data-directory lock, loads no master key and never closes the store. The host keeps its own
// bootstrap (lock, key, schema checks) and its own schema version; use WithHealthExtender to report it.
func WithExistingStore(st *store.Store) Option {
	return func(o *options) { o.existingStore = st }
}

// WithBus uses the host's event bus (so services the host built before New share it).
func WithBus(bus *events.Bus) Option {
	return func(o *options) { o.bus = bus }
}

// WithCapabilities uses the host's capability registry (host-specific capabilities and wording).
func WithCapabilities(c *features.Capabilities) Option {
	return func(o *options) { o.caps = c }
}

// WithActivityStore persists the activity feed in the host's table instead of activity_events.
func WithActivityStore(st activity.Store) Option {
	return func(o *options) { o.activityStore = st }
}

// WithActivityHub uses the host's activity hub (built over the same bus); WithActivitySetup and
// WithActivityStore are then ignored.
func WithActivityHub(h *activity.Hub) Option {
	return func(o *options) { o.activityHub = h }
}

// WithAIService uses the host's AI service (e.g. over its own settings storage); the App registers
// it as a module and App.AI() returns it.
func WithAIService(svc *ai.Service) Option {
	return func(o *options) { o.aiService = svc }
}

// WithFeatureRegistry uses the host's per-device feature registry (instead of WithFeatures): the
// core serves /api/features from it and gates modules by it.
func WithFeatureRegistry(reg *features.Registry) Option {
	return func(o *options) { o.featureReg = reg }
}

// WithBroker uses the host's capability broker (e.g. with its own module-enabled mapping and host
// capability checks) instead of a default one.
func WithBroker(b *broker.Broker) Option {
	return func(o *options) { o.brokerSvc = b }
}

// WithAuthProvider replaces the kernel's panel authentication (see core.AuthProvider).
func WithAuthProvider(p core.AuthProvider) Option {
	return func(o *options) { o.auth = p }
}

// WithOriginPolicy replaces the kernel's Host header / same-origin guard (e.g. to admit opaque-origin
// embeds, answer CORS for browser extensions, or word the refusals differently).
func WithOriginPolicy(mw func(http.Handler) http.Handler) Option {
	return func(o *options) { o.originGuard = mw }
}

// WithHealthExtender adjusts the unauthenticated /api/health body.
func WithHealthExtender(fn func(body map[string]any)) Option {
	return func(o *options) { o.healthExt = fn }
}

// WithIdempotencyStore enables the Idempotency-Key middleware on /api with the given store.
func WithIdempotencyStore(st core.IdempotencyStore) Option {
	return func(o *options) { o.idempotency = st }
}

// WithoutKernelRecords drops the structured records and blob API (/module-data/v1, /collections/v1,
// /blobs/v1, and the plugin /db and /blobs routes), for hosts with their own records storage.
func WithoutKernelRecords() Option {
	return func(o *options) { o.noRecords = true }
}

// WithModuleData uses the host's records service (for example one whose Blobs channel is the host's
// own sync engine) for the records and blob routes and the plugin /db and /blobs routes.
func WithModuleData(svc *moduledata.Service) Option {
	return func(o *options) { o.moduleData = svc }
}

// WithTokenService uses the host's scoped API token service (its routes, prefix and self info).
func WithTokenService(svc *apitokens.Service) Option {
	return func(o *options) { o.tokenSvc = svc }
}

// WithHostLifecycle leaves starting and stopping module lifecycles (module.Lifecycle, feature
// bindings, the activity hub) to the host: Run then starts nothing but the HTTP server and sync.
func WithHostLifecycle() Option {
	return func(o *options) { o.hostLifecycle = true }
}

// WithBrandOverrides adjusts the resolved brand after the environment is read, for a host that
// resolves its own configuration (listen address, data directory, profile, exec switch).
func WithBrandOverrides(fn func(*ResolvedBrand)) Option {
	return func(o *options) { o.brandOverride = fn }
}

// WithoutKernelSettings leaves out the kernel's /api/settings (module_settings) and
// /api/modules/{id}/toggle routes, for a host with its own settings and feature switches.
func WithoutKernelSettings() Option {
	return func(o *options) { o.noSettings = true }
}

// WithHostSchema leaves module table migrations to the host (one that migrates its modules as part
// of its own schema): Register then skips module.Migrator.
func WithHostSchema() Option {
	return func(o *options) { o.hostSchema = true }
}

// WithStartupLogger replaces Run's startup log lines; it receives the one-time setup token ("" when
// none is needed).
func WithStartupLogger(fn func(setupToken string)) Option {
	return func(o *options) { o.startupLog = fn }
}

// WithWorkspace replaces the default home engine (workspace.Engine) with the host's own module
// serving /api/workspace/*, typically a workspace.Home with an explicit catalog. The factory runs
// once when the handler is built, after Register, so it can read App.Extensions(), Features(), etc.
func WithWorkspace(factory func(a *App) module.Module) Option {
	return func(o *options) { o.workspace = factory }
}

// WithExtraHomeBlocks registers declarative home blocks from a distro.json manifest.
func WithExtraHomeBlocks(blocks ...module.HomeBlockSpec) Option {
	return func(o *options) { o.extraBlocks = append(o.extraBlocks, blocks...) }
}

// WithStrictDeclarations configures runtime enforcement of module Manifest declarations
// (Consumes, RequiresHost) for compiled modules: DeclarationOff (default), DeclarationWarn,
// or DeclarationEnforce (for dev and integration tests).
func WithStrictDeclarations(mode module.DeclarationMode) Option {
	return func(o *options) { o.strictDecl = mode }
}

// App is an assembled, isolated Workbench Host Kernel instance ready to register modules and serve HTTP.
type App struct {
	closeOnce    sync.Once
	brand        *ResolvedBrand
	dirLock      *datadir.Lock
	cipher       *crypto.Cipher
	store        *store.Store
	bus          *events.Bus
	activity     *activity.Hub
	ai           *ai.Service
	ext          *extensions.Host
	tokens       *apitokens.Service
	caps         *features.Capabilities
	features     *features.Registry
	broker       *broker.Broker
	mods         []module.Module
	syncAdapters []syncer.Adapter
	sync         *syncer.Engine
	prefs        *syncer.PreferencesAdapter
	opts         options
	reg          registry

	server *core.Server
}

// New initializes a branded, directory-locked Workbench application with its own master key and Kernel Store.
func New(cfg BrandConfig, opts ...Option) (*App, error) {
	var o options
	o.masterKeyFD = -1
	for _, fn := range opts {
		fn(&o)
	}

	resolved, err := cfg.Resolve()
	if err != nil {
		return nil, err
	}
	if o.brandOverride != nil {
		o.brandOverride(resolved)
	}

	var (
		lock *datadir.Lock
		cip  *crypto.Cipher
		st   *store.Store
	)
	if o.existingStore != nil {
		st, cip = o.existingStore, o.existingStore.Cipher()
	} else if lock, cip, st, err = openOwnStore(resolved, o); err != nil {
		return nil, err
	}
	if o.beforeMigrate != nil {
		st.SetBeforeMigrate(o.beforeMigrate)
	}

	bus := o.bus
	if bus == nil {
		bus = events.New()
	}
	var actStore activity.Store = activity.NewSQLStore(st.DB())
	if o.activityStore != nil {
		actStore = o.activityStore
	}
	hub := o.activityHub
	if hub == nil {
		hub = activity.New(actStore, bus)
		hub.Decorate = activity.EventFields
		if o.activitySetup != nil {
			o.activitySetup(hub)
		}
	}

	app := &App{
		brand:    resolved,
		dirLock:  lock,
		cipher:   cip,
		store:    st,
		bus:      bus,
		activity: hub,
		opts:     o,
	}
	if o.tokenSvc != nil {
		app.tokens = o.tokenSvc
	} else {
		app.tokens = apitokens.New(st.DB())
		app.tokens.Prefix = o.tokenPrefix
	}
	if err := app.tokens.Migrate(); err != nil {
		_ = app.Close()
		return nil, fmt.Errorf("migrate api tokens: %w", err)
	}
	app.caps = o.caps
	if app.caps == nil {
		app.caps = features.NewCapabilities(resolved.IsServer(), resolved.AllowExec)
	}
	if o.featureReg != nil {
		app.features = o.featureReg
	} else if len(o.featureCat) > 0 {
		app.features = features.New(features.NewKernelLocal(st), bus, o.featureCat...)
	}
	if o.aiService != nil {
		app.ai = o.aiService
		app.mods = append(app.mods, app.ai)
	} else if !o.noAI {
		app.ai = ai.New(ai.NewKernelSettings(st))
		app.mods = append(app.mods, app.ai)
	}
	app.broker = o.brokerSvc
	if app.broker == nil {
		app.broker = newDefaultBroker(app, resolved)
	}
	if !o.noExtensions {
		ext := extensions.New(st, app.broker, bus, resolved.DataDir)
		if err := ext.Migrate(); err != nil {
			_ = app.Close()
			return nil, err
		}
		ext.Plugins.HostVersion = resolved.Version
		if app.ai != nil {
			ext.Plugins.AI = app.ai
		}
		ext.Connectors.PrivateNetAllowed = func() bool { return !resolved.IsServer() || resolved.AllowExec }
		if o.noRecords {
			ext.Data = nil
		} else if o.moduleData != nil {
			ext.Data = o.moduleData
		}
		app.ext = ext
	}
	if app.broker != nil && o.strictDecl != module.DeclarationOff {
		app.broker.SetConsumerCheck(o.strictDecl, app.isDeclaredConsumer)
	}
	return app, nil
}

func newDefaultBroker(app *App, resolved *ResolvedBrand) *broker.Broker {
	return broker.New(
		// Before the server exists (registration, tests) the feature registry still answers.
		app.ModuleEnabled,
		func() bool {
			return !resolved.IsServer() || resolved.AllowExec
		},
	)
}

// openOwnStore takes the data-directory lock, loads the master key and opens the kernel store.
func openOwnStore(resolved *ResolvedBrand, o options) (lock *datadir.Lock, cip *crypto.Cipher, st *store.Store, err error) {
	lock, holder, err := datadir.Acquire(resolved.DataDir, resolved.LockFileName, datadir.Holder{
		AppID:   resolved.AppID,
		PID:     os.Getpid(),
		Addr:    resolved.ListenAddr,
		Version: resolved.Version,
	})
	if errors.Is(err, datadir.ErrLocked) {
		if holder != nil {
			return nil, nil, nil, fmt.Errorf("%w (app=%s, pid=%d, addr=http://%s)", err, resolved.AppID, holder.PID, holder.Addr)
		}
		return nil, nil, nil, err
	}
	if err != nil {
		return nil, nil, nil, fmt.Errorf("lock data dir %s: %w", resolved.DataDir, err)
	}

	if o.masterKeyFD >= 0 {
		key, rerr := readSecretFD(o.masterKeyFD, 32)
		if rerr == nil {
			cip, rerr = crypto.FromKey(key)
			clear(key)
		}
		if rerr != nil {
			lock.Release()
			return nil, nil, nil, fmt.Errorf("read master key from fd %d: %w", o.masterKeyFD, rerr)
		}
	} else {
		cip, err = crypto.LoadOrCreate(resolved.KeyPath)
		if err != nil {
			lock.Release()
			return nil, nil, nil, fmt.Errorf("init master key: %w", err)
		}
	}

	st, err = store.Open(resolved.DBPath, cip)
	if err != nil {
		lock.Release()
		return nil, nil, nil, fmt.Errorf("open kernel store: %w", err)
	}
	return lock, cip, st, nil
}

func (a *App) Brand() *ResolvedBrand   { return a.brand }
func (a *App) DB() *sql.DB             { return a.store.DB() }
func (a *App) Store() *store.Store     { return a.store }
func (a *App) Cipher() *crypto.Cipher  { return a.cipher }
func (a *App) Events() *events.Bus     { return a.bus }
func (a *App) Activity() *activity.Hub { return a.activity }

// Bus returns the event bus shared by the kernel services and modules.
func (a *App) Bus() *events.Bus { return a.bus }

// AI returns the shared AI service (nil with WithoutAI). Register extra providers on it before
// Run, e.g. github.com/tp-life/workbench/ai/anthropic.Register(app.AI()).
func (a *App) AI() *ai.Service { return a.ai }

// Tokens returns the scoped API token service (scopes come from modules implementing
// apitokens.ScopeProvider, or AddScopes/AddRoutes before Run).
func (a *App) Tokens() *apitokens.Service { return a.tokens }

// Capabilities returns the host capability registry; register probes before Run.
func (a *App) Capabilities() *features.Capabilities { return a.caps }

// Features returns the per-device module switch registry (nil without WithFeatures).
func (a *App) Features() *features.Registry { return a.features }

func (a *App) Broker() *broker.Broker     { return a.broker }
func (a *App) Blobs() *moduledata.Service { a.BuildHandler(); return a.server.Blobs }

// Extensions returns the runtime extension host (nil with WithoutExtensions). Configure its
// Plugins / Connectors modules (proxy resolver, local runner, service probes, …) and add host
// routes before Run.
func (a *App) Extensions() *extensions.Host { return a.ext }
func (a *App) SyncAdapters() []syncer.Adapter {
	return append([]syncer.Adapter(nil), a.syncAdapters...)
}

// Sync returns the multi-device sync engine (nil with WithoutSync). It finalizes module
// registration: modules registered afterwards do not take part in sync.
func (a *App) Sync() *syncer.Engine { a.BuildHandler(); return a.sync }

// Register attaches one or more feature modules. For each, in order, it:
//  1. applies the module's SQLite migrations (module.Migrator, unless WithHostSchema);
//  2. calls host.Registrar.Register with the module's host.Context (platform services);
//  3. registers the manifest's slots, slot items, consumed capabilities and extension points on the Broker;
//  4. collects its sync adapter (syncer.Provider) with metadata and refresh events (syncer.MetaProvider),
//     and the preference specs it adds to the shared "preferences" module (syncer.PrefProvider);
//  5. records its feature switch (module.FeatureBinder) for gating, lifecycle binding and home blocks.
//
// Registration order does not matter for cross-module calls: capabilities are looked up when called.
func (a *App) Register(mods ...module.Module) error {
	for _, m := range mods {
		if err := a.registerOne(m); err != nil {
			return err
		}
	}
	return nil
}

// BuildHandler finalizes the Workspace Home Engine and returns the root HTTP handler (useful for httptest).
func (a *App) BuildHandler() http.Handler {
	if a.server == nil {
		var ws module.Module
		if a.opts.workspace != nil {
			ws = a.opts.workspace(a)
		} else {
			eng := workspace.New(a.store, func(id string) bool {
				if a.server == nil {
					return true
				}
				return a.server.IsModuleEnabled(id)
			}, a.mods...)
			if len(a.opts.extraBlocks) > 0 {
				eng.SetExtraBlocks(a.opts.extraBlocks...)
			}
			if a.ext != nil {
				eng.DynamicBlocks = a.ext.VisibleWidgets
				eng.DynamicPages = a.ext.VisiblePages
			}
			ws = eng
		}
		mods := a.mods
		if !a.opts.noSync {
			a.sync = a.newSyncEngine()
			mods = append(append([]module.Module(nil), a.mods...), a.sync)
		}
		srv := core.New(core.BrandInfo{
			AppID:         a.brand.AppID,
			AppName:       a.brand.AppName,
			Tagline:       a.brand.Tagline,
			Version:       a.brand.Version,
			SessionCookie: a.brand.SessionCookie,
			StoragePrefix: a.brand.StoragePrefix,
			SyncPrefix:    a.brand.SyncPrefix,
			PrimaryColor:  a.brand.PrimaryColor,
			DefaultTheme:  a.brand.DefaultTheme,
			LogoSVG:       a.brand.LogoSVG,
			Profile:       a.brand.Profile,
			AllowExec:     a.brand.AllowExec,
			RequireAuth:   a.brand.RequireAuth(),
			DataDir:       a.brand.DataDir,
		}, a.store, a.bus, a.broker, ws, mods...)
		srv.AllowedHosts = a.brand.AllowedHosts
		srv.TrustedProxies = core.ParseTrustedProxies(a.brand.TrustedProxies)
		srv.WebFS = a.brand.WebFS
		srv.Activity = a.activity
		srv.Tokens = a.tokens
		srv.Capabilities = a.caps
		srv.Features = a.features
		srv.Extensions = a.ext
		srv.Auth = a.opts.auth
		srv.OriginGuard = a.opts.originGuard
		srv.HealthExtender = a.opts.healthExt
		srv.ManifestEnricher = a.enrichManifest
		if a.opts.idempotency != nil {
			srv.Idempotency = a.opts.idempotency
		}
		srv.NoSettings = a.opts.noSettings
		if a.opts.noRecords {
			srv.NoRecords, srv.Blobs = true, nil
		} else {
			// One records service serves the panel routes, the plugin /db and /blobs routes, and
			// uploads blob copies through the sync engine.
			switch {
			case a.opts.moduleData != nil:
				srv.Blobs = a.opts.moduleData
			case a.ext != nil && a.ext.Data != nil:
				srv.Blobs = a.ext.Data
			}
			if a.sync != nil && srv.Blobs.Blobs == nil {
				srv.Blobs.Blobs = a.sync
			}
		}
		rules := append([]features.CapRule(nil), a.opts.capRules...)
		for _, m := range a.mods {
			if sp, ok := m.(apitokens.ScopeProvider); ok {
				a.tokens.Register(sp)
			}
			if cp, ok := m.(CapRuleProvider); ok {
				rules = append(rules, cp.CapabilityRules()...)
			}
			if lc, ok := m.(module.Lifecycle); ok && !a.opts.hostLifecycle {
				if fid := module.LifecycleFeatureOf(m); a.features.Has(fid) {
					a.features.Bind(fid, lc)
				}
			}
		}
		srv.APIMiddleware = append(srv.APIMiddleware, features.NewCapGate(a.caps, rules...).Middleware)
		a.server = srv
	}
	return a.server.Router()
}

// lifecycleEnabled reports whether m's background work should start when the App runs:
// m itself is enabled and, for a module.FeatureFollower, the feature its lifecycle follows is too.
func (a *App) lifecycleEnabled(m module.Module) bool {
	if !a.ModuleEnabled(m.ID()) {
		return false
	}
	if fid := module.LifecycleFeatureOf(m); fid != m.ID() {
		return a.ModuleEnabled(fid)
	}
	return true
}

// Run starts active modules, binds the HTTP server, and blocks until ctx is cancelled.
func (a *App) Run(ctx context.Context) error {
	defer a.Close()

	handler := a.BuildHandler()
	if !a.opts.hostLifecycle {
		for _, m := range a.mods {
			if !a.lifecycleEnabled(m) {
				continue
			}
			if st, ok := m.(module.Starter); ok {
				st.Start()
			}
		}
		a.activity.Start()
	}
	if a.ext != nil {
		a.ext.Start()
	}
	if a.sync != nil {
		a.sync.Start()
	}

	setupTok := a.server.PrepareSetup()
	if a.opts.startupLog == nil && setupTok != "" {
		log.Printf("[%s] 尚未设置访问口令，首次登录请使用一次性初始化令牌：%s", a.brand.AppName, setupTok)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if a.opts.parentPID > 0 {
		go watchParentPID(runCtx, a.opts.parentPID, cancel)
	}

	httpServer := &http.Server{
		Addr:              a.brand.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
	}
	httpServer.RegisterOnShutdown(func() {
		// End event streams first so a graceful shutdown does not wait for long-lived SSE requests.
		_ = a.activity.Close()
		a.bus.Close()
	})

	go func() {
		<-runCtx.Done()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		_ = httpServer.Shutdown(shutCtx)
	}()

	if a.opts.startupLog != nil {
		a.opts.startupLog(setupTok)
	} else {
		log.Printf("%s (%s) %s 已启动 -> http://%s (数据目录: %s, 运行画像: %s)",
			a.brand.AppName, a.brand.AppID, a.brand.Version, a.brand.ListenAddr, a.brand.DataDir, a.brand.Profile)
	}

	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Close releases all module resources, closes the SSE bus and SQLite DB, and unlocks the data directory.
func (a *App) Close() error {
	var err error
	a.closeOnce.Do(func() { err = a.close() })
	return err
}

func (a *App) close() error {
	if a.server != nil {
		a.server.Close()
	}
	if a.activity != nil {
		_ = a.activity.Close()
	}
	if a.bus != nil {
		a.bus.Close()
	}
	var err error
	if a.store != nil && a.opts.existingStore == nil {
		err = a.store.Close()
	}
	a.store = nil
	if a.dirLock != nil {
		a.dirLock.Release()
		a.dirLock = nil
	}
	return err
}

func watchParentPID(ctx context.Context, pid int, stop context.CancelFunc) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		if os.Getppid() != pid {
			stop()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func readSecretFD(fd, max int) ([]byte, error) {
	f := os.NewFile(uintptr(fd), "secret-fd")
	if f == nil {
		return nil, fmt.Errorf("invalid fd %d", fd)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > max {
		clear(data)
		return nil, fmt.Errorf("secret exceeds %d bytes", max)
	}
	return data, nil
}
