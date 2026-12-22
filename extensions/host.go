// Package extensions is the kernel's default system module for runtime extensions: frontend ESM
// plugins (extensions/plugins) and dynamic external connectors (extensions/connectors), with their
// storage on the kernel database, Tier 2 structured collections on the kernel module_data store,
// and the "plugins" / "connectors" sync adapters.
package extensions

import (
	"encoding/json"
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
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// Host bundles the plugin and connector hosts. Configure Plugins / Connectors (AI, proxy, private
// network gate, local runner, …) before the router is built.
type Host struct {
	Plugins    *plugins.Module
	Connectors *connectors.Module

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
	h.Plugins.OnPurgeData = h.purgeRecords
	h.Plugins.AddHostRoutes(h.dataRoutes()...)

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

// ---------------------------------------------------------------- Tier 2 collections (kernel store)

func (h *Host) purgeRecords(owner string) error {
	stats, err := h.st.ListModuleCollectionStats(owner)
	if err != nil {
		return err
	}
	for _, c := range stats {
		recs, err := h.st.QueryModuleRecords(owner, c.Collection, store.RecordQuery{Limit: 100000})
		if err != nil {
			return err
		}
		for _, rec := range recs {
			_ = h.st.DeleteModuleRecord(owner, c.Collection, rec.RecordID)
		}
	}
	return nil
}

// dataRoutes serve /db/{collection}[/{recordId}] on the kernel module_data store, owned by the
// calling plugin or connector (permission "collections").
func (h *Host) dataRoutes() []plugins.HostRoute {
	rt := func(method, pattern string, hf http.HandlerFunc) plugins.HostRoute {
		return plugins.HostRoute{Method: method, Pattern: pattern, Handler: hf, Perms: []string{plugins.PermCollections}}
	}
	return []plugins.HostRoute{
		rt(http.MethodGet, "/db/{collection}", h.dbQuery),
		rt(http.MethodGet, "/db/{collection}/{recordId}", h.dbGet),
		rt(http.MethodPut, "/db/{collection}/{recordId}", h.dbPut),
		rt(http.MethodDelete, "/db/{collection}/{recordId}", h.dbDelete),
	}
}

func params(w http.ResponseWriter, r *http.Request, names ...string) ([]string, bool) {
	out := make([]string, len(names))
	for i, n := range names {
		v, err := plugins.URLParam(r, n)
		if err != nil || v == "" {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("路径参数不合法"))
			return nil, false
		}
		out[i] = v
	}
	return out, true
}

func (h *Host) dbQuery(w http.ResponseWriter, r *http.Request) {
	p := plugins.PluginFrom(r)
	ps, ok := params(w, r, "collection")
	if !ok {
		return
	}
	q := r.URL.Query()
	items, err := h.st.QueryModuleRecords(p.ID, ps[0], store.RecordQuery{
		IdxStr1: q.Get("idx_str_1"), IdxStr2: q.Get("idx_str_2"), Search: q.Get("q"), OrderBy: q.Get("order_by"),
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if items == nil {
		items = []store.ModuleRecord{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "records": items, "total": len(items)})
}

func (h *Host) dbGet(w http.ResponseWriter, r *http.Request) {
	p := plugins.PluginFrom(r)
	ps, ok := params(w, r, "collection", "recordId")
	if !ok {
		return
	}
	rec, err := h.st.GetModuleRecord(p.ID, ps[0], ps[1])
	if errors.Is(err, store.ErrNotFound) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"exists": false, "record": nil})
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"exists": true, "record": rec})
}

func (h *Host) dbPut(w http.ResponseWriter, r *http.Request) {
	p := plugins.PluginFrom(r)
	ps, ok := params(w, r, "collection", "recordId")
	if !ok {
		return
	}
	var in struct {
		Data       map[string]any    `json:"data"`
		Body       map[string]any    `json:"body"`
		Secrets    map[string]string `json:"secrets,omitempty"`
		IdxStr1    string            `json:"idx_str_1,omitempty"`
		IdxStr2    string            `json:"idx_str_2,omitempty"`
		IdxNum1    float64           `json:"idx_num_1,omitempty"`
		SearchText string            `json:"search_text,omitempty"`
		LocalOnly  bool              `json:"local_only,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, store.MaxRecordBytes+4096)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if len(in.Secrets) > 0 && !p.HasPerm(plugins.PermStorageSecret) {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("插件未获得 storage:secret 权限，不能保存加密字段"))
		return
	}
	body := in.Data
	if body == nil {
		body = in.Body
	}
	rec := store.ModuleRecord{
		ModuleID: p.ID, Collection: ps[0], RecordID: ps[1], Body: body, Secrets: in.Secrets,
		IdxStr1: in.IdxStr1, IdxStr2: in.IdxStr2, IdxNum1: in.IdxNum1, SearchText: in.SearchText, LocalOnly: in.LocalOnly,
	}
	if err := h.st.UpsertModuleRecord(rec, ""); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	saved, _ := h.st.GetModuleRecord(p.ID, ps[0], ps[1])
	h.notify(r, p.ID, ps[0]+"/"+ps[1])
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "record": saved})
}

func (h *Host) dbDelete(w http.ResponseWriter, r *http.Request) {
	p := plugins.PluginFrom(r)
	ps, ok := params(w, r, "collection", "recordId")
	if !ok {
		return
	}
	if err := h.st.DeleteModuleRecord(p.ID, ps[0], ps[1]); err != nil && !errors.Is(err, store.ErrNotFound) {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	h.notify(r, p.ID, ps[0]+"/"+ps[1])
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (h *Host) notify(r *http.Request, owner, key string) {
	if h.Plugins.Events == nil {
		return
	}
	h.Plugins.Events.Publish(events.Event{
		Type: events.TypeModuleDataChanged, Source: h.ID(), Summary: "更新结构化集合 " + owner,
		Payload: events.PluginChange{ID: owner, Keys: []string{key}, Source: "local", Origin: r.Header.Get("X-Dashbord-Tab")},
	})
}
