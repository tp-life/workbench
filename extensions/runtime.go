// Package extensions implements the Workbench Host Kernel runtime extension manager for:
//   - Frontend ESM Plugins (`plugins` + `plugin_kv` + static `/plugins/{id}/*` asset hosting)
//   - Dynamic External Connectors (`dynamic_connectors` + secret-masked settings proxy + Tier 3 sync bridge)
//   - Sandboxed capability broker gateway (`/api/{plugin,connector}-host/v1/{id}/capabilities/call`)
//     enforcing database-persisted `granted_caps` (Gate 3 anti-Confused-Deputy).
package extensions

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	"github.com/tp-life/dashbord/pkg/workbench/store"
)

const MaskedSecretPlaceholder = "••••••••"

type InstalledPlugin struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Version      string          `json:"version"`
	Description  string          `json:"description,omitempty"`
	Author       string          `json:"author,omitempty"`
	Source       string          `json:"source"`
	Enabled      bool            `json:"enabled"`
	Manifest     json.RawMessage `json:"manifest"`
	GrantedPerms []string        `json:"granted_perms"`
	GrantedCaps  []string        `json:"granted_caps"`
	InstalledAt  time.Time       `json:"installed_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

type DynamicConnector struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	BaseURL      string          `json:"base_url"`
	SyncMode     string          `json:"sync_mode"`
	Enabled      bool            `json:"enabled"`
	Manifest     json.RawMessage `json:"manifest"`
	GrantedPerms []string        `json:"granted_perms"`
	GrantedCaps  []string        `json:"granted_caps"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

// Host manages runtime ESM plugins and external connectors inside a Workbench instance.
type Host struct {
	Store      *store.Store
	Broker     *broker.Broker
	Events     *events.Bus
	PluginsDir string
	HTTPClient *http.Client
}

var (
	_ module.Module      = (*Host)(nil)
	_ module.Describer   = (*Host)(nil)
	_ module.RootMounter = (*Host)(nil)
)

