// Package plugins hosts frontend ESM plugins: package install (GitHub / zip / dev directory),
// Manifest v1 & v2 parsing, activation_events, capability/slot declarations, permission checks,
// and the plugin host API.
package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/tp-life/workbench/module"
)

// Permissions a manifest may declare.
const (
	PermStorage       = "storage"
	PermStorageSecret = "storage:secret"
	PermCollections   = "collections"
	PermMediaMain     = "media:main"
	PermMediaAmbient  = "media:ambient"
	PermNotify        = "notify"
	PermTasks         = "tasks"
	PermActivity      = "activity"
	PermAIInvoke      = "ai:invoke"
)

// PermLabels describes every known permission (shown at install time): the kernel's own plus
// those the host registers with RegisterPermission for its host routes.
// Versioned capability permissions ("cap:<module>.<action>.v<N>") are validated dynamically via IsValidPermission.
var PermLabels = map[string]string{
	PermStorage:       "读写插件隔离存储",
	PermStorageSecret: "加密保存敏感数据（受多端同步凭据开关保护）",
	PermCollections:   "使用结构化多端同步集合（Tier 2）",
	PermMediaMain:     "使用全局主音轨播放器（播客/流媒体）",
	PermMediaAmbient:  "使用全局环境白噪音轨（支持自动闪避）",
	PermNotify:        "发送通知中心消息与弹窗提醒",
	PermTasks:         "在顶栏任务托盘上报后台任务",
	PermActivity:      "写入最近活动记录",
	PermAIInvoke:      "使用面板已配置的 AI 模型（不暴露 API Key）",
}

// reservedIDs are shell routes and management path segments; hosts add their module IDs with
// ReserveIDs so plugins and connectors cannot shadow them.
var reservedIDs = map[string]bool{
	"home": true, "plugins": true, "extensions": true, "settings": true, "connectors": true,
	"preview": true, "install": true, "dev": true, "api": true, "plugin-host": true, "sync": true,
	"workspace": true, "ai": true, "activity": true, "broker": true, "module-data": true,
}

var registryMu sync.RWMutex

// RegisterPermission declares a host permission (e.g. one guarding a HostRoute) with its install
// time label. Call during startup, before plugins are installed or listed.
func RegisterPermission(perm, label string) {
	registryMu.Lock()
	defer registryMu.Unlock()
	PermLabels[perm] = label
}

// ReserveIDs keeps plugin / connector IDs from shadowing host modules and routes.
func ReserveIDs(ids ...string) {
	registryMu.Lock()
	defer registryMu.Unlock()
	for _, id := range ids {
		reservedIDs[id] = true
	}
}

func permLabel(perm string) (string, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	l, ok := PermLabels[perm]
	return l, ok
}

func isReserved(id string) bool {
	registryMu.RLock()
	defer registryMu.RUnlock()
	return reservedIDs[id]
}

func permLabelsCopy() map[string]string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make(map[string]string, len(PermLabels))
	for k, v := range PermLabels {
		out[k] = v
	}
	return out
}

var (
	idRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)
	semverRe   = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)
	subIDRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
	slotIDRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{2,95}$`)
	capPermRe  = regexp.MustCompile(`^cap:([a-z0-9][a-z0-9-]*\.[a-z0-9_.]+\.v[1-9][0-9]*)$`)
	capSpecRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*\.[a-z0-9_.]+\.v[1-9][0-9]*$`)
	actEventRe = regexp.MustCompile(`^(onStartupFinished|\*|onRightDock|onPage:[a-z0-9][a-z0-9_-]{0,47}|onWidget:[a-z0-9][a-z0-9_-]{0,47}|onCommand:[a-z0-9][a-z0-9_.:-]{0,63}|onCapability:[a-z0-9][a-z0-9-]*\.[a-z0-9_.]+\.v[1-9][0-9]*|onSlot:[a-z0-9][a-z0-9_.-]{2,95})$`)
	settingKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)
	relPathRe  = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
)

