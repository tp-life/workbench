package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tp-life/workbench/connector"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	"github.com/go-chi/chi/v5"
)

// Local states of a connector on this device.
const (
	StatePendingLocal = "pending_local" // registered (e.g. synced) but never enabled here
	StatePendingTrust = "pending_trust" // address or identity changed since trust was confirmed
	StateEnabled      = "enabled"
	StateDisabled     = "disabled"
)

const (
	healthInterval  = 30 * time.Second
	manifestMaxAge  = 10 * time.Minute
	manifestTimeout = 5 * time.Second
	healthTimeout   = 5 * time.Second
	maxRedirects    = 3
	runtimeExternal = "external"
	runtimeService  = "service"
	authNone        = "none"
	authBearer      = "bearer"
	authBasic       = "basic"
	authHeader      = "header"
)

var errBlocked = errors.New("目标地址属于本机或内网：当前为服务器模式且未放开内网访问（net.private），已拒绝")

// Module manages dynamic external connectors (kind "system"; its pages are dynamic).
type Module struct {
	st  Store
	bus *events.Bus

	// Host serves the connector host API (permission-checked plugin handlers).
	Host *plugins.Module
	// PrivateNetAllowed reports whether loopback / private targets may be reached (features
	// CapPrivateNet); nil allows them (desktop).
	PrivateNetAllowed func() bool
	// Probe / Control reach the local services module for bound services.
	Probe   connector.RuntimeProbe
	Control connector.ServiceController
	// Transport overrides the upstream transport (tests).
	Transport http.RoundTripper
	// Gen generates services for connectors (「为它创建服务」); nil = not offered.
	Gen *ServiceGen
	// LocalServicesAllowed gates removing a generated service while deleting (features
	// CapLocalServices; the dedicated service-unit routes are gated by the capability gate).
	LocalServicesAllowed func() bool
	// One-click install (install.go): GitHub release access, where binaries go (default
	// ~/.<brand>/tools), the architecture (tests) and the CapLocalInstall check shown in the UI
	// (the route itself is gated by the capability gate).
	Releases       Releases
	ToolsDir       string
	GOARCH         string
	InstallAllowed func() bool
	// Managed connectors (managed.go): DataDir holds run/ (sockets), logs/connectors/ and
	// connectors-data/ (default: the parent of ToolsDir); Sup overrides the supervisor (tests).
	DataDir string
	Sup     *Supervisor
	supOnce sync.Once
	stages  map[string]*stagedPackage // staged packages waiting for confirmation (package_install.go)

	mu        sync.Mutex
	status    map[string]connector.Status
	reasons   map[string]string // why a connector is pending trust (identity mismatch)
	lastFetch map[string]time.Time
	devServed map[string]map[string]struct{} // dev mode: UI files loaded per connector
	devHash   map[string]string              // dev mode: hash of those files at the last check
	embeds    embedTokens                    // iframe mode: live embed capabilities (embed.go)
	jobs      map[string]*installJob         // one-click install runs per connector (install.go)
	trOpen    http.RoundTripper
	trGuarded http.RoundTripper

	refreshMu          sync.Map    // id -> *sync.Mutex (serialises manifest refreshes per connector)
	syncKeys           sync.Map    // entityID -> connectorSyncKeyRef (Tier 3 /dashbord-sync/v1 key reverse map)
	syncExportChecked  atomic.Bool // whether exportAllWithCompleteness has run at least once
	syncExportComplete atomic.Bool // whether all potentially sync-capable connectors answered /export 200

	startOnce sync.Once
	stop      chan struct{}
	wg        sync.WaitGroup
}

var (
	_ module.Module    = (*Module)(nil)
	_ module.Describer = (*Module)(nil)
	_ SyncBridge       = (*Module)(nil)
)

// New creates the module.
func New(st Store, bus *events.Bus) *Module {
	return &Module{
		st: st, bus: bus,
		status: map[string]connector.Status{}, reasons: map[string]string{}, lastFetch: map[string]time.Time{},
		stop: make(chan struct{}),
	}
}

