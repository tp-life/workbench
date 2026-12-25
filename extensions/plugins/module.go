package plugins

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	"github.com/go-chi/chi/v5"
)

// Install states derived from the disk (never stored).
const (
	StateReady           = "ready"
	StatePendingDownload = "pending_download"
	StateLocalOnly       = "local_only"
	StateMissingDevDir   = "missing_dev_dir"
)

const (
	stageTTL       = 15 * time.Minute
	taskHeartbeat  = 3 * time.Minute
	janitorEvery   = 30 * time.Second
	settingsPrefix = "__settings."
)

// AIService generates text with the panel's configured model.
type AIService interface {
	Stream(ctx context.Context, req ai.Request, onDelta func(string)) (ai.Result, error)
}

// Store persists installed plugins, their KV and projected calendar items (SQLStore implements it).
type Store interface {
	ListPlugins() ([]Plugin, error)
	GetPlugin(id string) (*Plugin, error)
	SavePlugin(p Plugin) error
	SetPluginEnabled(id string, enabled bool) (*Plugin, error)
	SetPluginGrants(id string, perms, hosts []string, allowLocal *bool) (*Plugin, error)
	DeletePlugin(id string, purgeData bool) error

	ListPluginKV(pluginID string) ([]PluginKV, error)
	GetPluginKV(pluginID, key string) (*PluginKV, error)
	SetPluginKV(pluginID, key string, value json.RawMessage, secret, localOnly bool) error
	DeletePluginKV(pluginID, key string) error
	PluginKVUsage(pluginID string) (synced, local int64, err error)

	UpsertExternalItem(it ExternalItem) (*ExternalItem, error)
	DeleteExternalItem(pluginID, externalID string) error
	ListExternalItems(from, to time.Time) ([]ExternalItem, error)
	SetExternalItemReminded(id string, occ time.Time) error
}

var _ Store = (*SQLStore)(nil)

// Module is the plugin manager (kind "system").
type Module struct {
	st  Store
	dir string // <data dir>/plugins

	// HostVersion is the panel version ("dev" for local builds).
	HostVersion   string
	Events        *events.Bus
	ProxyResolver func(ctx context.Context) (string, error)
	AI            AIService
	Broker        *broker.Broker
	// GitHubToken returns the token used for GitHub Release installs (rate limits); optional.
	GitHubToken func() string
	// OnPurgeData removes a plugin's structured data when it is uninstalled with purge_data; optional.
	OnPurgeData func(pluginID string) error
	// ExternalItemsEvent is published when a plugin changes its projected calendar items ("" = none).
	ExternalItemsEvent string

	// GitHubBase / GitHubTransport / FetchTransport are overridden by tests.
	GitHubBase      string
	GitHubTransport http.RoundTripper
	FetchTransport  http.RoundTripper

	api        http.Handler
	hostRoutes []HostRoute

	mu     sync.Mutex
	staged map[string]*stagedInstall
	nonces map[string]int64
	tasks  map[string]*pluginTask

	stop chan struct{}
	done chan struct{}
}

type stagedInstall struct {
	token      string
	dir        string // staging directory (removed after install)
	root       string // package root inside dir
	manifest   *Manifest
	source     string
	repo       string
	ref        string
	releaseTag string
	expires    time.Time
}

type pluginTask struct {
	plugin string
	task   events.Task
	beat   time.Time
}

// New creates the manager storing packages under dir.
func New(st Store, dir string) *Module {
	_ = os.MkdirAll(dir, 0o755)
	return &Module{
		st: st, dir: dir, HostVersion: "dev", GitHubBase: "https://api.github.com",
		staged: map[string]*stagedInstall{}, nonces: map[string]int64{}, tasks: map[string]*pluginTask{},
	}
}

func (m *Module) ID() string { return "plugins" }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "前端插件", Kind: module.KindSystem, Enabled: true, State: "ok"}
}

// SetAPIHandler receives the panel router so host API calls can reuse the builtin handlers
// (validation, sync outbox hooks and change events stay in one place).
func (m *Module) SetAPIHandler(h http.Handler) { m.api = h }

// Start runs the task janitor and clears stale staging directories. It is safe to call more than once.
func (m *Module) Start() {
	m.mu.Lock()
	if m.stop != nil {
		m.mu.Unlock()
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	m.stop, m.done = stop, done
	m.mu.Unlock()
	_ = os.RemoveAll(filepath.Join(m.dir, ".staging"))
	go func() {
		defer close(done)
		t := time.NewTicker(janitorEvery)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				m.reapTasks(time.Now())
				m.reapStaged(time.Now())
			}
		}
	}()
}

