package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/tp-life/workbench/connector"
	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

// View is one dynamic connector as returned to the UI.
type View struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name"`
	Scope              string            `json:"scope"`
	ExpectedManifestID string            `json:"expected_manifest_id"`
	BaseURL            string            `json:"base_url"`
	ManifestPath       string            `json:"manifest_path"`
	AuthType           string            `json:"auth_type"`
	AuthSettings       map[string]string `json:"auth_settings"`
	SecretsSet         []string          `json:"secrets_set"`
	GrantedPerms       []string          `json:"granted_perms"`
	GrantedHosts       []string          `json:"granted_hosts"`
	InstallHints       json.RawMessage   `json:"install_hints"`
	// RuntimeMode is "managed" for connectors the host installs and runs itself ("" external).
	RuntimeMode string       `json:"runtime_mode,omitempty"`
	Managed     *ManagedView `json:"managed,omitempty"`

	LocalState   string           `json:"local_state"`
	TrustReason  string           `json:"trust_reason,omitempty"`
	EffectiveURL string           `json:"effective_url"`
	Local        *LocalView       `json:"local,omitempty"`
	Status       connector.Status `json:"status"`

	// Manifest is the cached manifest in plugin shape (for the shared UI runtime); nil until it
	// was fetched on this device.
	Manifest     *plugins.Manifest      `json:"manifest"`
	Version      string                 `json:"version,omitempty"`
	SyncPath     string                 `json:"sync_path,omitempty"`
	SettingsPath string                 `json:"settings_path,omitempty"`
	Services     []connector.ServiceRef `json:"services,omitempty"`
	UINonce      int64                  `json:"ui_nonce"`
	AssetBase    string                 `json:"asset_base"`
	// UIMode is esm or iframe (from the manifest); an iframe page is opened through
	// POST /connectors/dynamic/{id}/embed. IframeEmbeddable is false when the program did not
	// declare iframe_base_path_aware: it can then only be opened directly at its own address.
	UIMode           string    `json:"ui_mode,omitempty"`
	IframePath       string    `json:"iframe_path,omitempty"`
	IframeEmbeddable bool      `json:"iframe_embeddable,omitempty"`
	IframeBridge     bool      `json:"iframe_bridge,omitempty"`
	PendingPerms     []string  `json:"pending_perms"`
	PendingHosts     []string  `json:"pending_hosts"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// LocalView is this device's configuration of a connector.
type LocalView struct {
	OverrideBaseURL string                `json:"override_base_url"`
	RuntimeMode     string                `json:"runtime_mode"`
	ServiceRef      *connector.ServiceRef `json:"service_ref,omitempty"`
	DevMode         bool                  `json:"dev_mode"`
	TrustedURL      string                `json:"trusted_url"`
	// ServiceSpec is the service generated on this device (「为它创建服务」); Generated reports
	// whether it is the one currently bound.
	ServiceSpec       *ServiceSpec `json:"service_spec,omitempty"`
	Generated         bool         `json:"generated"`
	ManifestFetchedAt *time.Time   `json:"manifest_fetched_at,omitempty"`
}

func serviceRefOf(l *DynamicConnectorLocal) *connector.ServiceRef {
	if l == nil || len(l.ServiceRef) == 0 {
		return nil
	}
	var ref connector.ServiceRef
	if json.Unmarshal(l.ServiceRef, &ref) != nil || ref.Ref == "" {
		return nil
	}
	return &ref
}

func (m *Module) view(e entry) View {
	state, reason := m.state(e)
	set := []string{}
	for k, v := range e.c.Secrets {
		if v != "" {
			set = append(set, k)
		}
	}
	sort.Strings(set)
	v := View{
		ID: e.c.ID, Name: e.c.Name, Scope: e.c.Scope, ExpectedManifestID: e.c.ExpectedManifestID, BaseURL: e.c.BaseURL,
		ManifestPath: e.c.ManifestPath, AuthType: e.c.AuthType, AuthSettings: e.c.AuthSettings, SecretsSet: set,
		GrantedPerms: e.c.GrantedPerms, GrantedHosts: e.c.GrantedHosts, InstallHints: e.c.InstallHints,
		LocalState: state, TrustReason: reason, EffectiveURL: e.effectiveURL(), PendingPerms: []string{}, PendingHosts: []string{},
		CreatedAt: e.c.CreatedAt, UpdatedAt: e.c.UpdatedAt,
		RuntimeMode: e.c.RuntimeMode, Managed: m.managedView(e),
	}
	switch state {
	case StateEnabled:
		v.Status = m.statusOf(e.c.ID)
	default:
		v.Status = connector.Status{State: connector.StateDisabled}
	}
	if e.l != nil {
		v.Local = &LocalView{
			OverrideBaseURL: e.l.OverrideBaseURL, RuntimeMode: e.l.RuntimeMode, ServiceRef: serviceRefOf(e.l),
			DevMode: e.l.DevMode, TrustedURL: e.l.TrustedURL, ManifestFetchedAt: e.l.ManifestFetchedAt,
			ServiceSpec: specOf(e.l), Generated: generatedBound(e.l),
		}
		v.UINonce = e.l.UINonce
		v.PendingPerms, v.PendingHosts = e.l.PendingPerms, e.l.PendingHosts
	}
	v.AssetBase = fmt.Sprintf("/connectors-ui/%s/%d/", e.c.ID, v.UINonce)
	if e.mf != nil {
		pm := e.mf.PluginManifest()
		v.Manifest = &pm
		v.Version = e.mf.Version
		v.SyncPath = e.mf.SyncPath
		v.SettingsPath = e.mf.SettingsPath
		v.Services = e.mf.Services
		v.UIMode, v.IframePath = e.mf.UI.Mode, e.mf.UI.IframePath
		v.IframeEmbeddable = e.mf.UI.Mode == "iframe" && e.mf.UI.IframeBasePathAware
		v.IframeBridge = e.mf.UI.Mode == "iframe" && e.mf.UI.Bridge
	}
	return v
}

func writeErr(w http.ResponseWriter, code int, err error) { httpx.WriteErr(w, code, err) }

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return false
	}
	return true
}

func (m *Module) loadOr404(w http.ResponseWriter, r *http.Request) *entry {
	e, err := m.load(chi.URLParam(r, "id"))
	if errors.Is(err, ErrNotFound) {
		writeErr(w, http.StatusNotFound, errors.New("连接器不存在"))
		return nil
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return nil
	}
	return e
}

func (m *Module) writeView(w http.ResponseWriter, id string) {
	e, err := m.load(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.view(*e))
}

// writeViewNote is writeView plus a message for the user (e.g. what a service action did).
func (m *Module) writeViewNote(w http.ResponseWriter, id, note string) {
	e, err := m.load(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, struct {
		View
		Note string `json:"note,omitempty"`
	}{m.view(*e), note})
}

func (m *Module) handleList(w http.ResponseWriter, r *http.Request) {
	list, err := m.loadAll()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]View, 0, len(list))
	for _, e := range list {
		out = append(out, m.view(e))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"connectors": out, "perm_labels": plugins.ConnectorPermLabels(), "private_net": m.privateOK()})
}

// ---------------------------------------------------------------- input

// connInput is the portable part of a create / update request.
type connInput struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Scope        string            `json:"scope"`
	BaseURL      string            `json:"base_url"`
	ManifestPath string            `json:"manifest_path"`
	AuthType     string            `json:"auth_type"`
	AuthSettings map[string]string `json:"auth_settings"`
	// Secrets: an empty value keeps the stored secret; ClearSecrets removes keys.
	Secrets      map[string]string `json:"secrets"`
	ClearSecrets []string          `json:"clear_secrets"`
}

// localInput is this device's part.
type localInput struct {
	OverrideBaseURL *string               `json:"override_base_url"`
	RuntimeMode     *string               `json:"runtime_mode"`
	ServiceRef      *connector.ServiceRef `json:"service_ref"`
	ClearService    bool                  `json:"clear_service"`
	DevMode         *bool                 `json:"dev_mode"`
	Enabled         *bool                 `json:"enabled"`
}

var secretKeys = map[string]string{authBearer: "token", authBasic: "password", authHeader: "header_value"}

// apply normalizes in onto cur (nil = new registration) and returns the resulting registration.
func (in connInput) apply(cur *DynamicConnector) (DynamicConnector, error) {
	var c DynamicConnector
	if cur != nil {
		c = *cur
		c.Secrets = map[string]string{}
		for k, v := range cur.Secrets {
			c.Secrets[k] = v
		}
	} else {
		c.Secrets = map[string]string{}
	}
	if s := strings.TrimSpace(in.Name); s != "" || cur == nil {
		c.Name = s
	}
	if in.Scope != "" {
		if in.Scope != ConnectorScopeShared && in.Scope != ConnectorScopePerDevice {
			return c, errors.New("scope 只能是 shared / per_device")
		}
		c.Scope = in.Scope
	}
	if in.BaseURL != "" || cur == nil {
		base, err := connector.NormalizeBaseURL(in.BaseURL)
		if err != nil {
			return c, err
		}
		c.BaseURL = base
	}
	if in.ManifestPath != "" || cur == nil {
		p := strings.TrimSpace(in.ManifestPath)
		if p == "" {
			p = DefaultManifestPath
		}
		if !plugins.SafeAPIPath(p) {
			return c, errors.New("清单路径不合法：必须以 / 开头，且不能包含 ..、查询串")
		}
		c.ManifestPath = p
	}
	if in.AuthType != "" || cur == nil {
		t := in.AuthType
		if t == "" {
			t = authNone
		}
		switch t {
		case authNone, authBearer, authBasic, authHeader:
		default:
			return c, errors.New("auth_type 只能是 none / bearer / basic / header")
		}
		c.AuthType = t
	}
	if in.AuthSettings != nil {
		c.AuthSettings = map[string]string{}
		if u := strings.TrimSpace(in.AuthSettings["username"]); u != "" && c.AuthType == authBasic {
			c.AuthSettings["username"] = u
		}
		if h := strings.TrimSpace(in.AuthSettings["header_name"]); h != "" && c.AuthType == authHeader {
			if !validHeaderName(h) {
				return c, fmt.Errorf("认证头名称 %q 不合法或不允许", h)
			}
			c.AuthSettings["header_name"] = h
		}
	}
	if c.AuthType == authHeader && c.AuthSettings["header_name"] == "" {
		return c, errors.New("自定义认证头需要填写头名称")
	}
	for k, v := range in.Secrets {
		if v != "" && k == secretKeys[c.AuthType] {
			c.Secrets[k] = v
		}
	}
	for _, k := range in.ClearSecrets {
		delete(c.Secrets, k)
	}
	// Drop secrets of other auth types so nothing stale is stored or synced.
	for k := range c.Secrets {
		if k != secretKeys[c.AuthType] {
			delete(c.Secrets, k)
		}
	}
	return c, nil
}

// inferScope: loopback addresses can only mean "this machine", i.e. one copy per device.
func inferScope(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ConnectorScopeShared
	}
	h := strings.ToLower(u.Hostname())
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return ConnectorScopePerDevice
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return ConnectorScopePerDevice
	}
	return ConnectorScopeShared
}

func netipFrom(ip net.IP) (netip.Addr, bool) {
	a, ok := netip.AddrFromSlice(ip)
	return a.Unmap(), ok
}

// idConflict reports why id cannot be used as a new local connector ID.
func (m *Module) idConflict(id string) string {
	switch {
	case !plugins.ValidID(id):
		return "ID 需匹配 ^[a-z0-9][a-z0-9-]{1,47}$"
	case plugins.ReservedID(id):
		return "与内置模块或保留路由冲突"
	}
	if m.st.PluginExists(id) {
		return "与已安装的前端插件 ID 冲突"
	}
	if _, err := m.st.GetDynamicConnector(id); err == nil {
		return "已存在同 ID 的外部连接器，请改用别名（如 " + id + "-nas）"
	}
	return ""
}

// ---------------------------------------------------------------- probe & create

type probeView struct {
	Manifest      *Manifest         `json:"manifest"`
	InferredScope string            `json:"inferred_scope"`
	SuggestedID   string            `json:"suggested_id"`
	IDConflict    string            `json:"id_conflict,omitempty"`
	PermLabels    map[string]string `json:"perm_labels"`
	BaseURL       string            `json:"base_url"`
}

func (m *Module) handleProbe(w http.ResponseWriter, r *http.Request) {
	var in connInput
	if !decodeJSON(w, r, &in) {
		return
	}
	var cur *DynamicConnector
	if in.ID != "" {
		// Re-probing an existing registration: reuse its stored secrets.
		if c, err := m.st.GetDynamicConnector(in.ID); err == nil {
			cur = c
		}
	}
	c, err := in.apply(cur)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res, err := m.fetchManifest(ctx, c, c.BaseURL, "")
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	pv := probeView{Manifest: res.mf, InferredScope: inferScope(c.BaseURL), SuggestedID: res.mf.ID, PermLabels: plugins.ConnectorPermLabels(), BaseURL: c.BaseURL}
	if cur == nil {
		pv.IDConflict = m.idConflict(res.mf.ID)
	}
	httpx.WriteJSON(w, http.StatusOK, pv)
}

type createInput struct {
	connInput
	GrantedPerms []string `json:"granted_perms"`
	GrantedHosts []string `json:"granted_hosts"`
	localInput
}

func (m *Module) handleCreate(w http.ResponseWriter, r *http.Request) {
	var in createInput
	if !decodeJSON(w, r, &in) {
		return
	}
	c, err := in.connInput.apply(nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res, err := m.fetchManifest(ctx, c, c.BaseURL, "")
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	mf := res.mf
	c.ID = strings.TrimSpace(in.ID)
	if c.ID == "" {
		c.ID = mf.ID
	}
	if why := m.idConflict(c.ID); why != "" {
		writeErr(w, http.StatusConflict, fmt.Errorf("连接器 ID %q 不可用：%s", c.ID, why))
		return
	}
	if c.Name == "" {
		c.Name = mf.Name
	}
	if in.Scope == "" {
		c.Scope = inferScope(c.BaseURL)
	}
	c.ExpectedManifestID = mf.ID
	c.GrantedPerms = intersect(NormStringSet(in.GrantedPerms), mf.Permissions)
	c.GrantedHosts = intersect(NormStringSet(in.GrantedHosts), mf.HostPermissions)
	c.InstallHints = mf.InstallHints()

	l := DynamicConnectorLocal{ConnectorID: c.ID, Enabled: true, Trusted: true, UINonce: 1}
	if c.Scope == ConnectorScopePerDevice {
		// The creating device runs its own copy at the address it just probed.
		l.OverrideBaseURL = c.BaseURL
	}
	if err := applyLocal(&l, in.localInput); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	l.TrustedURL = effectiveURL(c, &l)
	if l.TrustedURL != c.BaseURL {
		writeErr(w, http.StatusBadRequest, errors.New("新建时请直接使用探测过的地址"))
		return
	}
	normalized, _ := json.Marshal(mf)
	now := time.Now()
	l.CachedManifest, l.ManifestSig, l.ManifestETag, l.ManifestFetchedAt = normalized, mf.Signature(), res.etag, &now
	l.PendingPerms, l.PendingHosts = []string{}, []string{}

	if _, err := m.st.SaveDynamicConnector(c); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := m.st.SaveDynamicConnectorLocal(l); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	m.mu.Lock()
	m.lastFetch[c.ID] = now
	delete(m.reasons, c.ID)
	m.mu.Unlock()
	if e, err := m.load(c.ID); err == nil {
		m.checkOne(r.Context(), *e, false)
	}
	m.changed(c.ID, l.UINonce, "已添加外部连接器 "+c.Name)
	m.writeView(w, c.ID)
}

// applyLocal applies a local input onto l (validation included).
func applyLocal(l *DynamicConnectorLocal, in localInput) error {
	if in.OverrideBaseURL != nil {
		v := strings.TrimSpace(*in.OverrideBaseURL)
		if v != "" {
			base, err := connector.NormalizeBaseURL(v)
			if err != nil {
				return err
			}
			v = base
		}
		l.OverrideBaseURL = v
	}
	if l.RuntimeMode == runtimeManaged {
		if in.RuntimeMode != nil && *in.RuntimeMode != runtimeManaged {
			return errors.New("托管型连接器的运行方式不能修改（卸载后可改为接入远程地址）")
		}
		if in.OverrideBaseURL != nil && strings.TrimSpace(*in.OverrideBaseURL) != "" {
			return errors.New("托管型连接器由面板分配地址，不能填写本机地址")
		}
		if in.ServiceRef != nil {
			return errors.New("托管型连接器由面板主进程托管，不能绑定系统服务")
		}
		in.RuntimeMode, in.OverrideBaseURL, in.ServiceRef = nil, nil, nil
	}
	if in.RuntimeMode != nil {
		switch *in.RuntimeMode {
		case runtimeExternal, runtimeService:
			l.RuntimeMode = *in.RuntimeMode
		default:
			return errors.New("runtime_mode 只能是 external / service")
		}
	}
	if in.ClearService {
		l.ServiceRef = nil
	}
	if in.ServiceRef != nil {
		ref := *in.ServiceRef
		switch ref.Kind {
		case "systemd", "launchd", "brew", "docker":
		default:
			return errors.New("服务类型只能是 systemd / launchd / brew / docker")
		}
		if ref.Scope == "" {
			ref.Scope = "user"
		}
		if ref.Scope != "user" && ref.Scope != "system" {
			return errors.New("服务范围只能是 user / system")
		}
		if !serviceRefRe.MatchString(ref.Ref) {
			return errors.New("服务名称不合法")
		}
		if strings.TrimSpace(ref.Name) == "" {
			ref.Name = ref.Ref
		}
		raw, _ := json.Marshal(ref)
		l.ServiceRef = raw
	}
	if l.RuntimeMode == runtimeService && len(l.ServiceRef) == 0 {
		return errors.New("选择「绑定系统服务」时需要指定服务")
	}
	if in.DevMode != nil {
		l.DevMode = *in.DevMode
	}
	if in.Enabled != nil {
		l.Enabled = *in.Enabled
	}
	return nil
}

// ---------------------------------------------------------------- update, local, trust, delete

// retrust re-confirms trust after the user changed the address on this device: when the new
// address serves the expected manifest, the confirmation moves to it (the user is right here).
func (m *Module) retrust(ctx context.Context, id string, wasTrusted bool) {
	e, err := m.load(id)
	if err != nil || e.l == nil || !wasTrusted {
		return
	}
	eff := e.effectiveURL()
	if eff == "" || e.l.TrustedURL == eff {
		return
	}
	res, err := m.fetchManifest(ctx, e.c, eff, "")
	if err != nil || res.mf.ID != e.c.ExpectedManifestID {
		return // stays pending trust; the UI shows the reason and a confirm button
	}
	l := *e.l
	l.Trusted, l.TrustedURL = true, eff
	l.UINonce++
	normalized, _ := json.Marshal(res.mf)
	now := time.Now()
	l.CachedManifest, l.ManifestSig, l.ManifestETag, l.ManifestFetchedAt = normalized, res.mf.Signature(), res.etag, &now
	_ = m.st.SaveDynamicConnectorLocal(l)
}

func (m *Module) handleUpdate(w http.ResponseWriter, r *http.Request) {
	e := m.loadOr404(w, r)
	if e == nil {
		return
	}
	var in connInput
	if !decodeJSON(w, r, &in) {
		return
	}
	wasTrusted := e.l != nil && e.l.Trusted && e.l.TrustedURL == e.effectiveURL()
	c, err := in.apply(&e.c)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	c.ID = e.c.ID
	if _, err := m.st.SaveDynamicConnector(c); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	m.retrust(r.Context(), c.ID, wasTrusted)
	if ne, err := m.load(c.ID); err == nil && m.active(*ne) {
		m.checkOne(r.Context(), *ne, false)
	}
	m.changed(c.ID, 0, "已更新外部连接器 "+c.Name)
	m.writeView(w, c.ID)
}

func (m *Module) handleUpdateLocal(w http.ResponseWriter, r *http.Request) {
	e := m.loadOr404(w, r)
	if e == nil {
		return
	}
	var in localInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if e.l == nil {
		writeErr(w, http.StatusConflict, errors.New("请先在本机启用这个连接器"))
		return
	}
	wasTrusted := e.l.Trusted && e.l.TrustedURL == e.effectiveURL()
	l := *e.l
	if err := applyLocal(&l, in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if e.c.Scope == ConnectorScopePerDevice && l.OverrideBaseURL == "" && l.RuntimeMode != runtimeManaged {
		writeErr(w, http.StatusBadRequest, errors.New("每机一份的连接器需要填写本机地址"))
		return
	}
	if err := m.st.SaveDynamicConnectorLocal(l); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if !l.DevMode {
		m.forgetDev(e.c.ID)
	}
	m.embeds.revoke(e.c.ID) // address, trust or enablement may have changed: open embeds re-issue
	m.retrust(r.Context(), e.c.ID, wasTrusted)
	if l.RuntimeMode == runtimeManaged {
		if all, err := m.loadAll(); err == nil {
			m.startManaged(all) // enabling starts the process, disabling stops it
		}
	}
	if ne, err := m.load(e.c.ID); err == nil {
		if m.active(*ne) {
			m.checkOne(r.Context(), *ne, false)
		} else {
			m.mu.Lock()
			delete(m.status, e.c.ID)
			m.mu.Unlock()
		}
	}
	m.changed(e.c.ID, l.UINonce, "已更新本机连接器配置")
	m.writeView(w, e.c.ID)
}

type trustInput struct {
	localInput
	Confirm bool `json:"confirm"`
	// Grant: permissions / hosts the user approves while confirming (must be declared).
	GrantedPerms []string `json:"granted_perms"`
	GrantedHosts []string `json:"granted_hosts"`
}

type trustPreview struct {
	Manifest     *Manifest         `json:"manifest"`
	EffectiveURL string            `json:"effective_url"`
	NewPerms     []string          `json:"new_perms"`
	NewHosts     []string          `json:"new_hosts"`
	PermLabels   map[string]string `json:"perm_labels"`
}

// handleTrust enables a connector on this device or re-confirms trust: probe the
// effective address, check the manifest identity, show the permissions; confirm=true persists.
func (m *Module) handleTrust(w http.ResponseWriter, r *http.Request) {
	e := m.loadOr404(w, r)
	if e == nil {
		return
	}
	var in trustInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if e.c.RuntimeMode == runtimeManaged && !e.managed() {
		writeErr(w, http.StatusConflict, errors.New("托管型连接器需要先在本机安装（从 GitHub 一键安装，或导入同一个压缩包）"))
		return
	}
	l := DynamicConnectorLocal{ConnectorID: e.c.ID, Enabled: true, UINonce: 1}
	if e.l != nil {
		l = *e.l
	}
	if err := applyLocal(&l, in.localInput); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	eff := effectiveURL(e.c, &l)
	if eff == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请填写这台设备上的程序地址"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res, err := m.fetchManifest(ctx, e.c, eff, "")
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if e.c.ExpectedManifestID != "" && res.mf.ID != e.c.ExpectedManifestID {
		writeErr(w, http.StatusConflict, fmt.Errorf("身份不符：登记的是 %s，%s 返回的清单是 %s。请确认地址指向同一个程序", e.c.ExpectedManifestID, eff, res.mf.ID))
		return
	}
	newPerms := NormStringSet(minus(res.mf.Permissions, e.c.GrantedPerms))
	newHosts := NormStringSet(minus(res.mf.HostPermissions, e.c.GrantedHosts))
	if !in.Confirm {
		httpx.WriteJSON(w, http.StatusOK, trustPreview{Manifest: res.mf, EffectiveURL: eff, NewPerms: newPerms, NewHosts: newHosts, PermLabels: plugins.ConnectorPermLabels()})
		return
	}
	grantP := intersect(NormStringSet(in.GrantedPerms), newPerms)
	grantH := intersect(NormStringSet(in.GrantedHosts), newHosts)
	if len(grantP) > 0 || len(grantH) > 0 {
		if _, err := m.st.SetDynamicConnectorGrants(e.c.ID, append(e.c.GrantedPerms, grantP...), append(e.c.GrantedHosts, grantH...)); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	l.Trusted, l.TrustedURL, l.Enabled = true, eff, true
	normalized, _ := json.Marshal(res.mf)
	now := time.Now()
	if res.mf.Signature() != l.ManifestSig {
		l.UINonce++
	}
	l.CachedManifest, l.ManifestSig, l.ManifestETag, l.ManifestFetchedAt = normalized, res.mf.Signature(), res.etag, &now
	l.PendingPerms = minus(newPerms, grantP)
	l.PendingHosts = minus(newHosts, grantH)
	if err := m.st.SaveDynamicConnectorLocal(l); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if e.c.ExpectedManifestID == "" {
		c := e.c
		c.ExpectedManifestID = res.mf.ID
		_, _ = m.st.SaveDynamicConnector(c)
	}
	m.mu.Lock()
	delete(m.reasons, e.c.ID)
	m.lastFetch[e.c.ID] = now
	m.mu.Unlock()
	if ne, err := m.load(e.c.ID); err == nil {
		m.checkOne(r.Context(), *ne, false)
	}
	m.changed(e.c.ID, l.UINonce, "已在本机启用 "+title(*e))
	m.writeView(w, e.c.ID)
}

func minus(a, b []string) []string {
	out := []string{}
	for _, v := range a {
		if !contains(b, v) {
			out = append(out, v)
		}
	}
	return out
}

func (m *Module) handleDelete(w http.ResponseWriter, r *http.Request) {
	e := m.loadOr404(w, r)
	if e == nil {
		return
	}
	// Deleting only detaches the tool from the panel. The one exception is explicit: the user ticked
	// 「同时停止并删除生成的服务」 (remove_service=1), which only touches a unit this device generated.
	if r.URL.Query().Get("remove_service") == "1" {
		if m.LocalServicesAllowed != nil && !m.LocalServicesAllowed() {
			writeErr(w, http.StatusForbidden, errors.New("本机服务管理能力未开启，无法删除生成的服务"))
			return
		}
		if spec := specOf(e.l); spec != nil && m.Gen != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
			err := m.Gen.remove(ctx, *spec)
			cancel()
			if err != nil {
				writeErr(w, http.StatusInternalServerError, fmt.Errorf("删除生成的服务失败: %w", err))
				return
			}
		}
	}
	if e.c.RuntimeMode == runtimeManaged {
		// A managed connector's process and files belong to the panel: uninstall them with it.
		// Its private data directory is kept unless the user ticked 「同时删除数据」.
		m.removeManaged(*e, r.URL.Query().Get("purge_data") == "1")
	}
	if err := m.st.DeleteDynamicConnector(e.c.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	m.mu.Lock()
	delete(m.status, e.c.ID)
	delete(m.reasons, e.c.ID)
	delete(m.lastFetch, e.c.ID)
	m.mu.Unlock()
	m.forgetDev(e.c.ID)
	m.embeds.revoke(e.c.ID)
	m.changed(e.c.ID, 0, "已删除外部连接器 "+title(*e))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleRefresh(w http.ResponseWriter, r *http.Request) {
	e := m.loadOr404(w, r)
	if e == nil {
		return
	}
	if !m.active(*e) {
		writeErr(w, http.StatusConflict, errors.New("连接器未在本机启用或未确认信任"))
		return
	}
	st := m.checkOne(r.Context(), *e, true)
	if st.State != connector.StateOK {
		writeErr(w, http.StatusBadGateway, errors.New(st.Message))
		return
	}
	m.writeView(w, e.c.ID)
}

func (m *Module) handlePermissions(w http.ResponseWriter, r *http.Request) {
	e := m.loadOr404(w, r)
	if e == nil {
		return
	}
	var in struct {
		GrantedPerms []string `json:"granted_perms"`
		GrantedHosts []string `json:"granted_hosts"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	perms, hosts := NormStringSet(in.GrantedPerms), NormStringSet(in.GrantedHosts)
	if e.mf != nil {
		for _, p := range perms {
			if !contains(e.mf.Permissions, p) {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("清单未声明权限 %s", p))
				return
			}
		}
		for _, h := range hosts {
			if !contains(e.mf.HostPermissions, h) {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("清单未声明网络权限 %s", h))
				return
			}
		}
	} else if len(minus(perms, e.c.GrantedPerms)) > 0 || len(minus(hosts, e.c.GrantedHosts)) > 0 {
		writeErr(w, http.StatusConflict, errors.New("本机还没有拉取过清单，只能撤销权限"))
		return
	}
	if _, err := m.st.SetDynamicConnectorGrants(e.c.ID, perms, hosts); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if e.l != nil {
		l := *e.l
		l.PendingPerms, l.PendingHosts = minus(l.PendingPerms, perms), minus(l.PendingHosts, hosts)
		_ = m.st.SaveDynamicConnectorLocal(l)
	}
	m.changed(e.c.ID, 0, "已更新连接器权限")
	m.writeView(w, e.c.ID)
}

