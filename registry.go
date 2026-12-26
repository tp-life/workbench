package workbench

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/apitokens"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/features"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/objstore"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
	"github.com/tp-life/workbench/workspace"
)

// WithProxyResolver sets the outbound proxy resolver handed to modules (host.Context.ProxyResolver).
func WithProxyResolver(fn func(context.Context) (string, error)) Option {
	return func(o *options) { o.proxyResolver = fn }
}

// WithBlobChannelProvider sets the encrypted blob channel modules open through
// host.Context.BlobChannel (default: the App's own sync engine; required with WithoutSync).
func WithBlobChannelProvider(p syncer.BlobChannelProvider) Option {
	return func(o *options) { o.blobProvider = p }
}

// WithDeviceInfoProvider sets how modules learn this device's ID and name (default: the sync
// settings' device ID and name, falling back to the host name).
func WithDeviceInfoProvider(fn func() (id, name string)) Option {
	return func(o *options) { o.deviceInfo = fn }
}

// SyncModule is what App.Register collected from one module for multi-device sync.
type SyncModule struct {
	ModuleID string
	Adapter  syncer.Adapter
	// Meta is the module's own metadata (syncer.MetaProvider), nil when it declares none.
	Meta *syncer.ModuleMeta
	// Refresh lists the events to publish after remote changes were merged into the module.
	Refresh []syncer.RefreshEvent
}

// ErrUndeclaredHostRequirement is returned when a module accesses an optional/privileged host
// service or capability without declaring it in Manifest.RequiresHost under DeclarationEnforce.
var ErrUndeclaredHostRequirement = errors.New("ERR_UNDECLARED_HOST_REQUIREMENT")

// registry holds what App.Register collects from modules.
type registry struct {
	mu           sync.RWMutex
	featureOf    map[string]string
	manifests    map[string]module.Manifest
	declaredCaps map[string]map[string]bool
	consumedCaps map[string]map[string]bool
	hostReqs     map[string]map[string]bool
	order        []string
	sync         []SyncModule
	prefs        []syncer.PrefEntitySpec
}

func (r *registry) setFeature(m module.Module) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.featureOf == nil {
		r.featureOf = map[string]string{}
		r.manifests = map[string]module.Manifest{}
		r.declaredCaps = map[string]map[string]bool{}
		r.consumedCaps = map[string]map[string]bool{}
		r.hostReqs = map[string]map[string]bool{}
	}
	r.featureOf[m.ID()] = module.FeatureOf(m)
}

func (r *registry) add(m module.Module, man module.Manifest, recordRaw bool) {
	r.setFeature(m)
	r.mu.Lock()
	defer r.mu.Unlock()
	id := m.ID()
	if _, seen := r.manifests[id]; !seen {
		r.order = append(r.order, id)
	}
	r.manifests[id] = man
	if recordRaw {
		dc := make(map[string]bool, len(man.Capabilities))
		for _, c := range man.Capabilities {
			if c.ID != "" {
				dc[c.ID] = true
			}
		}
		r.declaredCaps[id] = dc
		cc := make(map[string]bool, len(man.Consumes))
		for _, c := range man.Consumes {
			if c.ID != "" {
				cc[c.ID] = true
			}
		}
		r.consumedCaps[id] = cc
		hr := make(map[string]bool, len(man.RequiresHost))
		for _, h := range man.RequiresHost {
			if h.Kind != "" && h.Name != "" {
				hr[h.Kind+":"+h.Name] = true
			}
		}
		r.hostReqs[id] = hr
	}
}

func (r *registry) hasModule(id string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.manifests[id]
	return ok
}

func (r *registry) hasConsumed(moduleID, capabilityID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.consumedCaps[moduleID][capabilityID]
}

func (r *registry) hasHostReq(moduleID, kind, name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.hostReqs[moduleID][kind+":"+name]
}

func (r *registry) feature(id string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if f, ok := r.featureOf[id]; ok {
		return f
	}
	return id
}