func (m *Module) Close() error {
	m.mu.Lock()
	stop, done := m.stop, m.done
	m.stop, m.done = nil, nil
	m.mu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
	return nil
}

// Mount registers management routes and the plugin host API under /api.
func (m *Module) Mount(r chi.Router) {
	r.Get("/plugins", m.handleList)
	r.Post("/plugins/preview/zip", m.handlePreviewZip)
	r.Post("/plugins/preview/github", m.handlePreviewGitHub)
	r.Post("/plugins/install", m.handleInstall)
	r.Post("/plugins/dev/link", m.handleDevLink)
	r.Post("/plugins/{id}/reload", m.handleReload)
	r.Post("/plugins/{id}/download", m.handleDownload)
	r.Post("/plugins/{id}/toggle", m.handleToggle)
	r.Post("/plugins/{id}/update", m.handleUpdate)
	r.Put("/plugins/{id}/permissions", m.handlePermissions)
	r.Get("/plugins/{id}/settings", m.handleGetSettings)
	r.Put("/plugins/{id}/settings", m.handleSaveSettings)
	r.Delete("/plugins/{id}", m.handleDelete)
	r.Route("/plugin-host/v1/{id}", m.mountHost)
}

// MountRoot serves package files at /plugins/{id}/{version}/* behind the panel's API auth.
func (m *Module) MountRoot(r chi.Router, auth func(http.Handler) http.Handler) {
	r.With(auth).Get("/plugins/{id}/{version}/*", m.handleStatic)
	r.With(auth).Head("/plugins/{id}/{version}/*", m.handleStatic) // otherwise HEAD falls through to the SPA
}

// ---------------------------------------------------------------- views

// PluginView is one plugin as returned to the UI.
type PluginView struct {
	Plugin
	Manifest     *Manifest `json:"manifest"`
	InstallState string    `json:"install_state"`
	ReloadNonce  int64     `json:"reload_nonce,omitempty"`
	AssetBase    string    `json:"asset_base"`
	Warnings     []string  `json:"warnings,omitempty"`
}

func (m *Module) view(p Plugin) PluginView {
	v := PluginView{Plugin: p, InstallState: m.installState(p)}
	if mf, err := ParseManifest(p.Manifest); err == nil {
		v.Manifest = mf
	} else {
		v.Manifest = &Manifest{ID: p.ID, Name: p.Name, Version: p.Version, Entry: "index.js", Permissions: []string{}, HostPermissions: []string{}}
		v.Warnings = append(v.Warnings, "清单解析失败："+err.Error())
	}
	v.Plugin.Manifest = nil
	m.mu.Lock()
	v.ReloadNonce = m.nonces[p.ID]
	m.mu.Unlock()
	v.AssetBase = "/plugins/" + p.ID + "/" + p.Version + "/"
	if w := m.hostVersionWarning(v.Manifest); w != "" {
		v.Warnings = append(v.Warnings, w)
	}
	return v
}

func (m *Module) pluginRoot(p Plugin) string {
	if p.Source == PluginSourceDev {
		return p.DevPath
	}
	return filepath.Join(m.dir, p.ID, p.Version)
}

func (m *Module) installState(p Plugin) string {
	_, err := os.Stat(filepath.Join(m.pluginRoot(p), "manifest.json"))
	switch {
	case err == nil:
		return StateReady
	case p.Source == PluginSourceDev:
		return StateMissingDevDir
	case p.Source == PluginSourceGitHub:
		return StatePendingDownload
	default:
		return StateLocalOnly
	}
}

func (m *Module) hostVersionWarning(mf *Manifest) string {
	if mf == nil || mf.MinHostVersion == "" {
		return ""
	}
	if _, ok := ParseSemver(m.HostVersion); !ok {
		return fmt.Sprintf("插件要求宿主版本 ≥ %s，当前为开发构建（%s），已跳过版本检查", mf.MinHostVersion, m.HostVersion)
	}
	if CompareSemver(m.HostVersion, mf.MinHostVersion) < 0 {
		return fmt.Sprintf("插件要求宿主版本 ≥ %s，当前为 %s", mf.MinHostVersion, m.HostVersion)
	}
	return ""
}