// IsValidPermission reports whether perm is a known built-in permission or a valid "cap:<id>" capability grant.
func IsValidPermission(perm string) bool {
	if _, ok := permLabel(perm); ok {
		return true
	}
	return capPermRe.MatchString(perm)
}

// PermissionLabel returns a human-readable label for perm (resolving dynamic capability titles when provided).
func PermissionLabel(perm string, resolveCapTitle func(capID string) string) string {
	if lbl, ok := permLabel(perm); ok {
		return lbl
	}
	if m := capPermRe.FindStringSubmatch(perm); m != nil {
		capID := m[1]
		if resolveCapTitle != nil {
			if t := strings.TrimSpace(resolveCapTitle(capID)); t != "" {
				return fmt.Sprintf("调用模块能力：%s（%s）", t, capID)
			}
		}
		return fmt.Sprintf("调用跨模块能力：%s", capID)
	}
	return perm
}

// SettingField is one declarative setting rendered by the extension center.
type SettingField struct {
	Key         string          `json:"key"`
	Type        string          `json:"type"` // text | secret | number | boolean | select
	Label       string          `json:"label"`
	Description string          `json:"description,omitempty"`
	Default     any             `json:"default,omitempty"`
	Min         *float64        `json:"min,omitempty"`
	Max         *float64        `json:"max,omitempty"`
	Options     []SettingOption `json:"options,omitempty"`
	Placeholder string          `json:"placeholder,omitempty"`
}

// SettingOption is one choice of a select setting.
type SettingOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// PageContribution adds a rail entry and a page.
type PageContribution struct {
	Title string `json:"title"`
	Icon  string `json:"icon,omitempty"`
	Sub   string `json:"sub,omitempty"`
	Group string `json:"group,omitempty"`
}

// WidgetContribution adds a workbench home block.
type WidgetContribution struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	DefaultSpan int    `json:"default_span,omitempty"`
	AllowSide   bool   `json:"allow_side,omitempty"`
	Priority    int    `json:"priority,omitempty"`
}

// DockContribution adds a right dock panel.
type DockContribution struct {
	Title        string `json:"title"`
	Icon         string `json:"icon,omitempty"`
	DefaultWidth int    `json:"default_width,omitempty"`
	Persistent   bool   `json:"persistent,omitempty"`
}

// NoteRefContribution adds a note reference kind.
type NoteRefContribution struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	Mode  string `json:"mode"` // chip | block
}

// ConsumedCapability declares an optional or required capability dependency in Manifest v2.
type ConsumedCapability struct {
	ID       string `json:"id"`
	Optional bool   `json:"optional,omitempty"`
}

// ProvidesSection lists capabilities and extension slots exported by a Manifest v2 module/plugin.
type ProvidesSection struct {
	Capabilities []module.CapabilitySpec `json:"capabilities,omitempty"`
	Slots        []module.SlotSpec       `json:"slots,omitempty"`
}

// ConsumesSection lists capabilities consumed by a Manifest v2 module/plugin.
type ConsumesSection struct {
	Capabilities []ConsumedCapability `json:"capabilities,omitempty"`
}

// Contributes lists the UI extension points a plugin uses.
type Contributes struct {
	Page           *PageContribution         `json:"page,omitempty"`
	Widgets        []WidgetContribution      `json:"widgets,omitempty"`
	RightDock      *DockContribution         `json:"right_dock,omitempty"`
	NoteReferences []NoteRefContribution     `json:"note_references,omitempty"`
	Slots          []module.SlotContribution `json:"slots,omitempty"`
}