func (m *Module) ID() string { return "extconn" }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "外部连接器", Kind: module.KindSystem, Enabled: true, State: connector.StateOK}
}

// Start begins background health checks and starts this device's managed connectors.
// It is safe to call more than once.
func (m *Module) Start() {
	m.startOnce.Do(func() {
		if list, err := m.loadAll(); err == nil {
			module.Go(m.ID(), "managed-start", func() { m.startManaged(list) })
		}
		m.wg.Add(2)
		go m.healthLoop()
		go m.devLoop()
	})
}

// Close stops the background loops and every managed connector process (graceful, then killed).
func (m *Module) Close() error {
	select {
	case <-m.stop:
	default:
		close(m.stop)
	}
	m.supervisor().StopAll()
	m.dropStages()
	m.wg.Wait()
	return nil
}

// ---------------------------------------------------------------- entries & state

type entry struct {
	c  DynamicConnector
	l  *DynamicConnectorLocal
	mf *Manifest // cached manifest (nil until fetched on this device)
}

func (m *Module) entryOf(c DynamicConnector, l *DynamicConnectorLocal) entry {
	e := entry{c: c, l: l}
	if l != nil && len(l.CachedManifest) > 0 {
		if mf, err := ParseManifest(l.CachedManifest); err == nil {
			e.mf = mf
		}
	}
	return e
}

func (m *Module) load(id string) (*entry, error) {
	c, err := m.st.GetDynamicConnector(id)
	if err != nil {
		return nil, err
	}
	l, err := m.st.GetDynamicConnectorLocal(id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	e := m.entryOf(*c, l)
	return &e, nil
}

func (m *Module) loadAll() ([]entry, error) {
	list, err := m.st.ListDynamicConnectors()
	if err != nil {
		return nil, err
	}
	locals, err := m.st.ListDynamicConnectorLocals()
	if err != nil {
		return nil, err
	}
	out := make([]entry, 0, len(list))
	for _, c := range list {
		var lp *DynamicConnectorLocal
		if l, ok := locals[c.ID]; ok {
			l := l
			lp = &l
		}
		out = append(out, m.entryOf(c, lp))
	}
	return out, nil
}

// effectiveURL is the address this device uses: the local override, else the shared address
// (a per-device connector has none until the user enters this machine's address).
func effectiveURL(c DynamicConnector, l *DynamicConnectorLocal) string {
	if l != nil && l.RuntimeMode == runtimeManaged {
		if l.Managed == nil {
			return ""
		}
		return managedBaseURL(c.ID)
	}
	if l != nil && l.OverrideBaseURL != "" {
		return l.OverrideBaseURL
	}
	if c.Scope == ConnectorScopeShared {
		return c.BaseURL
	}
	return ""
}

func (e entry) effectiveURL() string { return effectiveURL(e.c, e.l) }

// state returns the local state and, for pending_trust, why.
func (m *Module) state(e entry) (string, string) {
	eff := e.effectiveURL()
	// A local row that never confirmed trust (e.g. only a generated service so far) is still
	// "pending on this device"; TrustedURL stays set once trust was confirmed.
	if e.l == nil || eff == "" || (!e.l.Trusted && e.l.TrustedURL == "") {
		return StatePendingLocal, ""
	}
	if !e.l.Trusted {
		m.mu.Lock()
		reason := m.reasons[e.c.ID]
		m.mu.Unlock()
		if reason == "" {
			reason = "尚未在本机确认信任"
		}
		return StatePendingTrust, reason
	}
	if e.l.TrustedURL != eff {
		return StatePendingTrust, fmt.Sprintf("地址已变化：确认时为 %s，现在为 %s", e.l.TrustedURL, eff)
	}
	if !e.l.Enabled {
		return StateDisabled, ""
	}
	return StateEnabled, ""
}

func (m *Module) active(e entry) bool {
	s, _ := m.state(e)
	return s == StateEnabled
}

func (m *Module) statusOf(id string) connector.Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.status[id]; ok {
		return s
	}
	return connector.Status{State: connector.StateUnknown}
}