// hostTooOld reports a blocking version mismatch (dev builds only warn).
func (m *Module) hostTooOld(mf *Manifest) error {
	if mf.MinHostVersion == "" {
		return nil
	}
	if _, ok := ParseSemver(m.HostVersion); !ok {
		return nil
	}
	if CompareSemver(m.HostVersion, mf.MinHostVersion) < 0 {
		return fmt.Errorf("插件要求宿主版本 ≥ %s，当前宿主为 %s，请先升级", mf.MinHostVersion, m.HostVersion)
	}
	return nil
}

type permView struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func (m *Module) permViews(perms []string) []permView {
	out := make([]permView, 0, len(perms))
	for _, p := range perms {
		out = append(out, permView{ID: p, Label: m.permLabel(p)})
	}
	return out
}

func (m *Module) handleList(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListPlugins()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]PluginView, 0, len(list))
	for _, p := range list {
		out = append(out, m.view(p))
	}
	var allPerms [][]string
	for _, pv := range out {
		allPerms = append(allPerms, pv.Manifest.Permissions, pv.GrantedPerms)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"plugins": out, "perm_labels": m.mergedPermLabels(allPerms...), "host_version": m.HostVersion})
}

// VisibleWidgets returns workbench block IDs of enabled, ready plugins (workspace layout).
func (m *Module) VisibleWidgets() []string {
	list, err := m.st.ListPlugins()
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range list {
		if !p.Enabled || m.installState(p) != StateReady {
			continue
		}
		if mf, err := ParseManifest(p.Manifest); err == nil {
			out = append(out, mf.WidgetBlockIDs()...)
		}
	}
	return out
}

// VisiblePages returns rail IDs ("plugin:<id>") of enabled plugins contributing a page
// (including pending_download ones, matching the frontend rail placeholder pages).
func (m *Module) VisiblePages() []string {
	list, err := m.st.ListPlugins()
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range list {
		if !p.Enabled {
			continue
		}
		if mf, err := ParseManifest(p.Manifest); err == nil && mf.Contributes.Page != nil {
			out = append(out, "plugin:"+p.ID)
		}
	}
	return out
}

// ---------------------------------------------------------------- events

func (m *Module) changed(id, summary string) {
	m.mu.Lock()
	nonce := m.nonces[id]
	m.mu.Unlock()
	m.Events.Publish(events.Event{Type: events.TypePluginsChanged, Source: m.ID(), Summary: summary,
		Payload: events.PluginChange{ID: id, Source: "local", ReloadNonce: nonce}})
}

func (m *Module) kvChanged(r *http.Request, id string, keys []string) {
	m.Events.Publish(events.Event{Type: events.TypePluginsKVChanged, Source: m.ID(), Summary: id,
		Payload: events.PluginChange{ID: id, Keys: keys, Source: "local", Origin: r.Header.Get("X-Dashbord-Tab")}})
}

// ---------------------------------------------------------------- staging & install

func newToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// stage unpacks a package into a staging directory and validates it.
func (m *Module) stage(data []byte, source, repo, ref, tag string) (*stagedInstall, error) {
	tok := newToken()
	dir := filepath.Join(m.dir, ".staging", tok)
	fail := func(err error) (*stagedInstall, error) {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if err := extractZip(data, dir); err != nil {
		return fail(err)
	}
	root, err := findPackageRoot(dir)
	if err != nil {
		return fail(err)
	}
	mf, _, err := readPackage(root)
	if err != nil {
		return fail(err)
	}
	if err := m.hostTooOld(mf); err != nil {
		return fail(err)
	}
	if err := m.checkCompiledOnlyPerms(mf); err != nil {
		return fail(err)
	}
	if cur, err := m.st.GetPlugin(mf.ID); err == nil && cur.Source == PluginSourceDev {
		return fail(fmt.Errorf("插件 %s 已以本地开发模式链接，请先卸载开发链接再安装", mf.ID))
	}
	st := &stagedInstall{token: tok, dir: dir, root: root, manifest: mf, source: source, repo: repo, ref: ref, releaseTag: tag, expires: time.Now().Add(stageTTL)}
	m.mu.Lock()
	m.staged[tok] = st
	m.mu.Unlock()
	return st, nil
}

func (m *Module) reapStaged(now time.Time) {
	m.mu.Lock()
	var old []*stagedInstall
	for k, s := range m.staged {
		if now.After(s.expires) {
			old = append(old, s)
			delete(m.staged, k)
		}
	}
	m.mu.Unlock()
	for _, s := range old {
		_ = os.RemoveAll(s.dir)
	}
}

func (m *Module) takeStaged(tok string) *stagedInstall {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.staged[tok]
	delete(m.staged, tok)
	if s != nil && time.Now().After(s.expires) {
		_ = os.RemoveAll(s.dir)
		return nil
	}
	return s
}

// Preview is returned by the preview endpoints.
type Preview struct {
	InstallToken string      `json:"install_token,omitempty"`
	Manifest     *Manifest   `json:"manifest,omitempty"`
	Permissions  []permView  `json:"permissions"`
	Hosts        []string    `json:"hosts"`
	Existing     *PluginView `json:"existing,omitempty"`
	PermDiff     *PermDiff   `json:"perm_diff,omitempty"`
	Warnings     []string    `json:"warnings,omitempty"`
	Source       string      `json:"source,omitempty"`
	Repo         string      `json:"repo,omitempty"`
	Ref          string      `json:"ref,omitempty"`
	ReleaseTag   string      `json:"release_tag,omitempty"`
	UpToDate     bool        `json:"up_to_date,omitempty"`
	Applied      *PluginView `json:"applied,omitempty"`
}

func (m *Module) preview(s *stagedInstall) Preview {
	p := Preview{
		InstallToken: s.token, Manifest: s.manifest, Permissions: m.permViews(s.manifest.Permissions), Hosts: s.manifest.HostPermissions,
		Source: s.source, Repo: s.repo, Ref: s.ref, ReleaseTag: s.releaseTag,
	}
	if w := m.hostVersionWarning(s.manifest); w != "" {
		p.Warnings = append(p.Warnings, w)
	}
	for _, h := range s.manifest.HostPermissions {
		if IsAllHosts(h) {
			p.Warnings = append(p.Warnings, fmt.Sprintf("该插件申请「完全网络访问」（%s）：可经面板服务端访问任意公网地址。请只为信任的插件授权；本机与局域网地址仍默认拦截。", h))
			break
		}
	}
	if cur, err := m.st.GetPlugin(s.manifest.ID); err == nil {
		v := m.view(*cur)
		p.Existing = &v
		d := DiffPerms(v.Manifest, s.manifest)
		p.PermDiff = &d
		if c := CompareSemver(s.manifest.Version, cur.Version); c < 0 {
			p.Warnings = append(p.Warnings, fmt.Sprintf("将从 %s 降级到 %s", cur.Version, s.manifest.Version))
		}
	}
	return p
}

// install moves a staged package into place (directory double-write: the new version directory
// is complete before the row switches, old versions are removed afterwards).
func (m *Module) install(s *stagedInstall) (*Plugin, error) {
	defer os.RemoveAll(s.dir)
	mf := s.manifest
	target := filepath.Join(m.dir, mf.ID, mf.Version)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return nil, err
	}
	tmp := target + ".new-" + s.token[:8]
	_ = os.RemoveAll(tmp)
	if err := os.Rename(s.root, tmp); err != nil {
		return nil, fmt.Errorf("落盘插件文件失败：%w", err)
	}
	_ = os.RemoveAll(target)
	if err := os.Rename(tmp, target); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, fmt.Errorf("落盘插件文件失败：%w", err)
	}
	raw, _ := json.Marshal(mf)
	p := Plugin{
		ID: mf.ID, Name: mf.Name, Version: mf.Version, Description: mf.Description, Author: mf.Author,
		Source: s.source, Repo: s.repo, Ref: s.ref, ReleaseTag: s.releaseTag, Enabled: true,
		Manifest: raw, GrantedPerms: mf.Permissions, GrantedHosts: mf.HostPermissions,
	}
	if cur, err := m.st.GetPlugin(mf.ID); err == nil {
		old, _ := ParseManifest(cur.Manifest)
		var oldPerms, oldHosts []string
		if old != nil {
			oldPerms, oldHosts = old.Permissions, old.HostPermissions
		}
		p.Enabled = cur.Enabled
		p.AllowLocalNetwork = cur.AllowLocalNetwork
		p.GrantedPerms = UpgradeGrants(cur.GrantedPerms, oldPerms, mf.Permissions)
		p.GrantedHosts = UpgradeGrants(cur.GrantedHosts, oldHosts, mf.HostPermissions)
		if s.source == PluginSourceGitHub && s.repo == "" {
			p.Repo, p.Ref = cur.Repo, cur.Ref
		}
	}
	if err := m.st.SavePlugin(p); err != nil {
		return nil, err
	}
	m.cleanupVersions(mf.ID, mf.Version)
	m.mu.Lock()
	m.nonces[mf.ID]++
	m.mu.Unlock()
	m.changed(mf.ID, "已安装插件 "+mf.Name+" "+mf.Version)
	return &p, nil
}