// registerOne runs the self-registration contract for one module: migrations, manifest
// declarations (slots, slot items, consumed capabilities, extension points), host.Registrar,
// introspected Surface (routes, tables, sync), and sync adapter/metadata collection.
func (a *App) registerOne(m module.Module) error {
	if mig, ok := m.(module.Migrator); ok && !a.opts.hostSchema {
		if err := a.store.MigrateModule(m.ID(), mig.Migrations()); err != nil {
			return err
		}
	}
	// Read the manifest before Register so HostContext and Broker know declared dependencies.
	man := module.Describe(m)
	a.reg.add(m, man, true)

	for _, sl := range man.Slots {
		a.broker.RegisterSlot(m.ID(), sl)
	}
	for _, item := range man.SlotItems {
		a.broker.ContributeSlot(m.ID(), item)
	}
	for _, c := range man.Consumes {
		a.broker.DeclareConsumer(m.ID(), c.ID)
	}
	for _, ep := range man.ExtensionPoints {
		if err := a.broker.RegisterExtensionPoint(m.ID(), ep); err != nil {
			return fmt.Errorf("module %s: %w", m.ID(), err)
		}
	}

	if r, ok := m.(host.Registrar); ok {
		if err := r.Register(a.HostContext(m.ID())); err != nil {
			return fmt.Errorf("register module %s: %w", m.ID(), err)
		}
	}

	// Collect introspected Surface (routes, tables, sync) so modules never hand-duplicate them.
	surface := &module.ModuleSurface{}
	if prefixes, count := module.CollectRouteSurface(m.Mount); count > 0 {
		surface.RoutePrefixes = prefixes
		surface.RouteCount = count
	}
	if mig, ok := m.(module.Migrator); ok {
		var mainSQLs, cacheSQLs []string
		for _, item := range mig.Migrations() {
			if item.UpSQL != "" {
				mainSQLs = append(mainSQLs, item.UpSQL)
			}
			if item.CacheUpSQL != "" {
				cacheSQLs = append(cacheSQLs, item.CacheUpSQL)
			}
		}
		surface.MainTables = module.ExtractSQLTables(mainSQLs...)
		surface.CacheTables = module.ExtractSQLTables(cacheSQLs...)
	}

	if sp, ok := m.(syncer.Provider); ok {
		if ad := sp.SyncAdapter(); ad != nil {
			a.syncAdapters = append(a.syncAdapters, ad)
			sm := SyncModule{ModuleID: m.ID(), Adapter: ad}
			syncSurf := &module.SyncSurface{ModuleID: ad.Module()}
			if mp, ok := m.(syncer.MetaProvider); ok {
				meta := mp.SyncMeta()
				meta.ID = ad.Module()
				sm.Meta = &meta
				sm.Refresh = mp.SyncRefreshEvents()
				syncSurf.Title = meta.Title
				syncSurf.DefaultOn = meta.DefaultEnabled
				syncSurf.LocalOnly = meta.PerMachine
				syncSurf.HasBlobs = meta.BlobChannel
				for _, ev := range sm.Refresh {
					if ev.Type != "" {
						syncSurf.RefreshEvents = append(syncSurf.RefreshEvents, ev.Type)
					}
				}
			}
			surface.Sync = syncSurf
			a.reg.mu.Lock()
			a.reg.sync = append(a.reg.sync, sm)
			a.reg.mu.Unlock()
		}
	}
	if pp, ok := m.(syncer.PrefProvider); ok {
		if specs := pp.PrefSpecs(); len(specs) > 0 {
			a.reg.mu.Lock()
			a.reg.prefs = append(a.reg.prefs, specs...)
			a.reg.mu.Unlock()
			a.Preferences().Register(specs...)
		}
	}
	if len(surface.RoutePrefixes) > 0 || len(surface.MainTables) > 0 || len(surface.CacheTables) > 0 || surface.Sync != nil {
		man.Surface = surface
	}
	// Enrich Capabilities from Broker when the module has not populated Manifest.Capabilities yet,
	// so GET /api/modules always reports every registered capability.
	if len(man.Capabilities) == 0 && a.broker != nil {
		for _, c := range a.broker.ListCapabilities() {
			if c.ProviderID == m.ID() {
				man.Capabilities = append(man.Capabilities, c.CapabilitySpec)
			}
		}
	}
	a.reg.add(m, man, false)
	a.mods = append(a.mods, m)
	return nil
}

// ModuleEnabled reports whether module id is switched on on this device: its own switch and, for a
// module.FeatureBinder sub-module, its parent feature's switch.
func (a *App) ModuleEnabled(id string) bool {
	check := func(x string) bool {
		if a.server == nil {
			return a.features.Enabled(x)
		}
		return a.server.IsModuleEnabled(x)
	}
	if !check(id) {
		return false
	}
	if f := a.reg.feature(id); f != id {
		return check(f)
	}
	return true
}