// ---------------------------------------------------------------- service control (via localsvc)

var serviceActions = map[string]string{"start": "启动", "stop": "停止", "restart": "重启"}

func (m *Module) runtimeOf(ctx context.Context, e entry) connector.Runtime {
	ref := serviceRefOf(e.l)
	if ref == nil || e.l.RuntimeMode != runtimeService {
		return connector.Runtime{State: connector.RuntimeUnknown, Services: []connector.ServiceRuntime{}}
	}
	sr := connector.ServiceRuntime{ServiceRef: *ref, State: connector.RuntimeUnknown}
	if m.Probe != nil {
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		sr = m.Probe(pctx, *ref)
		cancel()
		sr.ServiceRef = *ref
		if sr.State == "" {
			sr.State = connector.RuntimeUnknown
		}
	}
	return connector.Runtime{State: sr.State, Services: []connector.ServiceRuntime{sr}}
}

func (m *Module) handleRuntime(w http.ResponseWriter, r *http.Request) {
	e := m.loadOr404(w, r)
	if e == nil {
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"runtime": m.runtimeOf(r.Context(), *e)})
}

// handleService starts / stops / restarts the service bound on this device. Only the bound
// service can be controlled; deleting or disabling the connector never does this implicitly.
func (m *Module) handleService(w http.ResponseWriter, r *http.Request) {
	e := m.loadOr404(w, r)
	if e == nil {
		return
	}
	var in struct {
		Action string `json:"action"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	label, ok := serviceActions[in.Action]
	if !ok {
		writeErr(w, http.StatusBadRequest, errors.New("action 必须是 start / stop / restart"))
		return
	}
	ref := serviceRefOf(e.l)
	if ref == nil || e.l.RuntimeMode != runtimeService {
		writeErr(w, http.StatusConflict, errors.New("本机没有为这个连接器绑定系统服务"))
		return
	}
	if m.Control == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("本机服务模块不可用，无法控制服务"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	_, err := m.Control(ctx, *ref, in.Action)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrSudoRequired) {
			code = http.StatusForbidden
		}
		httpx.WriteJSON(w, code, map[string]any{"error": label + "失败：" + err.Error(), "sudo_required": errors.Is(err, ErrSudoRequired)})
		return
	}
	if in.Action != "stop" {
		// Give the program a moment, then re-check so the page can mount the UI right away.
		go func(id string) {
			time.Sleep(1500 * time.Millisecond)
			if ne, err := m.load(id); err == nil && m.active(*ne) {
				m.checkOne(context.Background(), *ne, false)
			}
		}(e.c.ID)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"runtime": m.runtimeOf(r.Context(), *e)})
}

// ---------------------------------------------------------------- declarative upstream settings (Plan §6.4)

func maskConnectorSettings(schema []plugins.SettingField, raw map[string]any) (map[string]any, []string) {
	vals := map[string]any{}
	secretsSet := []string{}
	for _, f := range schema {
		vals[f.Key] = f.Default
		v, ok := raw[f.Key]
		if !ok || v == nil {
			if f.Type == "secret" {
				vals[f.Key] = ""
			}
			continue
		}
		if f.Type == "secret" {
			switch sv := v.(type) {
			case string:
				if sv != "" {
					secretsSet = append(secretsSet, f.Key)
				}
			case bool:
				if sv {
					secretsSet = append(secretsSet, f.Key)
				}
			}
			vals[f.Key] = ""
			continue
		}
		vals[f.Key] = v
	}
	return vals, secretsSet
}

func unwrapUpstreamValues(body []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return map[string]any{}, nil
	}
	var top map[string]any
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, fmt.Errorf("上游设置接口返回的不是合法 JSON：%w", err)
	}
	if nested, ok := top["values"].(map[string]any); ok {
		return nested, nil
	}
	return top, nil
}

func (m *Module) fetchUpstreamSettings(ctx context.Context, e entry) (map[string]any, error) {
	target := strings.TrimRight(e.effectiveURL(), "/") + e.mf.SettingsPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	authorize(req, e.c)
	resp, err := m.client(15 * time.Second).Do(req)
	if err != nil {
		return nil, translateErr(e.effectiveURL(), err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, translateErr(e.effectiveURL(), err)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("读取上游设置失败（HTTP %d）", resp.StatusCode)
	}
	return unwrapUpstreamValues(raw)
}

func (m *Module) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	e := m.activeEntry(w, chi.URLParam(r, "id"))
	if e == nil {
		return
	}
	if e.mf == nil || len(e.mf.SettingsSchema) == 0 {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"schema": []plugins.SettingField{}, "values": map[string]any{}, "secrets_set": []string{}})
		return
	}
	if e.mf.SettingsPath == "" {
		vals, set := maskConnectorSettings(e.mf.SettingsSchema, map[string]any{})
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"schema": e.mf.SettingsSchema, "values": vals, "secrets_set": set, "readonly": true})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	upstreamVals, err := m.fetchUpstreamSettings(ctx, *e)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	vals, set := maskConnectorSettings(e.mf.SettingsSchema, upstreamVals)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"schema": e.mf.SettingsSchema, "values": vals, "secrets_set": set})
}

func (m *Module) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	e := m.activeEntry(w, chi.URLParam(r, "id"))
	if e == nil {
		return
	}
	if e.mf == nil || len(e.mf.SettingsSchema) == 0 || e.mf.SettingsPath == "" {
		writeErr(w, http.StatusBadRequest, errors.New("该外部连接器未声明可写入的 settings_path / settings_schema"))
		return
	}
	var in struct {
		Values map[string]any `json:"values"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	payload := map[string]any{}
	for _, f := range e.mf.SettingsSchema {
		v, present := in.Values[f.Key]
		if !present || v == nil {
			continue
		}
		nv, err := plugins.CoerceSetting(f, v)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if f.Type == "secret" {
			if s, _ := nv.(string); s == "" {
				continue // empty secret keeps upstream saved credential
			}
		}
		payload[f.Key] = nv
	}

	bodyBytes, _ := json.Marshal(payload)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	target := strings.TrimRight(e.effectiveURL(), "/") + e.mf.SettingsPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, bytes.NewReader(bodyBytes))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	authorize(req, e.c)
	resp, err := m.client(15 * time.Second).Do(req)
	if err != nil {
		writeErr(w, http.StatusBadGateway, translateErr(e.effectiveURL(), err))
		return
	}
	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("保存上游设置失败（HTTP %d）", resp.StatusCode))
		return
	}

	upstreamVals, err := unwrapUpstreamValues(rawResp)
	if err != nil || len(upstreamVals) == 0 {
		if fetched, ferr := m.fetchUpstreamSettings(ctx, *e); ferr == nil {
			upstreamVals = fetched
		} else {
			upstreamVals = payload
		}
	}
	vals, set := maskConnectorSettings(e.mf.SettingsSchema, upstreamVals)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"schema": e.mf.SettingsSchema, "values": vals, "secrets_set": set})
}