func (m *Module) cleanupVersions(id, keep string) {
	entries, err := os.ReadDir(filepath.Join(m.dir, id))
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Name() != keep {
			_ = os.RemoveAll(filepath.Join(m.dir, id, e.Name()))
		}
	}
}

func (m *Module) handlePreviewZip(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxPackageBytes+(1<<20))
	var data []byte
	var err error
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		f, _, ferr := r.FormFile("file")
		if ferr != nil {
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("读取上传文件失败：%w", ferr))
			return
		}
		defer f.Close()
		data, err = io.ReadAll(f)
	} else {
		data, err = io.ReadAll(r.Body)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("插件包超过 %d MB 上限或读取失败", MaxPackageBytes>>20))
		return
	}
	s, err := m.stage(data, PluginSourceLocal, "", "", "")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.preview(s))
}

func (m *Module) gh() *github {
	tok := ""
	if m.GitHubToken != nil {
		tok = m.GitHubToken()
	}
	return &github{base: strings.TrimRight(m.GitHubBase, "/"), token: tok, transport: m.GitHubTransport, proxy: m.ProxyResolver}
}

func (m *Module) stageGitHub(ctx context.Context, src GitHubSource) (*stagedInstall, error) {
	pkg, err := m.gh().download(ctx, src)
	if err != nil {
		return nil, err
	}
	return m.stage(pkg.Data, PluginSourceGitHub, src.Repo, src.Ref, pkg.ReleaseTag)
}

func (m *Module) handlePreviewGitHub(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Source string `json:"source"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	src, err := ParseGitHubSource(in.Source)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	s, err := m.stageGitHub(r.Context(), src)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.preview(s))
}

func (m *Module) handleInstall(w http.ResponseWriter, r *http.Request) {
	var in struct {
		InstallToken string `json:"install_token"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	s := m.takeStaged(in.InstallToken)
	if s == nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("安装预览已过期，请重新解析插件包"))
		return
	}
	p, err := m.install(s)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.view(*p))
}

// ---------------------------------------------------------------- dev link & reload

func expandHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

func (m *Module) handleDevLink(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	dir, err := filepath.Abs(expandHome(in.Path))
	if err != nil || strings.TrimSpace(in.Path) == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请填写本机插件目录"))
		return
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("目录 %s 不存在", dir))
		return
	}
	root, err := findPackageRoot(dir)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	mf, _, err := readPackage(root)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	cur, err := m.st.GetPlugin(mf.ID)
	if err == nil && cur.Source != PluginSourceDev {
		httpx.WriteErr(w, http.StatusConflict, fmt.Errorf("已安装 ID 为 %s 的正式插件，请先卸载再链接开发目录", mf.ID))
		return
	}
	raw, _ := json.Marshal(mf)
	// A developer's own directory: every declared permission is granted.
	p := Plugin{
		ID: mf.ID, Name: mf.Name, Version: mf.Version, Description: mf.Description, Author: mf.Author,
		Source: PluginSourceDev, DevPath: root, Enabled: true, Manifest: raw,
		GrantedPerms: mf.Permissions, GrantedHosts: mf.HostPermissions,
	}
	if cur != nil {
		p.Enabled, p.AllowLocalNetwork = cur.Enabled, cur.AllowLocalNetwork
	}
	if err := m.st.SavePlugin(p); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.mu.Lock()
	m.nonces[mf.ID]++
	m.mu.Unlock()
	m.changed(mf.ID, "已链接开发插件 "+mf.Name)
	httpx.WriteJSON(w, http.StatusOK, m.view(p))
}

func (m *Module) handleReload(w http.ResponseWriter, r *http.Request) {
	p, ok := m.loadPlugin(w, r)
	if !ok {
		return
	}
	if p.Source == PluginSourceDev {
		mf, _, err := readPackage(p.DevPath)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		if mf.ID != p.ID {
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("开发目录中的插件 id 已变为 %s，请重新链接", mf.ID))
			return
		}
		raw, _ := json.Marshal(mf)
		p.Name, p.Version, p.Description, p.Author, p.Manifest = mf.Name, mf.Version, mf.Description, mf.Author, raw
		p.GrantedPerms, p.GrantedHosts = mf.Permissions, mf.HostPermissions
		if err := m.st.SavePlugin(*p); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	m.mu.Lock()
	m.nonces[p.ID]++
	m.mu.Unlock()
	m.cancelTasks(p.ID, "插件已热重载")
	m.changed(p.ID, "已重新加载插件 "+p.Name)
	httpx.WriteJSON(w, http.StatusOK, m.view(*p))
}