// FeatureOf returns the feature switch gating registered module id (its own ID unless it is a
// module.FeatureBinder).
func (a *App) FeatureOf(id string) string { return a.reg.feature(id) }

// Manifest returns the enriched manifest a registered module declared.
func (a *App) Manifest(id string) (module.Manifest, bool) {
	a.reg.mu.RLock()
	defer a.reg.mu.RUnlock()
	m, ok := a.reg.manifests[id]
	return m, ok
}

// Manifests returns every registered module's enriched manifest in registration order.
func (a *App) Manifests() []module.Manifest {
	a.reg.mu.RLock()
	defer a.reg.mu.RUnlock()
	out := make([]module.Manifest, 0, len(a.reg.order))
	for _, id := range a.reg.order {
		if m, ok := a.reg.manifests[id]; ok {
			out = append(out, m)
		}
	}
	return out
}

func (a *App) enrichManifest(m module.Module, fallback module.Manifest) module.Manifest {
	if enriched, ok := a.Manifest(m.ID()); ok {
		return enriched
	}
	return fallback
}

func (a *App) isDeclaredConsumer(callerID, capabilityID string) bool {
	if !a.reg.hasModule(callerID) {
		return true // host or test caller outside registered modules
	}
	return a.reg.hasConsumed(callerID, capabilityID)
}

// SyncModules returns every sync adapter collected by Register with the module's declared
// metadata and refresh events, in registration order. Hosts running their own engine
// (WithoutSync) register these instead of a hand-written list.
func (a *App) SyncModules() []SyncModule {
	a.reg.mu.RLock()
	defer a.reg.mu.RUnlock()
	return append([]SyncModule(nil), a.reg.sync...)
}

// PrefSpecs returns the preference specs registered modules contributed (syncer.PrefProvider), in
// registration order. The App's own Preferences adapter already carries them; hosts running their
// own engine (WithoutSync) register them on their preferences adapter.
func (a *App) PrefSpecs() []syncer.PrefEntitySpec {
	a.reg.mu.RLock()
	defer a.reg.mu.RUnlock()
	return append([]syncer.PrefEntitySpec(nil), a.reg.prefs...)
}

// SyncRefreshEvents returns the refresh events declared for sync module syncModuleID.
func (a *App) SyncRefreshEvents(syncModuleID string) []syncer.RefreshEvent {
	a.reg.mu.RLock()
	defer a.reg.mu.RUnlock()
	for _, sm := range a.reg.sync {
		if sm.Adapter.Module() == syncModuleID {
			return append([]syncer.RefreshEvent(nil), sm.Refresh...)
		}
	}
	return nil
}

// PublishSyncRefresh publishes syncModuleID's declared refresh events on bus (source src).
func PublishSyncRefresh(bus *events.Bus, src string, refresh []syncer.RefreshEvent) {
	if bus == nil {
		return
	}
	for _, ev := range refresh {
		bus.Publish(events.Event{Type: ev.Type, Source: src, Summary: ev.Summary, Payload: ev.Payload})
	}
}

// HomeCatalog aggregates systemBlocks and every registered module's home blocks (feature IDs
// default to the module's feature switch).
func (a *App) HomeCatalog(systemBlocks []module.HomeBlockSpec) workspace.CatalogBundle {
	contributors := make([]any, 0, len(a.mods))
	for _, m := range a.mods {
		if _, ok := m.(module.HomeContributor); ok {
			contributors = append(contributors, m)
		}
	}
	return workspace.CollectHomeCatalog(systemBlocks, contributors...)
}

// HomeBlocks returns the home blocks of every registered module, in registration order.
func (a *App) HomeBlocks() []module.HomeBlockSpec {
	return a.HomeCatalog(nil).Specs
}

// kernelEvents are event types the kernel itself publishes; modules may subscribe to them.
var kernelEvents = []string{
	events.TypeTaskStarted, events.TypeTaskProgress, events.TypeTaskFinished,
	events.TypePluginsChanged, events.TypePluginsKVChanged, events.TypeModuleDataChanged,
	events.TypePluginNotify, events.TypePluginActivity, events.TypeConnectorsChanged,
	events.TypeConnectorStatus, events.TypeFeaturesChanged, events.TypeSyncStatus,
	events.TypeSyncConflict, events.TypeSyncPending, events.TypeSyncModuleChanged,
	"preferences.changed",
}

