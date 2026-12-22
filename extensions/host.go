// Package extensions is the kernel's default system module for runtime extensions: frontend ESM
// plugins (extensions/plugins) and dynamic external connectors (extensions/connectors), with their
// storage on the kernel database, Tier 2 structured collections on the kernel module_data store,
// and the "plugins" / "connectors" sync adapters.
package extensions

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"github.com/go-chi/chi/v5"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/extensions/connectors"
	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/moduledata"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// Host bundles the plugin and connector hosts. Configure Plugins / Connectors (AI, proxy, private
// network gate, local runner, …) before the router is built.
type Host struct {
	Plugins    *plugins.Module
	Connectors *connectors.Module
	// Data serves the plugin /db and /blobs routes (New sets a default; an app shares its own, and
	// nil leaves those routes answering 503).
	Data *moduledata.Service

	st         *store.Store
	pluginSQL  *plugins.SQLStore
	connSQL    *connectors.SQLStore
	pluginsDir string
}

var (
	_ module.Module      = (*Host)(nil)
	_ module.Describer   = (*Host)(nil)
	_ module.RootMounter = (*Host)(nil)
)

// New creates the extension host on the kernel store; plugin packages live under
// <dataDir>/plugins. Migration errors are returned by Err.
func New(st *store.Store, brk *broker.Broker, bus *events.Bus, dataDir string) *Host {
	record := func(mod, et, id string, deleted bool) { _ = st.RecordSyncChange(mod, et, id, deleted) }
	h := &Host{st: st}
	h.pluginSQL = plugins.NewSQLStore(st.DB(), st.Cipher(), record)
	h.connSQL = connectors.NewSQLStore(st.DB(), st.Cipher(), record)
	h.pluginSQL.NotFound, h.connSQL.NotFound = store.ErrNotFound, store.ErrNotFound

	h.pluginsDir = filepath.Join(dataDir, "plugins")
	if dataDir == "" {
		h.pluginsDir = filepath.Join(os.TempDir(), "workbench-plugins")
	}
	h.Plugins = plugins.New(h.pluginSQL, h.pluginsDir)
	h.Plugins.Events = bus
	h.Plugins.Broker = brk
	h.Plugins.OnPurgeData = st.PurgeModuleRecords
	h.Data = moduledata.New(st, dataDir)
	h.Data.Events = bus
	h.Plugins.AddHostRoutes(DataRoutes(func() *moduledata.Service { return h.Data })...)

	h.Connectors = connectors.New(connectors.StoreWith(h.connSQL, func(id string) bool {
		_, err := h.pluginSQL.GetPlugin(id)
		return err == nil
	}), bus)
	h.Connectors.Host = h.Plugins
	h.Connectors.Releases = h.Plugins
	return h
}

// Migrate creates (or upgrades from v0.1.0) the plugin and connector tables.
func (h *Host) Migrate() error {
	if err := h.pluginSQL.Migrate(); err != nil {
		return err
	}
	return h.connSQL.Migrate()
}

// PluginStore / ConnectorStore are the SQL stores on the kernel database.
func (h *Host) PluginStore() *plugins.SQLStore       { return h.pluginSQL }
func (h *Host) ConnectorStore() *connectors.SQLStore { return h.connSQL }

// SyncAdapters are the "plugins" and "connectors" adapters for the sync engine.
func (h *Host) SyncAdapters() []syncer.Adapter {
	return []syncer.Adapter{
		plugins.NewSyncAdapter(h.pluginSQL, h.st.SyncTables),
		connectors.NewSyncAdapter(h.connSQL, h.st.SyncTables).WithDataBridge(h.Connectors),
	}
}

func (h *Host) ID() string { return "extensions" }

func (h *Host) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              h.ID(),
		Title:           "运行时插件与外部连接器宿主",
		Description:     "ESM 插件沙箱托管、权限门控网关与外部进程连接器桥接底座",
		Kind:            module.KindSystem,
		Enabled:         true,
		State:           "ok",
	}
}

// Start runs the plugin task janitor and connector health checks.
func (h *Host) Start() {
	h.Plugins.Start()
	h.Connectors.Start()
}

func (h *Host) Close() error {
	return errors.Join(h.Connectors.Close(), h.Plugins.Close())
}

func (h *Host) Mount(r chi.Router) {
	h.Plugins.Mount(r)
	h.Connectors.Mount(r)
}

func (h *Host) MountRoot(r chi.Router, auth func(http.Handler) http.Handler) {
	h.Plugins.MountRoot(r, auth)
	h.Connectors.MountRoot(r, auth)
}