// ---------------------------------------------------------------- download / update

func (m *Module) handleDownload(w http.ResponseWriter, r *http.Request) {
	p, ok := m.loadPlugin(w, r)
	if !ok {
		return
	}
	if p.Source != PluginSourceGitHub || p.Repo == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("只有 GitHub 来源的插件可以在本机重新拉取；本地 zip 插件请重新上传"))
		return
	}
	ref := p.ReleaseTag
	if ref == "" {
		ref = p.Ref
	}
	s, err := m.stageGitHub(r.Context(), GitHubSource{Repo: p.Repo, Ref: ref})
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	m.takeStaged(s.token)
	if s.manifest.ID != p.ID {
		_ = os.RemoveAll(s.dir)
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("仓库中的插件 id 为 %s，与记录的 %s 不一致", s.manifest.ID, p.ID))
		return
	}
	s.ref = p.Ref
	if s.manifest.Version == p.Version {
		// Same version: place the files only; the synced row (grants, enabled) stays untouched so
		// the download does not echo back to other devices.
		if err := m.placeFiles(s); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		m.changed(p.ID, "已拉取插件 "+p.Name)
		httpx.WriteJSON(w, http.StatusOK, m.view(*p))
		return
	}
	np, err := m.install(s)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.view(*np))
}

func (m *Module) placeFiles(s *stagedInstall) error {
	defer os.RemoveAll(s.dir)
	target := filepath.Join(m.dir, s.manifest.ID, s.manifest.Version)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	_ = os.RemoveAll(target)
	if err := os.Rename(s.root, target); err != nil {
		return fmt.Errorf("落盘插件文件失败：%w", err)
	}
	m.cleanupVersions(s.manifest.ID, s.manifest.Version)
	m.mu.Lock()
	m.nonces[s.manifest.ID]++
	m.mu.Unlock()
	return nil
}

func (m *Module) handleUpdate(w http.ResponseWriter, r *http.Request) {
	p, ok := m.loadPlugin(w, r)
	if !ok {
		return
	}
	if p.Source != PluginSourceGitHub || p.Repo == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("只有 GitHub 来源的插件支持在线检查更新"))
		return
	}
	s, err := m.stageGitHub(r.Context(), GitHubSource{Repo: p.Repo, Ref: p.Ref})
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	if s.manifest.ID != p.ID {
		m.takeStaged(s.token)
		_ = os.RemoveAll(s.dir)
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("仓库中的插件 id 为 %s，与已安装的 %s 不一致", s.manifest.ID, p.ID))
		return
	}
	if CompareSemver(s.manifest.Version, p.Version) <= 0 && m.installState(*p) == StateReady {
		m.takeStaged(s.token)
		_ = os.RemoveAll(s.dir)
		httpx.WriteJSON(w, http.StatusOK, Preview{UpToDate: true, Permissions: []permView{}, Hosts: []string{}})
		return
	}
	pv := m.preview(s)
	if pv.PermDiff != nil && pv.PermDiff.Expands() {
		httpx.WriteJSON(w, http.StatusOK, pv) // the user confirms the added permissions, then installs
		return
	}
	m.takeStaged(s.token)
	np, err := m.install(s)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	v := m.view(*np)
	pv.InstallToken, pv.Applied = "", &v
	httpx.WriteJSON(w, http.StatusOK, pv)
}

// ---------------------------------------------------------------- toggle / permissions / delete

func (m *Module) loadPlugin(w http.ResponseWriter, r *http.Request) (*Plugin, bool) {
	p, err := m.st.GetPlugin(chi.URLParam(r, "id"))
	if errors.Is(err, ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("插件不存在"))
		return nil, false
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return nil, false
	}
	return p, true
}

func (m *Module) handleToggle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	p, err := m.st.SetPluginEnabled(chi.URLParam(r, "id"), in.Enabled)
	if errors.Is(err, ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("插件不存在"))
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if !in.Enabled {
		m.cancelTasks(p.ID, "插件已停用")
	}
	verb := "已停用"
	if in.Enabled {
		verb = "已启用"
	}
	m.changed(p.ID, verb+"插件 "+p.Name)
	httpx.WriteJSON(w, http.StatusOK, m.view(*p))
}