// ValidateTopology checks the registered modules' declarations against each other and returns one
// line per problem (nil when consistent): malformed or unregistered consumed capabilities,
// capabilities outside their provider's namespace, malformed event types, subscriptions nobody
// emits, and extension contributions to undeclared points. Run it in integration tests once every
// module is registered.
//
// A subscription to an event of a module this host does not register (the event type's prefix
// names neither a registered module nor its feature) is dormant, like an optional consumed
// capability, and not reported: modules may listen to siblings a distribution leaves out.
func (a *App) ValidateTopology() []string {
	var problems []string
	a.reg.mu.RLock()
	order := append([]string(nil), a.reg.order...)
	mans := make(map[string]module.Manifest, len(a.reg.manifests))
	for k, v := range a.reg.manifests {
		mans[k] = v
	}
	featureOf := make(map[string]string, len(a.reg.featureOf))
	for k, v := range a.reg.featureOf {
		featureOf[k] = v
	}
	declaredCaps := make(map[string]map[string]bool, len(a.reg.declaredCaps))
	for k, v := range a.reg.declaredCaps {
		cp := make(map[string]bool, len(v))
		for id := range v {
			cp[id] = true
		}
		declaredCaps[k] = cp
	}
	a.reg.mu.RUnlock()

	present := map[string]bool{} // module IDs and their features: owners of event type prefixes
	for _, id := range order {
		present[id] = true
		if f := featureOf[id]; f != "" {
			present[f] = true
		}
	}
	emitted := map[string]bool{}
	for _, t := range kernelEvents {
		emitted[t] = true
	}
	for _, id := range order {
		for _, ev := range mans[id].Emits {
			if !module.ValidEventType(ev.Type) {
				problems = append(problems, fmt.Sprintf("%s emits malformed event type %q", id, ev.Type))
			}
			emitted[ev.Type] = true
		}
	}
	for _, id := range order {
		man := mans[id]
		for _, c := range man.Consumes {
			if !broker.ValidCapabilityID(c.ID) {
				problems = append(problems, fmt.Sprintf("%s consumes malformed capability id %q", id, c.ID))
				continue
			}
			if _, _, _, ok := a.broker.LookupCapability(c.ID); !ok && !c.Optional {
				problems = append(problems, fmt.Sprintf("%s consumes unregistered capability %s", id, c.ID))
			}
		}
		for _, typ := range man.Subscribes {
			if !module.ValidEventType(typ) {
				problems = append(problems, fmt.Sprintf("%s subscribes to malformed event type %q", id, typ))
			} else if owner, _, _ := strings.Cut(typ, "."); !emitted[typ] && present[owner] {
				problems = append(problems, fmt.Sprintf("%s subscribes to %s, which no module emits", id, typ))
			}
		}
	}
	providedBy := map[string]map[string]bool{}
	for _, c := range a.broker.ListCapabilities() {
		prefix, _, _ := strings.Cut(c.ID, ".")
		if _, registered := mans[c.ProviderID]; !registered {
			continue // kernel or host-provided
		}
		if providedBy[c.ProviderID] == nil {
			providedBy[c.ProviderID] = map[string]bool{}
		}
		providedBy[c.ProviderID][c.ID] = true
		if prefix != c.ProviderID && prefix != featureOf[c.ProviderID] {
			problems = append(problems, fmt.Sprintf("capability %s is provided by %s outside its namespace", c.ID, c.ProviderID))
		}
	}
	for _, id := range order {
		decl := declaredCaps[id]
		prov := providedBy[id]
		if len(decl) > 0 {
			for capID := range decl {
				if !prov[capID] {
					problems = append(problems, fmt.Sprintf("%s declares capability %s in Manifest.Capabilities but never provided it on Broker", id, capID))
				}
			}
			for capID := range prov {
				if !decl[capID] {
					problems = append(problems, fmt.Sprintf("%s provides capability %s on Broker without declaring it in Manifest.Capabilities", id, capID))
				}
			}
		} else if a.opts.strictDecl == module.DeclarationEnforce && len(prov) > 0 {
			for capID := range prov {
				problems = append(problems, fmt.Sprintf("%s provides capability %s on Broker without declaring it in Manifest.Capabilities", id, capID))
			}
		}
	}
	registeredPoints := map[string]bool{}
	for _, p := range a.broker.ListExtensionPoints() {
		if p.Registered {
			registeredPoints[p.ID] = true
		} else {
			ids := make([]string, 0, len(p.Contributors))
			for _, c := range p.Contributors {
				ids = append(ids, c.ID)
			}
			problems = append(problems, fmt.Sprintf("extension point %s has contributions (%s) but no owner", p.ID, strings.Join(ids, ", ")))
		}
	}
	for _, id := range order {
		for _, ec := range mans[id].ContributesExtensions {
			if !ec.Optional && !registeredPoints[ec.PointID] {
				problems = append(problems, fmt.Sprintf("%s declares contribution to unregistered extension point %s", id, ec.PointID))
			}
		}
	}
	sort.Strings(problems)
	return problems
}