func (m *Module) setStatus(id, title string, st connector.Status) {
	st.CheckedAt = time.Now()
	m.mu.Lock()
	prev := m.status[id]
	m.status[id] = st
	m.mu.Unlock()
	if prev.State == st.State || m.bus == nil {
		return
	}
	ev := events.Event{
		Type: events.TypeConnectorStatus, Source: id, Detail: st.Message, Link: &events.Link{Module: id},
		Payload: events.ConnectorStatus{ID: id, State: st.State, Prev: prev.State, Message: st.Message},
	}
	switch st.State {
	case connector.StateOK:
		ev.Severity, ev.Summary = events.SeverityOK, title+" 已连接"
	case connector.StateError:
		ev.Severity, ev.Summary = events.SeverityError, title+" 连接失败"
	default:
		ev.Severity, ev.Summary = events.SeverityInfo, title+" 状态未知"
	}
	m.bus.Publish(ev)
}

func (m *Module) changed(id string, nonce int64, summary string) {
	if m.bus == nil {
		return
	}
	m.bus.Publish(events.Event{Type: events.TypeConnectorsChanged, Source: m.ID(), Summary: summary,
		Payload: events.PluginChange{ID: id, Source: "local", ReloadNonce: nonce}})
}

func title(e entry) string {
	if e.c.Name != "" {
		return e.c.Name
	}
	return e.c.ID
}

// ---------------------------------------------------------------- upstream HTTP

func (m *Module) privateOK() bool { return m.PrivateNetAllowed == nil || m.PrivateNetAllowed() }

func (m *Module) transport() http.RoundTripper {
	return managedRT{m: m, base: m.baseTransport()}
}

func (m *Module) baseTransport() http.RoundTripper {
	if m.Transport != nil {
		return m.Transport
	}
	guarded := !m.privateOK()
	m.mu.Lock()
	defer m.mu.Unlock()
	if guarded && m.trGuarded != nil {
		return m.trGuarded
	}
	if !guarded && m.trOpen != nil {
		return m.trOpen
	}
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if guarded {
		d.Control = httpx.PublicOnlyControl(errBlocked)
	}
	tr := &http.Transport{
		Proxy: nil, DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 90 * time.Second, MaxIdleConnsPerHost: 4,
	}
	if guarded {
		m.trGuarded = tr
	} else {
		m.trOpen = tr
	}
	return tr
}

// client returns an HTTP client that never follows a redirect to another host.
func (m *Module) client(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: m.transport(),
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errors.New("重定向次数过多")
			}
			if req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme {
				return errors.New("上游重定向到了其他主机，已拒绝")
			}
			return nil
		},
	}
}

// forbiddenAuthHeaders may never be used as a custom auth header.
var forbiddenAuthHeaders = map[string]bool{
	"Host": true, "Cookie": true, "Content-Length": true, "Content-Type": true, "Transfer-Encoding": true,
	"Connection": true, "Upgrade": true, "Origin": true, "Referer": true, "Te": true, "Trailer": true,
}