func (m *Module) handlePermissions(w http.ResponseWriter, r *http.Request) {
	p, ok := m.loadPlugin(w, r)
	if !ok {
		return
	}
	var in struct {
		GrantedPerms      []string `json:"granted_perms"`
		GrantedHosts      []string `json:"granted_hosts"`
		AllowLocalNetwork *bool    `json:"allow_local_network"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	mf, err := ParseManifest(p.Manifest)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.GrantedPerms != nil {
		if extra := minus(uniqSorted(in.GrantedPerms), mf.Permissions); len(extra) > 0 {
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("权限 %s 未在插件清单中声明", strings.Join(extra, ", ")))
			return
		}
	}
	if in.GrantedHosts != nil {
		if extra := minus(uniqSorted(in.GrantedHosts), mf.HostPermissions); len(extra) > 0 {
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("域名 %s 未在插件清单中声明", strings.Join(extra, ", ")))
			return
		}
	}
	np, err := m.st.SetPluginGrants(p.ID, in.GrantedPerms, in.GrantedHosts, in.AllowLocalNetwork)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed(p.ID, "已调整插件权限 "+p.Name)
	httpx.WriteJSON(w, http.StatusOK, m.view(*np))
}

func (m *Module) handleDelete(w http.ResponseWriter, r *http.Request) {
	p, ok := m.loadPlugin(w, r)
	if !ok {
		return
	}
	purge := r.URL.Query().Get("purge_data") == "true" || r.URL.Query().Get("purge_data") == "1"
	m.cancelTasks(p.ID, "插件已卸载")
	if purge && m.OnPurgeData != nil {
		_ = m.OnPurgeData(p.ID)
	}
	if err := m.st.DeletePlugin(p.ID, purge); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	// Installed files only; a dev link never deletes the developer's directory.
	if err := os.RemoveAll(filepath.Join(m.dir, p.ID)); err != nil {
		log.Printf("[plugins] 删除插件目录失败 %s: %v", p.ID, err)
	}
	m.changed(p.ID, "已卸载插件 "+p.Name)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- declarative settings

func (m *Module) settingValues(p *Plugin, mf *Manifest, reveal bool) (map[string]any, []string) {
	vals := map[string]any{}
	var secretsSet []string
	for _, f := range mf.SettingsSchema {
		vals[f.Key] = f.Default
		kv, err := m.st.GetPluginKV(p.ID, settingsPrefix+f.Key)
		if err != nil {
			if f.Type == "secret" {
				vals[f.Key] = ""
			}
			continue
		}
		var v any
		_ = json.Unmarshal(kv.Value, &v)
		if f.Type == "secret" {
			if s, _ := v.(string); s != "" {
				secretsSet = append(secretsSet, f.Key)
			}
			if !reveal {
				v = ""
			}
		}
		vals[f.Key] = v
	}
	if secretsSet == nil {
		secretsSet = []string{}
	}
	return vals, secretsSet
}

func (m *Module) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	p, ok := m.loadPlugin(w, r)
	if !ok {
		return
	}
	mf, err := ParseManifest(p.Manifest)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	vals, set := m.settingValues(p, mf, false)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"schema": mf.SettingsSchema, "values": vals, "secrets_set": set})
}

func (m *Module) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	p, ok := m.loadPlugin(w, r)
	if !ok {
		return
	}
	mf, err := ParseManifest(p.Manifest)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var in struct {
		Values map[string]any `json:"values"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var keys []string
	for _, f := range mf.SettingsSchema {
		v, present := in.Values[f.Key]
		if !present || v == nil { // null leaves the saved value (e.g. an emptied number field)
			continue
		}
		nv, err := CoerceSetting(f, v)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		if f.Type == "secret" {
			if s, _ := nv.(string); s == "" {
				continue // empty keeps the saved secret
			}
		}
		raw, _ := json.Marshal(nv)
		if err := m.st.SetPluginKV(p.ID, settingsPrefix+f.Key, raw, f.Type == "secret", false); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		keys = append(keys, settingsPrefix+f.Key)
	}
	if len(keys) > 0 {
		m.kvChanged(r, p.ID, keys)
	}
	vals, set := m.settingValues(p, mf, false)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"schema": mf.SettingsSchema, "values": vals, "secrets_set": set})
}