// SetAPIHandler gives the plugin host the API router (host routes that forward to builtin handlers).
func (h *Host) SetAPIHandler(api http.Handler) { h.Plugins.SetAPIHandler(api) }

// VisibleWidgets / VisiblePages list workspace contributions of enabled plugins and connectors.
func (h *Host) VisibleWidgets() []string {
	return append(h.Plugins.VisibleWidgets(), h.Connectors.VisibleWidgets()...)
}

func (h *Host) VisiblePages() []string {
	return append(h.Plugins.VisiblePages(), h.Connectors.VisiblePages()...)
}

// ---------------------------------------------------------------- Tier 2 collections and blobs

// DataRoutes serve a plugin's or connector's own structured collections and blobs, scoped to its ID
// (module_id = plugin ID): /db/{collection}[/{recordId}] (GET/PUT/PATCH/DELETE) and
// /blobs[/{sha}] (POST/GET/HEAD/DELETE), all behind the "collections" permission. Secrets need
// "storage:secret" to be written or revealed. data() returns the records service (nil answers 503).
func DataRoutes(data func() *moduledata.Service) []plugins.HostRoute {
	rt := func(method, pattern string, hf http.HandlerFunc) plugins.HostRoute {
		return plugins.HostRoute{Method: method, Pattern: pattern, Handler: hf, Perms: []string{plugins.PermCollections}}
	}
	scope := func(r *http.Request) (moduledata.Scope, error) {
		p := plugins.PluginFrom(r)
		col, err := plugins.URLParam(r, "collection")
		if err != nil {
			return moduledata.Scope{}, err
		}
		sc := moduledata.Scope{Owner: p.ID, Collection: col}
		if id, err := plugins.URLParam(r, "recordId"); err == nil {
			sc.RecordID = id
		}
		sc.WriteSecrets = p.HasPerm(plugins.PermStorageSecret)
		sc.RevealSecrets = sc.WriteSecrets
		return sc, nil
	}
	withData := func(fn func(svc *moduledata.Service, w http.ResponseWriter, r *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			svc := data()
			if svc == nil {
				httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("结构化数据底座未就绪"))
				return
			}
			fn(svc, w, r)
		}
	}
	record := func(pick func(*moduledata.Service) func(moduledata.ScopeFunc) http.HandlerFunc) http.HandlerFunc {
		return withData(func(svc *moduledata.Service, w http.ResponseWriter, r *http.Request) {
			pick(svc)(scope)(w, r)
		})
	}
	sha := func(fn func(svc *moduledata.Service, w http.ResponseWriter, r *http.Request, sha string)) http.HandlerFunc {
		return withData(func(svc *moduledata.Service, w http.ResponseWriter, r *http.Request) {
			v, err := plugins.URLParam(r, "sha")
			if err != nil {
				httpx.WriteErr(w, http.StatusBadRequest, err)
				return
			}
			fn(svc, w, r, v)
		})
	}
	return []plugins.HostRoute{
		rt(http.MethodGet, "/db/{collection}", record(func(s *moduledata.Service) func(moduledata.ScopeFunc) http.HandlerFunc { return s.RecordQuery })),
		rt(http.MethodGet, "/db/{collection}/{recordId}", record(func(s *moduledata.Service) func(moduledata.ScopeFunc) http.HandlerFunc { return s.RecordGet })),
		rt(http.MethodPut, "/db/{collection}/{recordId}", record(func(s *moduledata.Service) func(moduledata.ScopeFunc) http.HandlerFunc { return s.RecordPut })),
		rt(http.MethodPatch, "/db/{collection}/{recordId}", record(func(s *moduledata.Service) func(moduledata.ScopeFunc) http.HandlerFunc { return s.RecordPatch })),
		rt(http.MethodDelete, "/db/{collection}/{recordId}", record(func(s *moduledata.Service) func(moduledata.ScopeFunc) http.HandlerFunc { return s.RecordDelete })),

		rt(http.MethodPost, "/blobs", withData(func(svc *moduledata.Service, w http.ResponseWriter, r *http.Request) {
			svc.BlobUpload(w, r, plugins.PluginFrom(r).ID)
		})),
		rt(http.MethodGet, "/blobs/{sha}", sha(func(s *moduledata.Service, w http.ResponseWriter, r *http.Request, v string) { s.BlobGet(w, r, v) })),
		rt(http.MethodHead, "/blobs/{sha}", sha(func(s *moduledata.Service, w http.ResponseWriter, r *http.Request, v string) { s.BlobHead(w, r, v) })),
		rt(http.MethodDelete, "/blobs/{sha}", sha(func(s *moduledata.Service, w http.ResponseWriter, r *http.Request, v string) { s.BlobDelete(w, r, v) })),
	}
}