func New(st *store.Store, brk *broker.Broker, bus *events.Bus, dataDir string) *Host {
	pdir := ""
	if dataDir != "" {
		pdir = filepath.Join(dataDir, "plugins")
		_ = os.MkdirAll(pdir, 0o700)
	}
	return &Host{
		Store:      st,
		Broker:     brk,
		Events:     bus,
		PluginsDir: pdir,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (h *Host) ID() string   { return "extensions" }
func (h *Host) Close() error { return nil }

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

// MountRoot serves installed ESM plugin bundles under /plugins/{pluginID}/* behind panel auth.
func (h *Host) MountRoot(r chi.Router, auth func(http.Handler) http.Handler) {
	if h.PluginsDir == "" {
		return
	}
	r.Group(func(r chi.Router) {
		r.Use(auth)
		r.Get("/plugins/{pluginID}/*", func(w http.ResponseWriter, req *http.Request) {
			pid := strings.TrimSpace(chi.URLParam(req, "pluginID"))
			sub := strings.TrimPrefix(chi.URLParam(req, "*"), "/")
			if pid == "" || strings.Contains(pid, "..") || strings.Contains(pid, "/") || strings.Contains(sub, "..") {
				http.NotFound(w, req)
				return
			}
			cleanRel := filepath.FromSlash(path.Clean("/" + sub))
			base := filepath.Join(h.PluginsDir, pid)
			full := filepath.Join(base, cleanRel)
			if !strings.HasPrefix(full, base+string(filepath.Separator)) {
				http.NotFound(w, req)
				return
			}
			http.ServeFile(w, req, full)
		})
	})
}

func (h *Host) Mount(r chi.Router) {
	// 1. Plugin Registry & Sandboxed Host Gateway
	r.Get("/extensions/v1/plugins", h.handleListPlugins)
	r.Put("/extensions/v1/plugins/{id}", h.handleUpsertPlugin)
	r.Delete("/extensions/v1/plugins/{id}", h.handleDeletePlugin)
	r.Post("/plugin-host/v1/{id}/capabilities/call", h.handlePluginCapCall)

	// 2. Dynamic External Connectors Registry, Sandboxed Broker Gateway & Tier 3 Sync Bridge
	r.Get("/extensions/v1/connectors", h.handleListConnectors)
	r.Put("/extensions/v1/connectors/{id}", h.handleUpsertConnector)
	r.Delete("/extensions/v1/connectors/{id}", h.handleDeleteConnector)
	r.Post("/connector-host/v1/{id}/capabilities/call", h.handleConnectorCapCall)
	r.Get("/connectors/v1/{id}/settings", h.handleGetConnectorSettings)
	r.Put("/connectors/v1/{id}/settings", h.handlePutConnectorSettings)
	r.Post("/connectors/v1/{id}/sync/{action}", h.handleConnectorSyncBridge)
}

func (h *Host) handleListPlugins(w http.ResponseWriter, _ *http.Request) {
	rows, err := h.Store.DB().Query(`
		SELECT id, name, version, description, author, source, enabled, manifest_json, granted_perms, granted_caps, installed_at, updated_at
		FROM plugins ORDER BY id ASC
	`)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()
	out := []InstalledPlugin{}
	for rows.Next() {
		var p InstalledPlugin
		var en int
		var manifestStr, permsStr, capsStr string
		if err := rows.Scan(&p.ID, &p.Name, &p.Version, &p.Description, &p.Author, &p.Source, &en, &manifestStr, &permsStr, &capsStr, &p.InstalledAt, &p.UpdatedAt); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		p.Enabled = en != 0
		p.Manifest = json.RawMessage(manifestStr)
		_ = json.Unmarshal([]byte(permsStr), &p.GrantedPerms)
		_ = json.Unmarshal([]byte(capsStr), &p.GrantedCaps)
		out = append(out, p)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"plugins": out})
}

func (h *Host) handleUpsertPlugin(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("missing plugin id"))
		return
	}
	var in struct {
		Name         string          `json:"name"`
		Version      string          `json:"version"`
		Description  string          `json:"description"`
		Author       string          `json:"author"`
		Enabled      *bool           `json:"enabled,omitempty"`
		Manifest     json.RawMessage `json:"manifest,omitempty"`
		GrantedPerms []string        `json:"granted_perms,omitempty"`
		GrantedCaps  []string        `json:"granted_caps,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	en := 1
	if in.Enabled != nil && !*in.Enabled {
		en = 0
	}
	if len(in.Manifest) == 0 {
		in.Manifest = json.RawMessage(`{}`)
	}
	if strings.TrimSpace(in.Version) == "" {
		in.Version = "0.1.0"
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = id
	}
	permsRaw, _ := json.Marshal(in.GrantedPerms)
	capsRaw, _ := json.Marshal(in.GrantedCaps)
	now := time.Now().UTC()

	_, err := h.Store.DB().Exec(`
		INSERT INTO plugins(id, name, version, description, author, source, enabled, manifest_json, granted_perms, granted_caps, installed_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'local', ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			version = excluded.version,
			description = excluded.description,
			author = excluded.author,
			enabled = excluded.enabled,
			manifest_json = excluded.manifest_json,
			granted_perms = excluded.granted_perms,
			granted_caps = excluded.granted_caps,
			updated_at = excluded.updated_at
	`, id, in.Name, in.Version, in.Description, in.Author, en, string(in.Manifest), string(permsRaw), string(capsRaw), now, now)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if h.Events != nil {
		h.Events.Publish(events.Event{Type: events.TypePluginsChanged, Source: h.ID()})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (h *Host) handleDeletePlugin(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	_, _ = h.Store.DB().Exec(`DELETE FROM plugins WHERE id = ?`, id)
	_, _ = h.Store.DB().Exec(`DELETE FROM plugin_kv WHERE plugin_id = ?`, id)
	if h.Events != nil {
		h.Events.Publish(events.Event{Type: events.TypePluginsChanged, Source: h.ID()})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Host) handlePluginCapCall(w http.ResponseWriter, r *http.Request) {
	if h.Broker == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, broker.ErrCapabilityUnavailable)
		return
	}
	pid := strings.TrimSpace(chi.URLParam(r, "id"))
	var en int
	var capsStr string
	err := h.Store.DB().QueryRow(`SELECT enabled, granted_caps FROM plugins WHERE id = ?`, pid).Scan(&en, &capsStr)
	if errors.Is(err, sql.ErrNoRows) || en == 0 {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("plugin not enabled"))
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	var grants []string
	_ = json.Unmarshal([]byte(capsStr), &grants)
	h.dispatchSandboxedCapCall(w, r, broker.Caller{
		ID:     pid,
		Kind:   module.KindPlugin,
		Grants: grants,
	})
}

func (h *Host) handleListConnectors(w http.ResponseWriter, _ *http.Request) {
	rows, err := h.Store.DB().Query(`
		SELECT id, name, base_url, sync_mode, enabled, manifest_json, granted_perms, granted_caps, updated_at
		FROM dynamic_connectors ORDER BY id ASC
	`)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()
	out := []DynamicConnector{}
	for rows.Next() {
		var c DynamicConnector
		var en int
		var manifestStr, permsStr, capsStr string
		if err := rows.Scan(&c.ID, &c.Name, &c.BaseURL, &c.SyncMode, &en, &manifestStr, &permsStr, &capsStr, &c.UpdatedAt); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		c.Enabled = en != 0
		c.Manifest = json.RawMessage(manifestStr)
		_ = json.Unmarshal([]byte(permsStr), &c.GrantedPerms)
		_ = json.Unmarshal([]byte(capsStr), &c.GrantedCaps)
		out = append(out, c)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"connectors": out})
}

func (h *Host) handleUpsertConnector(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("missing connector id"))
		return
	}
	var in struct {
		Name         string          `json:"name"`
		BaseURL      string          `json:"base_url"`
		SyncMode     string          `json:"sync_mode"`
		Enabled      *bool           `json:"enabled,omitempty"`
		Manifest     json.RawMessage `json:"manifest,omitempty"`
		GrantedPerms []string        `json:"granted_perms,omitempty"`
		GrantedCaps  []string        `json:"granted_caps,omitempty"`
		AuthToken    string          `json:"auth_token,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	u, err := url.Parse(strings.TrimSpace(in.BaseURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("invalid connector base_url"))
		return
	}
	en := 1
	if in.Enabled != nil && !*in.Enabled {
		en = 0
	}
	if in.SyncMode == "" {
		in.SyncMode = "per_device"
	}
	if len(in.Manifest) == 0 {
		in.Manifest = json.RawMessage(`{}`)
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = id
	}
	sealedAuth := ""
	if strings.TrimSpace(in.AuthToken) != "" && h.Store.Cipher() != nil {
		sealedAuth, _ = h.Store.Cipher().Encrypt(strings.TrimSpace(in.AuthToken))
	}
	permsRaw, _ := json.Marshal(in.GrantedPerms)
	capsRaw, _ := json.Marshal(in.GrantedCaps)
	now := time.Now().UTC()

	_, err = h.Store.DB().Exec(`
		INSERT INTO dynamic_connectors(id, name, base_url, sync_mode, enabled, manifest_json, granted_perms, granted_caps, sealed_auth, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			base_url = excluded.base_url,
			sync_mode = excluded.sync_mode,
			enabled = excluded.enabled,
			manifest_json = excluded.manifest_json,
			granted_perms = excluded.granted_perms,
			granted_caps = excluded.granted_caps,
			sealed_auth = CASE WHEN excluded.sealed_auth != '' THEN excluded.sealed_auth ELSE dynamic_connectors.sealed_auth END,
			updated_at = excluded.updated_at
	`, id, in.Name, strings.TrimRight(u.String(), "/"), in.SyncMode, en, string(in.Manifest), string(permsRaw), string(capsRaw), sealedAuth, now)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (h *Host) handleDeleteConnector(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	_, _ = h.Store.DB().Exec(`DELETE FROM dynamic_connectors WHERE id = ?`, id)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Host) handleConnectorCapCall(w http.ResponseWriter, r *http.Request) {
	if h.Broker == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, broker.ErrCapabilityUnavailable)
		return
	}
	cid := strings.TrimSpace(chi.URLParam(r, "id"))
	var en int
	var capsStr string
	err := h.Store.DB().QueryRow(`SELECT enabled, granted_caps FROM dynamic_connectors WHERE id = ?`, cid).Scan(&en, &capsStr)
	if errors.Is(err, sql.ErrNoRows) || en == 0 {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("connector not enabled"))
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	var grants []string
	_ = json.Unmarshal([]byte(capsStr), &grants)
	h.dispatchSandboxedCapCall(w, r, broker.Caller{
		ID:     cid,
		Kind:   module.KindConnector,
		Grants: grants,
	})
}