// Manifest is a plugin's manifest.json (supports v1 and v2).
type Manifest struct {
	ManifestVersion  int              `json:"manifest_version"`
	ID               string           `json:"id"`
	Name             string           `json:"name"`
	Version          string           `json:"version"`
	Description      string           `json:"description,omitempty"`
	Author           string           `json:"author,omitempty"`
	Homepage         string           `json:"homepage,omitempty"`
	MinHostVersion   string           `json:"min_host_version,omitempty"`
	Entry            string           `json:"entry"`
	Style            string           `json:"style,omitempty"`
	Icon             string           `json:"icon,omitempty"`
	ShadowDOM        *bool            `json:"shadow_dom,omitempty"`
	ActivationEvents []string         `json:"activation_events,omitempty"`
	Permissions      []string         `json:"permissions"`
	HostPermissions  []string         `json:"host_permissions"`
	Provides         *ProvidesSection `json:"provides,omitempty"`
	Consumes         *ConsumesSection `json:"consumes,omitempty"`
	SettingsSchema   []SettingField   `json:"settings_schema,omitempty"`
	Contributes      Contributes      `json:"contributes"`
}

// ParseManifest decodes and validates manifest.json.
func ParseManifest(raw []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("manifest.json 不是合法 JSON：%w", err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// Validate checks field constraints and normalises lists across Manifest v1 and v2.
func (m *Manifest) Validate() error {
	if m.ManifestVersion == 0 {
		m.ManifestVersion = 1
	}
	if m.ManifestVersion != 1 && m.ManifestVersion != 2 {
		return fmt.Errorf("不支持的 manifest_version %d（支持 1 或 2）", m.ManifestVersion)
	}
	m.ID = strings.TrimSpace(m.ID)
	if !idRe.MatchString(m.ID) {
		return fmt.Errorf("插件 id %q 不合法：需匹配 ^[a-z0-9][a-z0-9-]{1,47}$", m.ID)
	}
	if isReserved(m.ID) {
		return fmt.Errorf("插件 id %q 与内置模块或保留路由冲突", m.ID)
	}
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		return errors.New("manifest.json 缺少 name")
	}
	if _, ok := ParseSemver(m.Version); !ok {
		return fmt.Errorf("version %q 不是合法的 SemVer（如 1.0.0）", m.Version)
	}
	if m.MinHostVersion != "" {
		if _, ok := ParseSemver(m.MinHostVersion); !ok {
			return fmt.Errorf("min_host_version %q 不是合法的 SemVer", m.MinHostVersion)
		}
	}
	if m.Entry == "" {
		m.Entry = "index.js"
	}
	for _, p := range []struct{ name, v string }{{"entry", m.Entry}, {"style", m.Style}, {"icon", m.Icon}} {
		if p.v == "" {
			continue
		}
		if !SafeRelPath(p.v) {
			return fmt.Errorf("%s 路径 %q 不合法", p.name, p.v)
		}
	}
	if !strings.HasSuffix(m.Entry, ".js") && !strings.HasSuffix(m.Entry, ".mjs") {
		return fmt.Errorf("entry %q 必须是 .js / .mjs 文件", m.Entry)
	}

	if len(m.ActivationEvents) > 0 {
		events := uniqSorted(m.ActivationEvents)
		for _, ev := range events {
			if !actEventRe.MatchString(ev) {
				return fmt.Errorf("activation_events %q 格式不合法", ev)
			}
		}
		m.ActivationEvents = events
	}

	perms := uniqSorted(m.Permissions)
	for _, p := range perms {
		if !IsValidPermission(p) {
			return fmt.Errorf("未知权限 %q", p)
		}
	}
	m.Permissions = perms

	if m.Provides != nil {
		for i := range m.Provides.Capabilities {
			capSpec := &m.Provides.Capabilities[i]
			if !capSpecRe.MatchString(capSpec.ID) {
				return fmt.Errorf("provides.capabilities id %q 不合法（需形如 <plugin>.<action>.v1）", capSpec.ID)
			}
			if !strings.HasPrefix(capSpec.ID, m.ID+".") {
				return fmt.Errorf("provides.capabilities id %q 必须以插件自身 ID %q. 开头", capSpec.ID, m.ID)
			}
			if capSpec.Visibility == "compiled_only" {
				return fmt.Errorf("运行期插件不能声明 compiled_only 能力 %q", capSpec.ID)
			}
			if capSpec.Visibility == "" {
				capSpec.Visibility = "public"
			}
			if strings.TrimSpace(capSpec.Title) == "" {
				capSpec.Title = capSpec.ID
			}
		}
		for i := range m.Provides.Slots {
			s := &m.Provides.Slots[i]
			if !slotIDRe.MatchString(s.ID) {
				return fmt.Errorf("provides.slots id %q 不合法", s.ID)
			}
			if strings.TrimSpace(s.Title) == "" {
				s.Title = s.ID
			}
		}
	}

	if m.Consumes != nil {
		for _, cc := range m.Consumes.Capabilities {
			if !capSpecRe.MatchString(cc.ID) {
				return fmt.Errorf("consumes.capabilities id %q 不合法", cc.ID)
			}
		}
	}

	hosts := uniqSorted(m.HostPermissions)
	for _, h := range hosts {
		if _, err := compilePattern(h); err != nil {
			return fmt.Errorf("host_permissions %q 不合法：%v", h, err)
		}
	}
	m.HostPermissions = hosts
	seenKey := map[string]bool{}
	for i := range m.SettingsSchema {
		f := &m.SettingsSchema[i]
		if !settingKey.MatchString(f.Key) || seenKey[f.Key] {
			return fmt.Errorf("settings_schema 键 %q 不合法或重复", f.Key)
		}
		seenKey[f.Key] = true
		switch f.Type {
		case "text", "number", "boolean", "secret":
			// Secret settings are sealed at rest and read back through the plugin's own settings API.
		case "select":
			if len(f.Options) == 0 {
				return fmt.Errorf("settings_schema %q 为 select 类型但缺少 options", f.Key)
			}
		default:
			return fmt.Errorf("settings_schema %q 类型 %q 不支持", f.Key, f.Type)
		}
		if strings.TrimSpace(f.Label) == "" {
			f.Label = f.Key
		}
	}
	c := &m.Contributes
	if c.Page != nil && strings.TrimSpace(c.Page.Title) == "" {
		c.Page.Title = m.Name
	}
	seenW := map[string]bool{}
	for i := range c.Widgets {
		w := &c.Widgets[i]
		if !subIDRe.MatchString(w.ID) || seenW[w.ID] {
			return fmt.Errorf("小组件 id %q 不合法或重复", w.ID)
		}
		seenW[w.ID] = true
		switch w.DefaultSpan {
		case 3, 4, 6, 8, 12:
		default:
			w.DefaultSpan = 4
		}
		if strings.TrimSpace(w.Title) == "" {
			w.Title = m.Name
		}
	}
	if d := c.RightDock; d != nil {
		if strings.TrimSpace(d.Title) == "" {
			d.Title = m.Name
		}
		if d.DefaultWidth < 260 || d.DefaultWidth > 480 {
			d.DefaultWidth = 320
		}
	}
	seenR := map[string]bool{}
	for i := range c.NoteReferences {
		r := &c.NoteReferences[i]
		if !subIDRe.MatchString(r.Kind) || seenR[r.Kind] {
			return fmt.Errorf("引用 kind %q 不合法或重复", r.Kind)
		}
		seenR[r.Kind] = true
		if r.Mode != "chip" && r.Mode != "block" {
			r.Mode = "chip"
		}
		if strings.TrimSpace(r.Label) == "" {
			r.Label = r.Kind
		}
	}
	seenSlotContrib := map[string]bool{}
	for i := range c.Slots {
		sc := &c.Slots[i]
		if !slotIDRe.MatchString(sc.Target) || !subIDRe.MatchString(sc.ID) {
			return fmt.Errorf("contributes.slots 项 %q -> %q 不合法", sc.ID, sc.Target)
		}
		key := sc.Target + ":" + sc.ID
		if seenSlotContrib[key] {
			return fmt.Errorf("contributes.slots 项 %q 重复", key)
		}
		seenSlotContrib[key] = true
		if strings.TrimSpace(sc.Label) == "" {
			sc.Label = sc.ID
		}
	}
	return nil
}

// EffectiveActivationEvents returns the plugin's activation triggers, defaulting Manifest v1
// (or empty lists) to ["onStartupFinished"] for 100% backward compatibility.
func (m *Manifest) EffectiveActivationEvents() []string {
	if len(m.ActivationEvents) > 0 {
		return m.ActivationEvents
	}
	return []string{"onStartupFinished"}
}

// ShadowEnabled reports whether UI mounts use a ShadowRoot (default true).
func (m *Manifest) ShadowEnabled() bool { return m.ShadowDOM == nil || *m.ShadowDOM }

// WidgetBlockIDs returns the workbench block IDs of the manifest's widgets.
func (m *Manifest) WidgetBlockIDs() []string {
	out := make([]string, 0, len(m.Contributes.Widgets))
	for _, w := range m.Contributes.Widgets {
		out = append(out, WidgetBlockID(m.ID, w.ID))
	}
	return out
}

// WidgetBlockID is the workbench layout ID of a plugin widget.
func WidgetBlockID(pluginID, widgetID string) string { return "plugin:" + pluginID + ":" + widgetID }

// SafeRelPath reports whether p is a clean relative path inside the package.
func SafeRelPath(p string) bool {
	if !relPathRe.MatchString(p) || strings.HasPrefix(p, "/") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func uniqSorted(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// minus returns the items of a not in b.
func minus(a, b []string) []string {
	out := []string{}
	for _, v := range a {
		if !containsStr(b, v) {
			out = append(out, v)
		}
	}
	return out
}

func intersect(a, b []string) []string {
	out := []string{}
	for _, v := range a {
		if containsStr(b, v) {
			out = append(out, v)
		}
	}
	return out
}

// PermDiff lists what an upgrade adds over the previous manifest.
type PermDiff struct {
	AddedPerms   []string `json:"added_perms"`
	AddedHosts   []string `json:"added_hosts"`
	RemovedPerms []string `json:"removed_perms"`
	RemovedHosts []string `json:"removed_hosts"`
}

// Expands reports whether the upgrade asks for anything new.
func (d PermDiff) Expands() bool { return len(d.AddedPerms) > 0 || len(d.AddedHosts) > 0 }

// DiffPerms compares two manifests' declared permissions.
func DiffPerms(old, next *Manifest) PermDiff {
	if old == nil {
		return PermDiff{AddedPerms: next.Permissions, AddedHosts: next.HostPermissions, RemovedPerms: []string{}, RemovedHosts: []string{}}
	}
	return PermDiff{
		AddedPerms:   minus(next.Permissions, old.Permissions),
		AddedHosts:   minus(next.HostPermissions, old.HostPermissions),
		RemovedPerms: minus(old.Permissions, next.Permissions),
		RemovedHosts: minus(old.HostPermissions, next.HostPermissions),
	}
}

// UpgradeGrants keeps the user's revocations: previously granted items still declared, plus
// whatever the new version adds (which the user confirmed).
func UpgradeGrants(oldGranted []string, old, next []string) []string {
	return uniqSorted(append(intersect(oldGranted, next), minus(next, old)...))
}

// ---------------------------------------------------------------- semver

// Semver is a parsed version.
type Semver struct {
	Major, Minor, Patch int
	Pre                 string
}

// ParseSemver parses "1.2.3", "v1.2.3-beta.1".
func ParseSemver(v string) (Semver, bool) {
	m := semverRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return Semver{}, false
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	c, _ := strconv.Atoi(m[3])
	return Semver{a, b, c, m[4]}, true
}

// CompareSemver returns -1, 0 or 1 (unparsable versions compare as equal).
func CompareSemver(a, b string) int {
	x, ok1 := ParseSemver(a)
	y, ok2 := ParseSemver(b)
	if !ok1 || !ok2 {
		return 0
	}
	for _, d := range [][2]int{{x.Major, y.Major}, {x.Minor, y.Minor}, {x.Patch, y.Patch}} {
		if d[0] != d[1] {
			if d[0] < d[1] {
				return -1
			}
			return 1
		}
	}
	switch {
	case x.Pre == y.Pre:
		return 0
	case x.Pre == "":
		return 1
	case y.Pre == "":
		return -1
	case x.Pre < y.Pre:
		return -1
	default:
		return 1
	}
}

// ---------------------------------------------------------------- host patterns

type hostPattern struct {
	scheme   string // http | https | * (either)
	host     string // exact, or suffix after "*."
	wildcard bool
	anyHost  bool // "*" host: full network access (still subject to the SSRF guard)
	port     string
	path     *regexp.Regexp
}

// AllURLs is the host permission for full network access (any http/https address).
const AllURLs = "<all_urls>"

// IsAllHosts reports whether a host permission pattern matches every host (full network access).
func IsAllHosts(p string) bool {
	hp, err := compilePattern(p)
	return err == nil && hp.anyHost
}

func compilePattern(p string) (*hostPattern, error) {
	if p == AllURLs {
		p = "*://*/*"
	}
	scheme, rest, ok := strings.Cut(p, "://")
	if !ok || (scheme != "http" && scheme != "https" && scheme != "*") {
		return nil, errors.New("仅支持 http://、https://、*:// 开头的模式或 <all_urls>")
	}
	hostPart, pathPart := rest, "/*"
	if i := strings.Index(rest, "/"); i >= 0 {
		hostPart, pathPart = rest[:i], rest[i:]
	}
	if hostPart == "" {
		return nil, errors.New("必须指定域名（或用 * 表示任意域名）")
	}
	hp := &hostPattern{scheme: scheme}
	if hostPart == "*" {
		hp.anyHost = true
		hp.path = regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(pathPart), `\*`, ".*") + "$")
		return hp, nil
	}
	h := strings.ToLower(hostPart)
	if host, port, found := strings.Cut(h, ":"); found && !strings.Contains(h, "]") {
		h, hp.port = host, port
		if _, err := strconv.Atoi(port); err != nil {
			return nil, errors.New("端口不合法")
		}
	}
	if strings.HasPrefix(h, "*.") {
		hp.wildcard, h = true, strings.TrimPrefix(h, "*.")
	}
	if h == "" || strings.Contains(h, "*") {
		return nil, errors.New("域名中只允许以 *. 开头的通配")
	}
	hp.host = h
	re := "^" + strings.ReplaceAll(regexp.QuoteMeta(pathPart), `\*`, ".*") + "$"
	hp.path = regexp.MustCompile(re)
	return hp, nil
}

func (hp *hostPattern) match(u *url.URL) bool {
	if u.Scheme != hp.scheme && !(hp.scheme == "*" && (u.Scheme == "http" || u.Scheme == "https")) {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if hp.anyHost {
		// any host and port
	} else if hp.wildcard {
		if host != hp.host && !strings.HasSuffix(host, "."+hp.host) {
			return false
		}
	} else if host != hp.host {
		return false
	}
	if hp.port != "" && u.Port() != hp.port {
		return false
	}
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	return hp.path.MatchString(p)
}

// MatchHosts reports whether raw URL matches any pattern.
func MatchHosts(patterns []string, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return matchURL(patterns, u)
}

func matchURL(patterns []string, u *url.URL) bool {
	for _, p := range patterns {
		hp, err := compilePattern(p)
		if err == nil && hp.match(u) {
			return true
		}
	}
	return false
}