func validHeaderName(h string) bool {
	if h == "" || len(h) > 64 {
		return false
	}
	for _, r := range h {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	canon := textproto.CanonicalMIMEHeaderKey(h)
	return !forbiddenAuthHeaders[canon] && !strings.HasPrefix(canon, "X-Forwarded-") && !strings.HasPrefix(canon, "X-Dashbord-")
}

// authorize injects the connector's upstream credentials.
func authorize(req *http.Request, c DynamicConnector) {
	switch c.AuthType {
	case authBearer:
		if t := c.Secrets["token"]; t != "" {
			req.Header.Set("Authorization", "Bearer "+t)
		}
	case authBasic:
		req.SetBasicAuth(c.AuthSettings["username"], c.Secrets["password"])
	case authHeader:
		if h := c.AuthSettings["header_name"]; validHeaderName(h) {
			req.Header.Set(h, c.Secrets["header_value"])
		}
	}
}

// translateErr turns transport errors into actionable messages.
func translateErr(base string, err error) error {
	var opErr *net.OpError
	switch {
	case errors.Is(err, errBlocked):
		return errBlocked
	case errors.Is(err, syscall.ECONNREFUSED):
		return fmt.Errorf("无法连接 %s：程序未运行或地址/端口不正确", base)
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Client.Timeout"):
		return fmt.Errorf("连接 %s 超时", base)
	case errors.As(err, &opErr):
		return fmt.Errorf("无法连接 %s：%v", base, opErr.Err)
	}
	return err
}

// precheck rejects obviously private targets early in server mode (the dialer enforces it too).
func (m *Module) precheck(base string) error {
	if m.privateOK() {
		return nil
	}
	u, err := url.Parse(base)
	if err != nil {
		return err
	}
	h := u.Hostname()
	if strings.EqualFold(h, "localhost") || strings.HasSuffix(strings.ToLower(h), ".localhost") {
		return errBlocked
	}
	if ip := net.ParseIP(h); ip != nil {
		if addr, ok := netipFrom(ip); ok && httpx.BlockedIP(addr) {
			return errBlocked
		}
	}
	return nil
}

type manifestResult struct {
	mf          *Manifest
	raw         []byte
	etag        string
	notModified bool
}

// fetchManifest pulls and validates the manifest from base (etag "" forces a full fetch).
func (m *Module) fetchManifest(ctx context.Context, c DynamicConnector, base, etag string) (*manifestResult, error) {
	if u, err := url.Parse(base); err == nil {
		if id, ok := managedIDOf(u.Host); ok && id == c.ID {
			res, err := m.localManifest(id)
			if err == nil && etag != "" && res.etag == etag {
				return &manifestResult{notModified: true, etag: etag}, nil
			}
			return res, err
		}
	}
	if err := m.precheck(base); err != nil {
		return nil, err
	}
	path := c.ManifestPath
	if path == "" {
		path = DefaultManifestPath
	}
	ctx, cancel := context.WithTimeout(ctx, manifestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	authorize(req, c)
	resp, err := m.client(manifestTimeout).Do(req)
	if err != nil {
		return nil, translateErr(base, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified && etag != "" {
		return &manifestResult{notModified: true, etag: etag}, nil
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("拉取清单被拒绝（HTTP %d），请检查认证凭据", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("拉取清单失败：%s%s 返回 HTTP %d", base, path, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestBytes+1))
	if err != nil {
		return nil, translateErr(base, err)
	}
	mf, err := ParseManifest(raw)
	if err != nil {
		return nil, err
	}
	return &manifestResult{mf: mf, raw: raw, etag: resp.Header.Get("ETag")}, nil
}

// checkHealth requests health_path (or the manifest) and reports a connector status.
func (m *Module) checkHealth(ctx context.Context, e entry) connector.Status {
	if st, ok := m.managedHealth(ctx, e); ok {
		return st
	}
	base := e.effectiveURL()
	if err := m.precheck(base); err != nil {
		return connector.Status{State: connector.StateError, Message: err.Error()}
	}
	path := e.c.ManifestPath
	if e.mf != nil && e.mf.HealthPath != "" {
		path = e.mf.HealthPath
	} else if e.managed() {
		// The offline manifest is local; a running process without health_path is healthy.
		st := connector.Status{State: connector.StateOK}
		if e.mf != nil {
			st.Version = e.mf.Version
		}
		return st
	}
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return connector.Status{State: connector.StateError, Message: err.Error()}
	}
	authorize(req, e.c)
	resp, err := m.client(healthTimeout).Do(req)
	if err != nil {
		return connector.Status{State: connector.StateError, Message: translateErr(base, err).Error()}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return connector.Status{State: connector.StateError, Message: fmt.Sprintf("认证失败（HTTP %d），请检查凭据", resp.StatusCode)}
	}
	if resp.StatusCode >= 400 {
		return connector.Status{State: connector.StateError, Message: fmt.Sprintf("健康检查返回 HTTP %d", resp.StatusCode)}
	}
	st := connector.Status{State: connector.StateOK}
	if e.mf != nil {
		st.Version = e.mf.Version
	}
	return st
}

// ---------------------------------------------------------------- health loop & manifest refresh

func (m *Module) healthLoop() {
	defer m.wg.Done()
	m.checkAll(false)
	t := time.NewTicker(healthInterval)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			m.checkAll(false)
		}
	}
}

func (m *Module) checkAll(force bool) {
	list, err := m.loadAll()
	if err != nil {
		log.Printf("[extconn] 读取外部连接器失败: %v", err)
		return
	}
	m.startManaged(list)
	var wg sync.WaitGroup
	for _, e := range list {
		if !m.active(e) {
			continue // pending / disabled: never probe (no requests to addresses this device did not confirm)
		}
		wg.Add(1)
		go func(e entry) {
			defer wg.Done()
			m.checkOne(context.Background(), e, force)
		}(e)
	}
	wg.Wait()
}

// checkOne probes health and, when the connector just came online, the manifest is stale or force
// is set, refreshes the manifest.
func (m *Module) checkOne(ctx context.Context, e entry, force bool) connector.Status {
	prev := m.statusOf(e.c.ID)
	st := m.checkHealth(ctx, e)
	m.mu.Lock()
	last := m.lastFetch[e.c.ID]
	m.mu.Unlock()
	if st.State == connector.StateOK && (force || prev.State != connector.StateOK || time.Since(last) > manifestMaxAge || e.mf == nil) {
		if err := m.refresh(ctx, e.c.ID, force); err != nil {
			st = connector.Status{State: connector.StateError, Message: err.Error()}
		}
		if ne, err := m.load(e.c.ID); err == nil && !m.active(*ne) {
			// The refresh found an identity mismatch: no longer trusted.
			st = connector.Status{State: connector.StateError, Message: "清单身份与登记不符，已暂停加载"}
		} else if err == nil && ne.mf != nil {
			st.Version = ne.mf.Version
		}
	}
	m.setStatus(e.c.ID, title(e), st)
	return st
}

func (m *Module) lockRefresh(id string) func() {
	v, _ := m.refreshMu.LoadOrStore(id, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// refresh pulls the manifest of an enabled, trusted connector and applies it:
// identity mismatch → pending trust; new revision → cache + ui_nonce++ (+ pending permissions
// for anything the new version declares beyond what was approved); force always bumps the nonce.
func (m *Module) refresh(ctx context.Context, id string, force bool) error {
	unlock := m.lockRefresh(id)
	defer unlock()
	e, err := m.load(id)
	if err != nil {
		return err
	}
	if !m.active(*e) {
		return errors.New("连接器未在本机启用或未确认信任")
	}
	etag := e.l.ManifestETag
	if force || e.mf == nil {
		etag = ""
	}
	res, err := m.fetchManifest(ctx, e.c, e.effectiveURL(), etag)
	if err != nil {
		return err
	}
	now := time.Now()
	m.mu.Lock()
	m.lastFetch[id] = now
	m.mu.Unlock()
	// Reload local state so an in-flight fetchManifest never clobbers a concurrent managed upgrade.
	latest, lerr := m.st.GetDynamicConnectorLocal(id)
	if lerr != nil || latest == nil {
		return lerr
	}
	if (e.l.Managed == nil) != (latest.Managed == nil) ||
		(e.l.Managed != nil && latest.Managed != nil && e.l.Managed.Dir != latest.Managed.Dir) {
		return nil
	}
	l := *latest
	l.ManifestFetchedAt = &now
	if res.notModified {
		if force {
			l.UINonce++
		}
		if err := m.st.SaveDynamicConnectorLocal(l); err != nil {
			return err
		}
		if force {
			m.changed(id, l.UINonce, title(*e)+" 已刷新")
		}
		return nil
	}
	if e.c.ExpectedManifestID != "" && res.mf.ID != e.c.ExpectedManifestID {
		l.Trusted = false
		if err := m.st.SaveDynamicConnectorLocal(l); err != nil {
			return err
		}
		m.mu.Lock()
		m.reasons[id] = fmt.Sprintf("清单身份不符：登记为 %s，上游返回 %s", e.c.ExpectedManifestID, res.mf.ID)
		m.mu.Unlock()
		m.changed(id, l.UINonce, title(*e)+" 需要重新确认")
		return fmt.Errorf("清单身份不符：登记为 %s，上游返回 %s", e.c.ExpectedManifestID, res.mf.ID)
	}
	sig := res.mf.Signature()
	changed := sig != l.ManifestSig
	if changed || force {
		l.UINonce++
	}
	if changed {
		var old *Manifest
		if e.mf != nil {
			old = e.mf
		}
		l.PendingPerms, l.PendingHosts = pendingGrants(old, res.mf, e.c, l)
		normalized, _ := json.Marshal(res.mf)
		l.CachedManifest = normalized
		l.ManifestSig = sig
	}
	l.ManifestETag = res.etag
	if err := m.st.SaveDynamicConnectorLocal(l); err != nil {
		return err
	}
	if changed && (e.mf == nil || e.mf.Version != res.mf.Version) {
		if err := m.st.SetDynamicConnectorInstallHints(id, res.mf.InstallHints()); err != nil {
			log.Printf("[extconn] 更新 %s 安装提示失败: %v", id, err)
		}
	}
	if changed || force {
		m.changed(id, l.UINonce, title(*e)+" 界面已更新")
	}
	return nil
}

// pendingGrants lists what a new manifest declares beyond the approved grants: items added since
// the previous manifest (the user never saw them) plus items still waiting from before. Items the
// user revoked earlier are not asked again.
func pendingGrants(old, next *Manifest, c DynamicConnector, l DynamicConnectorLocal) ([]string, []string) {
	var oldPerms, oldHosts []string
	if old != nil {
		oldPerms, oldHosts = old.Permissions, old.HostPermissions
	}
	pick := func(declared, before, granted, waiting []string) []string {
		out := []string{}
		for _, p := range declared {
			if contains(granted, p) {
				continue
			}
			if old == nil || !contains(before, p) || contains(waiting, p) {
				out = append(out, p)
			}
		}
		return NormStringSet(out)
	}
	return pick(next.Permissions, oldPerms, c.GrantedPerms, l.PendingPerms), pick(next.HostPermissions, oldHosts, c.GrantedHosts, l.PendingHosts)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func intersect(a, b []string) []string {
	out := []string{}
	for _, v := range a {
		if contains(b, v) {
			out = append(out, v)
		}
	}
	return out
}

// ---------------------------------------------------------------- workspace hooks

// VisiblePages returns rail IDs ("connector:<id>") of connectors shown in the rail: every
// connector that is not disabled here (pending ones show a placeholder page) and, once its
// manifest is known, only when it contributes a page.
func (m *Module) VisiblePages() []string {
	list, err := m.loadAll()
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range list {
		if s, _ := m.state(e); s == StateDisabled {
			continue
		}
		if e.mf != nil && e.mf.Contributes.Page == nil {
			continue
		}
		out = append(out, "connector:"+e.c.ID)
	}
	return out
}

// VisibleWidgets returns workbench block IDs ("connector:<id>:<widget>") of enabled connectors.
func (m *Module) VisibleWidgets() []string {
	list, err := m.loadAll()
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range list {
		if !m.active(e) || e.mf == nil {
			continue
		}
		for _, w := range e.mf.Contributes.Widgets {
			out = append(out, "connector:"+e.c.ID+":"+w.ID)
		}
	}
	return out
}

// ---------------------------------------------------------------- routes

func (m *Module) Mount(r chi.Router) {
	r.Get("/connectors/dynamic", m.handleList)
	r.Post("/connectors/dynamic", m.handleCreate)
	r.Post("/connectors/dynamic/probe", m.handleProbe)
	r.Put("/connectors/dynamic/{id}", m.handleUpdate)
	r.Delete("/connectors/dynamic/{id}", m.handleDelete)
	r.Put("/connectors/dynamic/{id}/local", m.handleUpdateLocal)
	r.Post("/connectors/dynamic/{id}/trust", m.handleTrust)
	r.Post("/connectors/dynamic/{id}/refresh", m.handleRefresh)
	r.Put("/connectors/dynamic/{id}/permissions", m.handlePermissions)
	r.Get("/connectors/dynamic/{id}/settings", m.handleGetSettings)
	r.Put("/connectors/dynamic/{id}/settings", m.handleSaveSettings)
	r.Post("/connectors/dynamic/{id}/service", m.handleService)
	r.Get("/connectors/dynamic/{id}/runtime", m.handleRuntime)
	r.Get("/connectors/dynamic/service-unit", m.handleServiceGenInfo)
	r.Put("/connectors/dynamic/{id}/service-unit", m.handleServiceGen)
	r.Delete("/connectors/dynamic/{id}/service-unit", m.handleServiceGenDelete)
	r.Post("/connectors/dynamic/{id}/embed", m.handleEmbedSession)
	r.Post("/connectors/dynamic/{id}/sync-notify", m.handleSyncNotify)
	m.mountInstall(r)
	m.mountManaged(r)

	r.HandleFunc("/x/{id}", m.handleProxy)
	r.HandleFunc("/x/{id}/*", m.handleProxy)
	if m.Host != nil {
		r.Route("/connector-host/v1/{id}", func(sub chi.Router) {
			m.Host.MountConnectorHost(sub, m.hostIdentity)
		})
	}
}

// MountRoot serves the connector UI assets at /connectors-ui/{id}/{rev}/* behind panel auth,
// the public zero-dependency iframe bridge script at /sdk/dashbord-embed-sdk.js, and the
// iframe-mode pages at /connectors-embed/{id}/{token}/*, authenticated by the embed token in
// the path instead (embed.go: sandboxed pages never carry the panel session).
func (m *Module) MountRoot(r chi.Router, auth func(http.Handler) http.Handler) {
	r.With(auth).Get("/connectors-ui/{id}/{rev}/*", m.handleAsset)
	r.With(auth).Head("/connectors-ui/{id}/{rev}/*", m.handleAsset)
	r.Get(EmbedSDKPath, ServeEmbedSDK)
	r.Head(EmbedSDKPath, ServeEmbedSDK)
	r.Options(EmbedSDKPath, ServeEmbedSDK)
	r.HandleFunc("/connectors-embed/{id}/{token}", m.handleEmbed)
	r.HandleFunc("/connectors-embed/{id}/{token}/*", m.handleEmbed)
}

// hostIdentity resolves the connector identity used by the host API.
func (m *Module) hostIdentity(_ *http.Request, id string) (*plugins.Plugin, int, error) {
	e, err := m.load(id)
	if errors.Is(err, ErrNotFound) {
		return nil, http.StatusNotFound, errors.New("连接器不存在")
	}
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	if !m.active(*e) {
		return nil, http.StatusForbidden, errors.New("连接器未在本机启用或未确认信任")
	}
	perms, hosts := e.c.GrantedPerms, e.c.GrantedHosts
	if e.mf != nil {
		// Only what the current manifest still declares.
		perms, hosts = intersect(perms, e.mf.Permissions), intersect(hosts, e.mf.HostPermissions)
	}
	return &plugins.Plugin{ID: e.c.ID, Name: title(*e), Enabled: true, GrantedPerms: perms, GrantedHosts: hosts}, 0, nil
}