// HostContext returns the platform-service context for moduleID (what host.Registrar modules
// receive). Hosts may hand it to modules they still construct themselves.
func (a *App) HostContext(moduleID string) host.Context {
	return &hostCtx{app: a, id: moduleID}
}

type hostCtx struct {
	app *App
	id  string
}

var _ host.Context = (*hostCtx)(nil)

func (h *hostCtx) checkHostReq(kind, name string) error {
	mode := h.app.opts.strictDecl
	if mode == module.DeclarationOff || !h.app.reg.hasModule(h.id) {
		return nil
	}
	if h.app.reg.hasHostReq(h.id, kind, name) {
		return nil
	}
	msg := fmt.Sprintf("module %q accessed undeclared host %s %q (add to Manifest.RequiresHost)", h.id, kind, name)
	if mode == module.DeclarationEnforce {
		return fmt.Errorf("%w: %s", ErrUndeclaredHostRequirement, msg)
	}
	log.Printf("workbench: %s", msg)
	return nil
}

func (h *hostCtx) mustHostService(name string) {
	if err := h.checkHostReq("service", name); err != nil {
		panic(err.Error())
	}
}

func (h *hostCtx) ModuleID() string                     { return h.id }
func (h *hostCtx) Broker() *broker.Broker               { return h.app.broker }
func (h *hostCtx) Bus() *events.Bus                     { return h.app.bus }
func (h *hostCtx) Store() *store.Store                  { return h.app.store }
func (h *hostCtx) AI() *ai.Service                      { h.mustHostService("ai"); return h.app.ai }
func (h *hostCtx) Features() *features.Registry         { return h.app.features }
func (h *hostCtx) Capabilities() *features.Capabilities { return h.app.caps }
func (h *hostCtx) Tokens() *apitokens.Service           { h.mustHostService("tokens"); return h.app.tokens }
func (h *hostCtx) DataDir() string                      { return h.app.brand.DataDir }
func (h *hostCtx) ModuleEnabled(id string) bool         { return h.app.ModuleEnabled(id) }
func (h *hostCtx) Go(name string, fn func())            { module.Go(h.id, name, fn) }
func (h *hostCtx) ObjectStore(cfg objstore.Config) (*objstore.Client, error) {
	if err := h.checkHostReq("service", "objstore"); err != nil {
		return nil, err
	}
	return objstore.New(cfg)
}

func (h *hostCtx) ProxyResolver() func(context.Context) (string, error) {
	h.mustHostService("proxy")
	if fn := h.app.opts.proxyResolver; fn != nil {
		return fn
	}
	return func(context.Context) (string, error) { return "", nil }
}

func (h *hostCtx) blobProvider() syncer.BlobChannelProvider {
	if p := h.app.opts.blobProvider; p != nil {
		return p
	}
	if h.app.sync != nil {
		return h.app.sync
	}
	return nil
}

func (h *hostCtx) BlobChannel(ctx context.Context, moduleID string) (*syncer.SealedBlobStore, error) {
	if err := h.checkHostReq("service", "blob_channel"); err != nil {
		return nil, err
	}
	if moduleID == "" {
		moduleID = h.id
	}
	p := h.blobProvider()
	if p == nil {
		return nil, errors.New("多端同步不可用")
	}
	return syncer.OpenSealedBlobStore(ctx, p, moduleID)
}

func (h *hostCtx) BlobChannelHint(moduleID string) string {
	if moduleID == "" {
		moduleID = h.id
	}
	p := h.blobProvider()
	if p == nil {
		return "多端同步不可用"
	}
	if hp, ok := p.(syncer.BlobChannelHinter); ok {
		return hp.ModuleBlobChannelHint(moduleID)
	}
	return ""
}

func (h *hostCtx) DeviceInfo() (string, string) {
	if fn := h.app.opts.deviceInfo; fn != nil {
		return fn()
	}
	var id, name string
	if h.app.store != nil {
		if cfg, err := h.app.store.GetSyncSettings(); err == nil {
			id, name = cfg.DeviceID, cfg.DeviceName
		}
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	return id, name
}
