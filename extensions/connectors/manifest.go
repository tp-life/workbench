// Package extconn hosts dynamic external connectors: external
// programs that run on their own (this machine, the LAN or a remote server), keep their own data,
// and inject an ESM UI into the panel. Dashbord discovers them by pulling a manifest, proxies their
// API and UI assets same-origin (credentials injected server-side), checks per-device trust, and
// offers start/stop only through services the user bound on this device (never child processes).
package connectors

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/tp-life/workbench/connector"
	"github.com/tp-life/workbench/extensions/plugins"
)

// UI describes how the connector's UI is served by the external program.
type UI struct {
	Mode       string `json:"mode,omitempty"` // esm (default) | iframe
	BasePath   string `json:"base_path,omitempty"`
	Entry      string `json:"entry,omitempty"`
	Style      string `json:"style,omitempty"`
	Icon       string `json:"icon,omitempty"`
	ShadowDOM  *bool  `json:"shadow_dom,omitempty"`
	IframePath string `json:"iframe_path,omitempty"`
	// IframeBasePathAware declares that the program's pages work under an arbitrary path prefix
	// (relative URLs, or the X-Forwarded-Prefix request header). Required for embedding: the
	// proxy never rewrites HTML.
	IframeBasePathAware bool `json:"iframe_base_path_aware,omitempty"`
	// Bridge enables the Phase 4 Hybrid Bridge (`/sdk/dashbord-embed-sdk.js` + `channelNonce`
	// `postMessage` gateway) so a strictly sandboxed iframe (without `allow-same-origin`) can
	// request permission-gated host capabilities (`notify`, `media:*`, `capabilities`).
	Bridge   bool   `json:"bridge,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// InstallMethod is one declarative installation hint (shown only; never run by sync or refresh).
type InstallMethod struct {
	Kind    string   `json:"kind"` // docker | brew | github_release
	Image   string   `json:"image,omitempty"`
	Ports   []string `json:"ports,omitempty"`
	Formula string   `json:"formula,omitempty"`
	Repo    string   `json:"repo,omitempty"`
	Asset   string   `json:"asset,omitempty"`
	Bin     string   `json:"bin,omitempty"`
	Args    []string `json:"args,omitempty"`
}

// Install lists installation hints.
type Install struct {
	Docs    string          `json:"docs,omitempty"`
	Methods []InstallMethod `json:"methods,omitempty"`
}

// Manifest is an external program's dashbord-connector.json.
type Manifest struct {
	ManifestVersion int                    `json:"manifest_version"`
	ID              string                 `json:"id"`
	Name            string                 `json:"name"`
	Version         string                 `json:"version"`
	Description     string                 `json:"description,omitempty"`
	Author          string                 `json:"author,omitempty"`
	Homepage        string                 `json:"homepage,omitempty"`
	MinHostVersion  string                 `json:"min_host_version,omitempty"`
	HealthPath      string                 `json:"health_path,omitempty"`
	APIPrefix       string                 `json:"api_prefix,omitempty"`
	SyncPath        string                 `json:"sync_path,omitempty"`
	SettingsPath    string                 `json:"settings_path,omitempty"`
	SettingsSchema  []plugins.SettingField `json:"settings_schema,omitempty"`
	UI              UI                     `json:"ui"`
	Contributes     plugins.Contributes    `json:"contributes"`
	Permissions     []string               `json:"permissions"`
	HostPermissions []string               `json:"host_permissions"`
	Services        []connector.ServiceRef `json:"services,omitempty"`
	Install         *Install               `json:"install,omitempty"`
	// Runtime declares a managed connector (workbench-managed-v1): the host installs the program
	// from a package (GitHub release or local archive) and runs it as its own child process.
	Runtime *ManagedRuntime `json:"runtime,omitempty"`
}

// ManagedProtocol is the managed connector launch protocol (environment, transports, ready line).
const ManagedProtocol = "workbench-managed-v1"

// ManifestFileNames are the offline manifest names a package (or a release) may carry, in order
// of preference; the legacy name stays accepted.
var ManifestFileNames = []string{"workbench-connector.json", "dashbord-connector.json"}

// ManagedRuntime is the manifest's runtime section: how to launch the packaged program.
type ManagedRuntime struct {
	Protocol string `json:"protocol"`
	// Repo is the GitHub repository releases are published to (owner/name; optional, recorded as
	// the install source so other devices and upgrades can find the program again).
	Repo string `json:"repo,omitempty"`
	// Asset names the platform package of a release ({version} {os} {arch} {tag} placeholders).
	Asset string   `json:"asset,omitempty"`
	Bin   string   `json:"bin"`
	Args  []string `json:"args,omitempty"`
	// Transports the program can listen on (unix, tcp); Workbench picks preferred_transport when
	// the platform supports it, else falls back.
	Transports         []string `json:"transports,omitempty"`
	PreferredTransport string   `json:"preferred_transport,omitempty"`
	GracefulTimeoutSec int      `json:"graceful_timeout_sec,omitempty"`
	ReadyTimeoutSec    int      `json:"ready_timeout_sec,omitempty"`
}

func (rt *ManagedRuntime) validate() error {
	if rt.Protocol != ManagedProtocol {
		return fmt.Errorf("runtime.protocol 只支持 %s", ManagedProtocol)
	}
	if rt.Repo != "" && !repoRe.MatchString(rt.Repo) {
		return errors.New("runtime.repo 必须是 owner/name")
	}
	if rt.Asset != "" && !assetRe.MatchString(rt.Asset) {
		return errors.New("runtime.asset 不合法")
	}
	if !binRe.MatchString(rt.Bin) || rt.Bin == "." || rt.Bin == ".." {
		return errors.New("runtime.bin 不合法")
	}
	if len(rt.Args) > 32 {
		return errors.New("runtime.args 最多 32 项")
	}
	for _, a := range rt.Args {
		if len(a) > 512 || strings.ContainsRune(a, 0) {
			return errors.New("runtime.args 含有不合法的参数")
		}
	}
	if len(rt.Transports) == 0 {
		rt.Transports = []string{"tcp"}
	}
	seen := map[string]bool{}
	ts := []string{}
	for _, t := range rt.Transports {
		if t != "unix" && t != "tcp" {
			return fmt.Errorf("runtime.transports 只支持 unix / tcp（%q）", t)
		}
		if !seen[t] {
			seen[t] = true
			ts = append(ts, t)
		}
	}
	rt.Transports = ts
	if rt.PreferredTransport == "" {
		rt.PreferredTransport = ts[0]
	}
	if !seen[rt.PreferredTransport] {
		return errors.New("runtime.preferred_transport 必须是 transports 之一")
	}
	if rt.GracefulTimeoutSec == 0 {
		rt.GracefulTimeoutSec = 10
	}
	if rt.GracefulTimeoutSec < 1 || rt.GracefulTimeoutSec > 120 {
		return errors.New("runtime.graceful_timeout_sec 须在 1–120 之间")
	}
	if rt.ReadyTimeoutSec == 0 {
		rt.ReadyTimeoutSec = 20
	}
	if rt.ReadyTimeoutSec < 1 || rt.ReadyTimeoutSec > 300 {
		return errors.New("runtime.ready_timeout_sec 须在 1–300 之间")
	}
	return nil
}

const maxManifestBytes = 256 << 10

var (
	serviceRefRe = regexp.MustCompile(`^[A-Za-z0-9@._:/-]{1,200}$`)
	repoRe       = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	formulaRe    = regexp.MustCompile(`^[A-Za-z0-9@._+/-]{1,120}$`)
	imageRe      = regexp.MustCompile(`^[A-Za-z0-9._/:@-]{1,255}$`)
	assetRe      = regexp.MustCompile(`^[A-Za-z0-9._{}-]{1,200}$`)
	binRe        = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
)

// ParseManifest decodes and validates a connector manifest.
func ParseManifest(raw []byte) (*Manifest, error) {
	if len(raw) > maxManifestBytes {
		return nil, errors.New("清单超过 256 KiB 上限")
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("清单不是合法 JSON：%w", err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// iframePathCheck: the embedded start page may end with "/" (a directory index).
func iframePathCheck(p string) string {
	if len(p) > 1 && strings.HasSuffix(p, "/") && !strings.HasSuffix(p, "//") {
		return strings.TrimSuffix(p, "/")
	}
	return p
}

func checkPath(name, p string) error {
	if p == "" {
		return nil
	}
	if !plugins.SafeAPIPath(p) {
		return fmt.Errorf("%s %q 不合法：必须以 / 开头，且不能包含 ..、查询串或协议", name, p)
	}
	return nil
}

// Validate checks every field and normalizes defaults. The UI part is validated with the plugin
// manifest rules (IDs, entry, contributes, permissions, host patterns).
func (m *Manifest) Validate() error {
	if m.UI.Mode == "" {
		m.UI.Mode = "esm"
	}
	if m.UI.Mode != "esm" && m.UI.Mode != "iframe" {
		return fmt.Errorf("ui.mode %q 不支持（esm / iframe）", m.UI.Mode)
	}
	if m.UI.Mode == "iframe" {
		// The embedded page is the program's own UI: no host API, no ESM, a single page.
		if m.UI.IframePath == "" {
			m.UI.IframePath = "/"
		}
		if len(m.Contributes.Widgets) > 0 || m.Contributes.RightDock != nil || len(m.Contributes.NoteReferences) > 0 {
			return errors.New("iframe 模式只能提供一个页面（contributes.page），工作台组件、右侧面板和引用芯片需要 esm 模式")
		}
		if m.Contributes.Page == nil {
			m.Contributes.Page = &plugins.PageContribution{Title: m.Name}
		}
		if !m.UI.Bridge {
			m.Permissions, m.HostPermissions = nil, nil
		}
	}
	if m.UI.BasePath == "" {
		m.UI.BasePath = "/dashbord-ui"
	}
	m.UI.BasePath = strings.TrimRight(m.UI.BasePath, "/")
	if m.UI.BasePath == "" {
		m.UI.BasePath = "/"
	}
	m.APIPrefix = strings.TrimRight(m.APIPrefix, "/")
	m.SyncPath = strings.TrimRight(strings.TrimSpace(m.SyncPath), "/")
	m.SettingsPath = strings.TrimSpace(m.SettingsPath)
	for _, p := range []struct{ name, v string }{
		{"health_path", m.HealthPath},
		{"api_prefix", m.APIPrefix},
		{"sync_path", m.SyncPath},
		{"settings_path", m.SettingsPath},
		{"ui.base_path", m.UI.BasePath},
		{"ui.iframe_path", iframePathCheck(m.UI.IframePath)},
	} {
		if err := checkPath(p.name, p.v); err != nil {
			return err
		}
	}
	// Connectors keep their KV upstream; Tier 2 structured collections (`collections`) remain optional.
	perms := []string{}
	for _, p := range m.Permissions {
		if p != plugins.PermStorage && p != plugins.PermStorageSecret {
			perms = append(perms, p)
		}
	}
	pm := plugins.Manifest{
		ManifestVersion: m.ManifestVersion, ID: m.ID, Name: m.Name, Version: m.Version, Description: m.Description,
		Author: m.Author, Homepage: m.Homepage, MinHostVersion: m.MinHostVersion,
		Entry: m.UI.Entry, Style: m.UI.Style, Icon: m.UI.Icon, ShadowDOM: m.UI.ShadowDOM,
		Permissions: perms, HostPermissions: m.HostPermissions, SettingsSchema: m.SettingsSchema, Contributes: m.Contributes,
	}
	if err := pm.Validate(); err != nil {
		return errors.New(strings.ReplaceAll(err.Error(), "插件", "连接器"))
	}
	m.ManifestVersion, m.ID, m.Name = pm.ManifestVersion, pm.ID, pm.Name
	m.UI.Entry, m.Permissions, m.HostPermissions, m.SettingsSchema, m.Contributes = pm.Entry, pm.Permissions, pm.HostPermissions, pm.SettingsSchema, pm.Contributes
	if m.UI.Mode == "iframe" {
		m.UI.Entry, m.UI.Style = "", ""
	}
	if m.Homepage != "" && !strings.HasPrefix(m.Homepage, "https://") && !strings.HasPrefix(m.Homepage, "http://") {
		m.Homepage = ""
	}

	for i := range m.Services {
		s := &m.Services[i]
		switch s.Kind {
		case "systemd", "launchd", "brew", "docker":
		default:
			return fmt.Errorf("services[%d].kind %q 不支持（systemd / launchd / brew / docker）", i, s.Kind)
		}
		if s.Scope == "" {
			s.Scope = "user"
		}
		if s.Scope != "user" && s.Scope != "system" {
			return fmt.Errorf("services[%d].scope 只能是 user / system", i)
		}
		if !serviceRefRe.MatchString(s.Ref) {
			return fmt.Errorf("services[%d].ref %q 不合法", i, s.Ref)
		}
		if strings.TrimSpace(s.Name) == "" {
			s.Name = s.Ref
		}
	}
	if m.Runtime != nil {
		if err := m.Runtime.validate(); err != nil {
			return err
		}
	}
	if m.Install != nil {
		if m.Install.Docs != "" && !strings.HasPrefix(m.Install.Docs, "https://") && !strings.HasPrefix(m.Install.Docs, "http://") {
			return errors.New("install.docs 必须是 http(s) 链接")
		}
		for i, im := range m.Install.Methods {
			if err := validateInstall(im); err != nil {
				return fmt.Errorf("install.methods[%d]：%v", i, err)
			}
		}
	}
	return nil
}

func validateInstall(im InstallMethod) error {
	switch im.Kind {
	case "docker":
		if !imageRe.MatchString(im.Image) {
			return errors.New("docker.image 不合法")
		}
		name := im.Image
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		if !strings.Contains(im.Image, "@sha256:") && (!strings.Contains(name, ":") || strings.HasSuffix(name, ":latest")) {
			return errors.New("docker.image 必须固定 tag 或 digest（不能是 latest）")
		}
		for _, p := range im.Ports {
			if !regexp.MustCompile(`^[0-9.:]+(/(tcp|udp))?$`).MatchString(p) {
				return fmt.Errorf("端口映射 %q 不合法", p)
			}
		}
	case "brew":
		if !formulaRe.MatchString(im.Formula) {
			return errors.New("brew.formula 不合法")
		}
	case "github_release":
		if !repoRe.MatchString(im.Repo) {
			return errors.New("github_release.repo 必须是 owner/name")
		}
		if im.Asset != "" && !assetRe.MatchString(im.Asset) {
			return errors.New("github_release.asset 不合法")
		}
		if im.Bin != "" && !binRe.MatchString(im.Bin) {
			return errors.New("github_release.bin 不合法")
		}
	default:
		return fmt.Errorf("不支持的安装方式 %q（仅 docker / brew / github_release，不接受任意脚本）", im.Kind)
	}
	return nil
}

// PluginManifest is the manifest in the shape the frontend plugin runtime understands.
func (m *Manifest) PluginManifest() plugins.Manifest {
	return plugins.Manifest{
		ManifestVersion: m.ManifestVersion, ID: m.ID, Name: m.Name, Version: m.Version, Description: m.Description,
		Author: m.Author, Homepage: m.Homepage, MinHostVersion: m.MinHostVersion,
		Entry: m.UI.Entry, Style: m.UI.Style, Icon: m.UI.Icon, ShadowDOM: m.UI.ShadowDOM,
		Permissions: m.Permissions, HostPermissions: m.HostPermissions, SettingsSchema: m.SettingsSchema, Contributes: m.Contributes,
	}
}

// InstallHints is the portable snapshot of the manifest's homepage and install hints (synced so
// other devices can show how to install the tool before they ever reach it).
func (m *Manifest) InstallHints() json.RawMessage {
	h := map[string]any{}
	if m.Homepage != "" {
		h["homepage"] = m.Homepage
	}
	if m.Install != nil && (m.Install.Docs != "" || len(m.Install.Methods) > 0) {
		h["install"] = m.Install
	}
	if len(m.Services) > 0 {
		h["services"] = m.Services
	}
	b, _ := json.Marshal(h)
	return b
}

// Signature identifies a manifest revision (version, ui.revision and the normalized document).
func (m *Manifest) Signature() string {
	raw, _ := json.Marshal(m)
	sum := sha256.Sum256([]byte(m.Version + "\x00" + m.UI.Revision + "\x00" + string(raw)))
	return hex.EncodeToString(sum[:])
}