// CoerceSetting validates and normalizes one declarative setting value against its SettingField schema.
func CoerceSetting(f SettingField, v any) (any, error) {
	switch f.Type {
	case "number":
		n, ok := v.(float64)
		if !ok {
			return nil, fmt.Errorf("设置 %s 必须是数字", f.Label)
		}
		if f.Min != nil && n < *f.Min || f.Max != nil && n > *f.Max {
			return nil, fmt.Errorf("设置 %s 超出允许范围", f.Label)
		}
		return n, nil
	case "boolean":
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("设置 %s 必须是开关值", f.Label)
		}
		return b, nil
	case "select":
		s, _ := v.(string)
		for _, o := range f.Options {
			if o.Value == s {
				return s, nil
			}
		}
		return nil, fmt.Errorf("设置 %s 的取值不在选项中", f.Label)
	default:
		s, ok := v.(string)
		if !ok && v != nil {
			return nil, fmt.Errorf("设置 %s 必须是文本", f.Label)
		}
		if len(s) > 8192 {
			return nil, fmt.Errorf("设置 %s 太长", f.Label)
		}
		return s, nil
	}
}

// ---------------------------------------------------------------- static hosting

var mimeByExt = map[string]string{
	".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
	".json": "application/json; charset=utf-8", ".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg",
	".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".ico": "image/x-icon", ".mp3": "audio/mpeg",
	".ogg": "audio/ogg", ".wav": "audio/wav", ".m4a": "audio/mp4", ".aac": "audio/aac", ".flac": "audio/flac",
	".mp4": "video/mp4", ".webm": "video/webm", ".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf",
	".txt": "text/plain; charset=utf-8", ".md": "text/markdown; charset=utf-8", ".wasm": "application/wasm",
	".map": "application/json; charset=utf-8", ".html": "text/plain; charset=utf-8",
}

func (m *Module) handleStatic(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetPlugin(chi.URLParam(r, "id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	rel := chi.URLParam(r, "*")
	if !SafeRelPath(rel) {
		http.NotFound(w, r)
		return
	}
	dev := p.Source == PluginSourceDev
	if !dev && chi.URLParam(r, "version") != p.Version {
		http.NotFound(w, r)
		return
	}
	root := m.pluginRoot(*p)
	full := filepath.Join(root, filepath.FromSlash(rel))
	if !strings.HasPrefix(full, filepath.Clean(root)+string(os.PathSeparator)) {
		http.NotFound(w, r)
		return
	}
	if dev {
		// A dev directory may use symlinks, but the resolved file must stay inside it.
		realRoot, err1 := filepath.EvalSymlinks(root)
		realFull, err2 := filepath.EvalSymlinks(full)
		if err1 != nil || err2 != nil || !strings.HasPrefix(realFull, realRoot+string(os.PathSeparator)) {
			http.NotFound(w, r)
			return
		}
	}
	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	ct := mimeByExt[strings.ToLower(filepath.Ext(full))]
	if ct == "" {
		ct = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	if dev {
		h.Set("Cache-Control", "no-store")
	} else {
		h.Set("Cache-Control", "private, max-age=31536000, immutable")
	}
	http.ServeContent(w, r, "", st.ModTime(), f)
}

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(v); err != nil {
		return fmt.Errorf("请求格式错误: %w", err)
	}
	return nil
}

func (m *Module) resolveCapTitle(capID string) string {
	if m.Broker == nil {
		return ""
	}
	if sp, _, _, ok := m.Broker.LookupCapability(capID); ok {
		return sp.Title
	}
	return ""
}

func (m *Module) permLabel(perm string) string {
	return PermissionLabel(perm, m.resolveCapTitle)
}

func (m *Module) mergedPermLabels(extraPerms ...[]string) map[string]string {
	out := permLabelsCopy()
	for _, list := range extraPerms {
		for _, p := range list {
			if _, exists := out[p]; !exists {
				out[p] = m.permLabel(p)
			}
		}
	}
	return out
}

func (m *Module) checkCompiledOnlyPerms(mf *Manifest) error {
	if m.Broker == nil || mf == nil {
		return nil
	}
	for _, p := range mf.Permissions {
		if strings.HasPrefix(p, "cap:") {
			capID := strings.TrimPrefix(p, "cap:")
			if sp, _, _, ok := m.Broker.LookupCapability(capID); ok && sp.Visibility == "compiled_only" {
				return fmt.Errorf("能力 %q 仅限宿主编译期内置模块调用，运行期扩展不可申请", capID)
			}
		}
	}
	return nil
}