func (h *Host) dispatchSandboxedCapCall(w http.ResponseWriter, r *http.Request, caller broker.Caller) {
	var body struct {
		Capability string          `json:"capability"`
		Input      json.RawMessage `json:"input"`
		TimeoutMs  int             `json:"timeout_ms,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 14<<20)).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("invalid capability request payload"))
		return
	}
	timeout := broker.DefaultTimeout
	if body.TimeoutMs > 0 {
		timeout = time.Duration(body.TimeoutMs) * time.Millisecond
		if timeout > broker.MaxTimeout {
			timeout = broker.MaxTimeout
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	res, err := h.Broker.Call(ctx, caller, body.Capability, body.Input)
	if err != nil {
		broker.WriteBrokerError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

type connectorMeta struct {
	baseURL      string
	authBearer   string
	settingsPath string
	syncPath     string
	secretKeys   map[string]bool
}

func (h *Host) loadConnectorMeta(id string) (*connectorMeta, error) {
	var baseURL, manifestStr, sealedAuth string
	var en int
	err := h.Store.DB().QueryRow(`SELECT base_url, enabled, manifest_json, sealed_auth FROM dynamic_connectors WHERE id = ?`, id).
		Scan(&baseURL, &en, &manifestStr, &sealedAuth)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if en == 0 {
		return nil, module.ErrModuleDisabled
	}
	var mf struct {
		SettingsPath   string                `json:"settings_path"`
		SyncPath       string                `json:"sync_path"`
		SettingsSchema []module.SettingField `json:"settings_schema"`
	}
	_ = json.Unmarshal([]byte(manifestStr), &mf)
	sec := map[string]bool{}
	for _, f := range mf.SettingsSchema {
		if f.Type == "secret" {
			sec[f.Key] = true
		}
	}
	token := ""
	if sealedAuth != "" && h.Store.Cipher() != nil {
		token, _ = h.Store.Cipher().Decrypt(sealedAuth)
	}
	return &connectorMeta{
		baseURL:      strings.TrimRight(baseURL, "/"),
		authBearer:   token,
		settingsPath: mf.SettingsPath,
		syncPath:     mf.SyncPath,
		secretKeys:   sec,
	}, nil
}

func (h *Host) doConnectorJSON(ctx context.Context, meta *connectorMeta, method, relPath string, payload []byte) ([]byte, int, error) {
	rel := "/" + strings.TrimPrefix(relPath, "/")
	req, err := http.NewRequestWithContext(ctx, method, meta.baseURL+rel, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	if len(payload) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if meta.authBearer != "" {
		req.Header.Set("Authorization", "Bearer "+meta.authBearer)
	}
	resp, err := h.HTTPClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return raw, resp.StatusCode, err
}

func (h *Host) handleGetConnectorSettings(w http.ResponseWriter, r *http.Request) {
	meta, err := h.loadConnectorMeta(chi.URLParam(r, "id"))
	if err != nil || meta.settingsPath == "" {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("connector settings endpoint unavailable"))
		return
	}
	raw, status, err := h.doConnectorJSON(r.Context(), meta, http.MethodGet, meta.settingsPath, nil)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	var vals map[string]any
	if json.Unmarshal(raw, &vals) == nil && len(meta.secretKeys) > 0 {
		for k := range meta.secretKeys {
			if s, ok := vals[k].(string); ok && s != "" {
				vals[k] = MaskedSecretPlaceholder
			}
		}
		httpx.WriteJSON(w, status, vals)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (h *Host) handlePutConnectorSettings(w http.ResponseWriter, r *http.Request) {
	meta, err := h.loadConnectorMeta(chi.URLParam(r, "id"))
	if err != nil || meta.settingsPath == "" {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("connector settings endpoint unavailable"))
		return
	}
	var incoming map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&incoming); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	for k, v := range incoming {
		if meta.secretKeys[k] && v == MaskedSecretPlaceholder {
			delete(incoming, k)
		}
	}
	payload, _ := json.Marshal(incoming)
	raw, status, err := h.doConnectorJSON(r.Context(), meta, http.MethodPut, meta.settingsPath, payload)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (h *Host) handleConnectorSyncBridge(w http.ResponseWriter, r *http.Request) {
	action := chi.URLParam(r, "action")
	if action != "export" && action != "apply" && action != "restore" {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("unsupported sync action %q", action))
		return
	}
	meta, err := h.loadConnectorMeta(chi.URLParam(r, "id"))
	if err != nil || meta.syncPath == "" {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("connector Tier 3 sync_path unavailable"))
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	raw, status, err := h.doConnectorJSON(r.Context(), meta, http.MethodPost, strings.TrimRight(meta.syncPath, "/")+"/"+action, body)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
