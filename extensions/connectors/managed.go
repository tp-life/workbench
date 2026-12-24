package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tp-life/workbench/connector"
	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

/*
 * Managed connectors on the module: the registration (synced) carries runtime_mode=managed and
 * the install source; this device's row carries the installed package (ManagedLocal). The
 * effective address of a managed connector is the placeholder http://<id>.managed.invalid: the
 * module transport routes it to the supervised process (Unix socket or loopback port) and adds
 * the per-launch Bearer token, so manifest refresh, health checks, the API / asset proxy and the
 * Tier 3 sync proxy all work unchanged and the browser never sees the token.
 *
 * Gate: everything here (installing, starting a process) needs CapLocalInstall (InstallAllowed;
 * the host's capability gate also covers the routes). Without it registrations still sync and
 * show 「待在本机安装」, nothing runs.
 */

const runtimeManaged = RuntimeModeManaged

func (m *Module) installAllowed() bool { return m.InstallAllowed == nil || m.InstallAllowed() }

// dataRoot is where managed connectors keep sockets, logs and private data (DataDir, else the
// parent of the tools directory).
func (m *Module) dataRoot() string {
	if m.DataDir != "" {
		return m.DataDir
	}
	return filepath.Dir(m.toolsDir())
}

// supervisor returns the managed process supervisor (created on first use).
func (m *Module) supervisor() *Supervisor {
	m.supOnce.Do(func() {
		if m.Sup == nil {
			root := m.dataRoot()
			m.Sup = &Supervisor{
				RunDir:   filepath.Join(root, "run"),
				LogDir:   filepath.Join(root, "logs", "connectors"),
				DataRoot: filepath.Join(root, "connectors-data"),
			}
		}
		prev := m.Sup.OnChange
		m.Sup.OnChange = func(id string, st ProcStatus, from string) {
			if prev != nil {
				prev(id, st, from)
			}
			m.onProcChange(id, st, from)
		}
	})
	return m.Sup
}

// managedRT routes requests for managed placeholder hosts to the supervised process.
type managedRT struct {
	m    *Module
	base http.RoundTripper
}

var errManagedDown = errors.New("托管进程未运行")

func (t managedRT) RoundTrip(req *http.Request) (*http.Response, error) {
	id, ok := managedIDOf(req.URL.Host)
	if !ok {
		return t.base.RoundTrip(req)
	}
	rt, token, ok := t.m.supervisor().Endpoint(id)
	if !ok {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, fmt.Errorf("%w（%s）", errManagedDown, t.m.supervisor().Status(id).State)
	}
	out := req.Clone(req.Context())
	out.Header.Set("Authorization", "Bearer "+token)
	return rt.RoundTrip(out)
}

func (e entry) managed() bool {
	return e.l != nil && e.l.RuntimeMode == runtimeManaged && e.l.Managed != nil
}

// procSpec is how to launch an installed managed connector.
func (m *Module) procSpec(e entry) (ProcSpec, error) {
	ml := e.l.Managed
	mf, _, err := m.installedManifest(ml)
	if err != nil {
		return ProcSpec{}, err
	}
	rt := mf.Runtime
	exe := filepath.Join(ml.Dir, filepath.FromSlash(ml.Bin))
	return ProcSpec{
		ID: e.c.ID, Name: title(e), Version: ml.Version, Exec: exe, Args: rt.Args, WorkDir: "",
		Transports: rt.Transports, Preferred: rt.PreferredTransport, HealthPath: mf.HealthPath,
		Graceful: time.Duration(rt.GracefulTimeoutSec) * time.Second, ReadyTimeout: time.Duration(rt.ReadyTimeoutSec) * time.Second,
	}, nil
}

// installedManifest reads the offline manifest of an installed package.
func (m *Module) installedManifest(ml *ManagedLocal) (*Manifest, []byte, error) {
	if ml == nil {
		return nil, nil, errors.New("本机尚未安装")
	}
	for _, n := range ManifestFileNames {
		raw, err := os.ReadFile(filepath.Join(ml.Dir, n))
		if err != nil {
			continue
		}
		mf, err := ParseManifest(raw)
		if err != nil {
			return nil, nil, err
		}
		if mf.Runtime == nil {
			return nil, nil, errors.New("已安装的清单缺少 runtime 段")
		}
		return mf, raw, nil
	}
	return nil, nil, fmt.Errorf("%s 里没有离线清单（安装目录可能已被删除，请重新安装）", ml.Dir)
}

// localManifest serves fetchManifest for a managed connector from the installed package.
func (m *Module) localManifest(id string) (*manifestResult, error) {
	l, err := m.st.GetDynamicConnectorLocal(id)
	if err != nil {
		return nil, errors.New("本机尚未安装这个托管连接器")
	}
	mf, raw, err := m.installedManifest(l.Managed)
	if err != nil {
		return nil, err
	}
	return &manifestResult{mf: mf, raw: raw, etag: "v:" + mf.Signature()[:16]}, nil
}

// managedHealth reports a managed connector's status from its process, probing health_path once
// it runs.
func (m *Module) managedHealth(ctx context.Context, e entry) (connector.Status, bool) {
	if !e.managed() {
		return connector.Status{}, false
	}
	if !m.installAllowed() {
		return connector.Status{State: connector.StateError, Message: "本机安装能力未开启（服务器模式需 DASHBORD_ALLOW_EXEC=1），托管连接器不会启动"}, true
	}
	st := m.supervisor().Status(e.c.ID)
	switch st.State {
	case ProcRunning:
		return connector.Status{}, false // fall through to the HTTP health check
	case ProcStarting:
		return connector.Status{State: connector.StateUnknown, Message: "正在启动"}, true
	case ProcBackoff:
		return connector.Status{State: connector.StateError, Message: "进程异常退出，稍后自动重启：" + st.LastError}, true
	case ProcCrashed:
		return connector.Status{State: connector.StateError, Message: st.LastError}, true
	}
	msg := "已停止"
	if st.LastError != "" {
		msg = "已停止：" + st.LastError
	}
	return connector.Status{State: connector.StateError, Message: msg}, true
}

// startManaged starts (or reconciles) the managed connectors of this device: enabled, trusted and
// installed ones that the supervisor does not know yet are started; processes whose connector
// is gone, disabled or not allowed any more are stopped. A process the user stopped, or one whose
// circuit opened, stays as it is until the user acts.
func (m *Module) startManaged(list []entry) {
	sup := m.supervisor()
	want := map[string]bool{}
	allowed := m.installAllowed()
	for _, e := range list {
		if !e.managed() || !allowed || !m.active(e) {
			continue
		}
		want[e.c.ID] = true
		if sup.Known(e.c.ID) {
			continue
		}
		spec, err := m.procSpec(e)
		if err != nil {
			m.setStatus(e.c.ID, title(e), connector.Status{State: connector.StateError, Message: err.Error()})
			continue
		}
		if err := sup.Start(spec); err != nil {
			log.Printf("[extconn] 启动托管连接器 %s 失败: %v", e.c.ID, err)
		}
	}
	for _, id := range sup.IDs() {
		if !want[id] {
			sup.Remove(id)
		}
	}
}

// onProcChange reacts to a process state change: refresh status / manifest when it became ready,
// raise an error status (activity center) when the circuit opened.
func (m *Module) onProcChange(id string, st ProcStatus, prev string) {
	e, err := m.load(id)
	if err != nil {
		return
	}
	switch st.State {
	case ProcRunning:
		if m.active(*e) {
			m.checkOne(context.Background(), *e, false)
		}
	case ProcCrashed:
		m.setStatus(id, title(*e), connector.Status{State: connector.StateError, Message: st.LastError})
	case ProcBackoff, ProcStopped:
		if s, ok := m.managedHealth(context.Background(), *e); ok {
			m.setStatus(id, title(*e), s)
		}
	}
	nonce := int64(0)
	if e.l != nil {
		nonce = e.l.UINonce
	}
	m.changed(id, nonce, "")
}

// ---------------------------------------------------------------- views

// ManagedView is the managed part of a connector view.
type ManagedView struct {
	Source           string      `json:"source"`
	Repo             string      `json:"repo,omitempty"`
	InstalledVersion string      `json:"installed_version,omitempty"` // last version any device installed (synced)
	LocalVersion     string      `json:"local_version,omitempty"`     // installed on this device
	PreviousVersion  string      `json:"previous_version,omitempty"`
	Installed        bool        `json:"installed"`
	Allowed          bool        `json:"allowed"`
	Process          *ProcStatus `json:"process,omitempty"`
	InstalledAt      *time.Time  `json:"installed_at,omitempty"`
	DataDir          string      `json:"data_dir,omitempty"`
}

func (m *Module) managedView(e entry) *ManagedView {
	if e.c.RuntimeMode != runtimeManaged {
		return nil
	}
	v := &ManagedView{Source: e.c.InstallSource, Repo: e.c.SourceRepo, InstalledVersion: e.c.InstalledVersion, Allowed: m.installAllowed()}
	if e.managed() {
		ml := e.l.Managed
		v.Installed, v.LocalVersion = true, ml.Version
		t := ml.InstalledAt
		v.InstalledAt = &t
		if ml.Previous != nil {
			v.PreviousVersion = ml.Previous.Version
		}
		st := m.supervisor().Status(e.c.ID)
		v.Process = &st
		v.DataDir = m.tildify(m.supervisor().DataDir(e.c.ID))
	}
	return v
}

// ---------------------------------------------------------------- routes

func (m *Module) mountManaged(r chi.Router) {
	r.Post("/connectors/managed/stage-archive", m.handleStageArchive)
	r.Post("/connectors/managed/stage-github", m.handleStageGitHub)
	r.Post("/connectors/managed/install", m.handleManagedInstall)
	r.Delete("/connectors/managed/stage/{token}", m.handleDropStage)
	r.Get("/connectors/dynamic/{id}/managed", m.handleManagedInfo)
	r.Post("/connectors/dynamic/{id}/managed", m.handleManagedAction)
}

func (m *Module) requireInstall(w http.ResponseWriter) bool {
	if !m.installAllowed() {
		writeErr(w, http.StatusForbidden, errors.New("本机安装能力未开启（服务器模式需 DASHBORD_ALLOW_EXEC=1）"))
		return false
	}
	return true
}

func (m *Module) preview(sp *stagedPackage, requestedID string) ManagedPreview {
	mf := sp.mf
	pv := ManagedPreview{
		Token: sp.token, Source: sp.source, Manifest: mf, Repo: sp.repo, Tag: sp.tag, Asset: sp.asset.Name,
		SHA256: sp.sha256, SHA256Source: sp.shaFrom, Size: sp.size, Bin: mf.Runtime.Bin,
		Platform: m.genGOOS() + "/" + m.goarch(), SuggestedID: mf.ID, PermLabels: plugins.ConnectorPermLabels(),
		Allowed: m.installAllowed(),
	}
	tr, _, err := m.supervisor().pickTransportDry(mf.Runtime)
	if err == nil {
		pv.Transport = tr
	}
	id := requestedID
	if id == "" {
		id = mf.ID
	}
	if c, err := m.st.GetDynamicConnector(id); err == nil {
		if c.RuntimeMode == runtimeManaged && (c.ExpectedManifestID == "" || c.ExpectedManifestID == mf.ID) {
			pv.ExistingID = c.ID
			if l, err := m.st.GetDynamicConnectorLocal(c.ID); err == nil && l.Managed != nil {
				pv.CurrentVersion = l.Managed.Version
			}
		} else {
			pv.IDConflict = "已存在同 ID 的外部连接器，请改用别名（如 " + id + "-local）"
		}
	} else if why := m.idConflict(id); why != "" {
		pv.IDConflict = why
	}
	dest := filepath.Join(m.toolsDir(), id, mf.Version)
	switch sp.source {
	case InstallSourceGitHub:
		pv.Steps = append(pv.Steps,
			fmt.Sprintf("从 github.com/%s 的 Release %s 下载 %s", sp.repo, sp.tag, sp.asset.Name),
			"校验 sha256（"+sp.shaFrom+"）")
	default:
		pv.Steps = append(pv.Steps, "压缩包已在隔离目录解压并通过安全检查（路径穿越、链接、体积）")
	}
	pv.Steps = append(pv.Steps,
		"安装到 "+m.tildify(dest)+"（原子切换版本）",
		fmt.Sprintf("由面板主进程直接托管运行 %s（%s，随面板启停，崩溃自动重启）", mf.Runtime.Bin, strings.Join(mf.Runtime.Transports, " / ")),
		"专属数据目录 "+m.tildify(m.supervisor().DataDir(id)))
	if pv.ExistingID != "" && pv.CurrentVersion != "" {
		pv.Steps = append(pv.Steps, fmt.Sprintf("从 %s 升级到 %s：新版本未能就绪时自动回滚", pv.CurrentVersion, mf.Version))
	}
	return pv
}

// pickTransportDry reports the transport a launch would use (no socket or port is reserved).
func (s *Supervisor) pickTransportDry(rt *ManagedRuntime) (string, string, error) {
	spec := ProcSpec{ID: "preview", Transports: rt.Transports, Preferred: rt.PreferredTransport}
	tr, addr, err := s.pickTransport(spec)
	if tr == "unix" {
		_ = os.Remove(addr)
	}
	return tr, addr, err
}

// handleStageArchive (POST /connectors/managed/stage-archive, multipart "file") unpacks an
// uploaded package into staging and returns the preview.
func (m *Module) handleStageArchive(w http.ResponseWriter, r *http.Request) {
	if !m.requireInstall(w) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请以 multipart/form-data 上传 file 字段"))
		return
	}
	for {
		part, err := mr.NextPart()
		if err != nil {
			writeErr(w, http.StatusBadRequest, errors.New("没有收到 file 字段"))
			return
		}
		if part.FormName() != "file" {
			part.Close()
			continue
		}
		sp, err := m.stageArchive(part)
		part.Close()
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, m.preview(sp, r.URL.Query().Get("id")))
		return
	}
}

var tagRe = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,100}$`)

// handleStageGitHub (POST /connectors/managed/stage-github {repo, tag, id}) reads the release's
// offline manifest and returns the preview (the package is downloaded on install).
func (m *Module) handleStageGitHub(w http.ResponseWriter, r *http.Request) {
	if !m.requireInstall(w) {
		return
	}
	var in struct {
		Repo string `json:"repo"`
		Tag  string `json:"tag"`
		ID   string `json:"id"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	repo, err := NormalizeRepo(in.Repo)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Tag != "" && !tagRe.MatchString(in.Tag) {
		writeErr(w, http.StatusBadRequest, errors.New("版本号不合法"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	sp, err := m.stageGitHub(ctx, repo, in.Tag)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.preview(sp, in.ID))
}

func (m *Module) handleDropStage(w http.ResponseWriter, r *http.Request) {
	if sp := m.takeStage(chi.URLParam(r, "token")); sp != nil {
		_ = os.RemoveAll(sp.dir)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type managedInstallInput struct {
	Token        string   `json:"token"`
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	GrantedPerms []string `json:"granted_perms"`
	GrantedHosts []string `json:"granted_hosts"`
}

// handleManagedInstall (POST /connectors/managed/install) installs a staged package after the
// user confirmed the preview: a new registration, the first install on this device of a synced
// one, or an upgrade (rolled back when the new version does not become ready).
func (m *Module) handleManagedInstall(w http.ResponseWriter, r *http.Request) {
	if !m.requireInstall(w) {
		return
	}
	var in managedInstallInput
	if !decodeJSON(w, r, &in) {
		return
	}
	sp := m.takeStage(in.Token)
	if sp == nil {
		writeErr(w, http.StatusGone, errors.New("预览已过期，请重新选择安装包"))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), installTimeout)
	defer cancel()
	logs := []string{}
	logf := func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	id, note, err := m.installManaged(ctx, sp, in, logf)
	_ = os.RemoveAll(sp.dir)
	if err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "logs": logs})
		return
	}
	e, err := m.load(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"connector": m.view(*e), "note": note, "logs": logs})
}

func (m *Module) lockInstall(id string) func() { return m.lockRefresh("install:" + id) }

func (m *Module) installManaged(ctx context.Context, sp *stagedPackage, in managedInstallInput, logf func(string, ...any)) (string, string, error) {
	mf := sp.mf
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = mf.ID
	}
	unlock := m.lockInstall(id)
	defer unlock()

	cur, err := m.st.GetDynamicConnector(id)
	exists := err == nil
	if exists {
		if cur.RuntimeMode != runtimeManaged {
			return "", "", fmt.Errorf("连接器 ID %q 已被一个外部连接器占用，请改用别名", id)
		}
		if cur.ExpectedManifestID != "" && cur.ExpectedManifestID != mf.ID {
			return "", "", fmt.Errorf("身份不符：登记的是 %s，安装包是 %s", cur.ExpectedManifestID, mf.ID)
		}
	} else if why := m.idConflict(id); why != "" {
		return "", "", fmt.Errorf("连接器 ID %q 不可用：%s", id, why)
	}
	if sp.source == InstallSourceGitHub {
		if err := m.fetchStaged(ctx, sp, logf); err != nil {
			return "", "", err
		}
	}
	var prevLocal *DynamicConnectorLocal
	if exists {
		if l, err := m.st.GetDynamicConnectorLocal(id); err == nil {
			prevLocal = l
		}
	}
	ml, err := m.commitPackage(sp, id)
	if err != nil {
		return "", "", err
	}
	logf("已安装到 %s", m.tildify(ml.Dir))

	// Registration (synced): who the program is and where it comes from.
	c := DynamicConnector{ID: id, ExpectedManifestID: mf.ID, Scope: ConnectorScopePerDevice, AuthType: authNone, ManifestPath: DefaultManifestPath}
	if exists {
		c = *cur
	}
	if name := strings.TrimSpace(in.Name); name != "" {
		c.Name = name
	} else if c.Name == "" {
		c.Name = mf.Name
	}
	c.ExpectedManifestID = mf.ID
	c.RuntimeMode, c.InstallSource, c.InstalledVersion = runtimeManaged, sp.source, mf.Version
	if sp.repo != "" {
		c.SourceRepo = sp.repo
	} else if mf.Runtime.Repo != "" {
		c.SourceRepo = mf.Runtime.Repo
	}
	granted := append(append([]string{}, c.GrantedPerms...), in.GrantedPerms...)
	grantedH := append(append([]string{}, c.GrantedHosts...), in.GrantedHosts...)
	c.GrantedPerms = intersect(NormStringSet(granted), mf.Permissions)
	c.GrantedHosts = intersect(NormStringSet(grantedH), mf.HostPermissions)
	c.InstallHints = mf.InstallHints()

	// This device: installed package, trusted (the user confirmed the package itself).
	l := DynamicConnectorLocal{ConnectorID: id, Enabled: true, UINonce: 1}
	if prevLocal != nil {
		l = *prevLocal
	}
	var previous *ManagedLocal
	if prevLocal != nil && prevLocal.Managed != nil && prevLocal.Managed.Dir != ml.Dir {
		p := *prevLocal.Managed
		p.Previous = nil
		previous = &p
	}
	ml.Previous = previous
	l.RuntimeMode, l.Managed, l.Enabled, l.Trusted = runtimeManaged, ml, true, true
	l.TrustedURL, l.OverrideBaseURL, l.ServiceRef, l.ServiceSpec = managedBaseURL(id), "", nil, nil
	normalized, _ := json.Marshal(mf)
	now := time.Now()
	if mf.Signature() != l.ManifestSig {
		l.UINonce++
	}
	l.CachedManifest, l.ManifestSig, l.ManifestETag, l.ManifestFetchedAt = normalized, mf.Signature(), "", &now
	l.PendingPerms = minus(mf.Permissions, c.GrantedPerms)
	l.PendingHosts = minus(mf.HostPermissions, c.GrantedHosts)
	if _, err := m.st.SaveDynamicConnector(c); err != nil {
		return "", "", err
	}
	if err := m.st.SaveDynamicConnectorLocal(l); err != nil {
		return "", "", err
	}
	m.mu.Lock()
	delete(m.reasons, id)
	m.lastFetch[id] = now
	m.mu.Unlock()

	// (Re)start: an upgrade waits for readiness and rolls back on failure.
	sup := m.supervisor()
	running := sup.Status(id).State
	wasUp := running == ProcRunning || running == ProcStarting || running == ProcBackoff
	sup.Remove(id)
	e, err := m.load(id)
	if err != nil {
		return "", "", err
	}
	spec, err := m.procSpec(*e)
	if err != nil {
		return "", "", err
	}
	logf("启动 %s %s", spec.Name, spec.Version)
	startCtx, cancel := context.WithTimeout(ctx, spec.ReadyTimeout+5*time.Second)
	err = sup.StartWait(startCtx, spec)
	cancel()
	note := ""
	switch {
	case err == nil:
		logf("已就绪")
		m.pruneVersions(id, ml)
		if previous != nil {
			note = fmt.Sprintf("已从 %s 升级到 %s", previous.Version, ml.Version)
		} else {
			note = "已安装并启动 " + ml.Version
		}
	case previous != nil:
		logf("新版本启动失败：%v", err)
		rollback := *previous
		rollback.Previous = nil
		l.Managed = &rollback
		if oldMf, _, merr := m.installedManifest(&rollback); merr == nil {
			nb, _ := json.Marshal(oldMf)
			l.CachedManifest, l.ManifestSig = nb, oldMf.Signature()
			l.UINonce++
		}
		if serr := m.st.SaveDynamicConnectorLocal(l); serr != nil {
			return "", "", serr
		}
		c.InstalledVersion = rollback.Version
		_, _ = m.st.SaveDynamicConnector(c)
		_ = os.RemoveAll(ml.Dir)
		sup.Remove(id)
		if ne, lerr := m.load(id); lerr == nil {
			if ospec, serr := m.procSpec(*ne); serr == nil {
				if wasUp {
					rctx, rcancel := context.WithTimeout(ctx, ospec.ReadyTimeout+5*time.Second)
					_ = sup.StartWait(rctx, ospec)
					rcancel()
				}
				_ = sup.Start(ospec) // no-op when running; keeps it supervised otherwise
			}
		}
		m.changed(id, l.UINonce, title(*e)+" 升级失败，已回滚")
		return "", "", fmt.Errorf("新版本 %s 未能就绪（%v），已自动回滚到 %s", ml.Version, err, rollback.Version)
	default:
		logf("启动失败：%v", err)
		note = "已安装 " + ml.Version + "，但启动失败：" + err.Error() + "（可在详情里查看日志后重试）"
	}
	if ne, err := m.load(id); err == nil {
		m.setStatus(id, title(*ne), m.checkHealth(ctx, *ne))
	}
	m.changed(id, l.UINonce, title(*e)+"："+note)
	return id, note, nil
}

// handleManagedInfo (GET /connectors/dynamic/{id}/managed?lines=200) returns the process state
// and the log tail.
func (m *Module) handleManagedInfo(w http.ResponseWriter, r *http.Request) {
	e := m.loadOr404(w, r)
	if e == nil {
		return
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	if n <= 0 || n > 2000 {
		n = 200
	}
	out := map[string]any{"managed": m.managedView(*e), "logs": []string{}}
	if e.c.RuntimeMode == runtimeManaged {
		out["logs"] = m.supervisor().Logs(e.c.ID, n)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// handleManagedAction (POST /connectors/dynamic/{id}/managed {action}) starts, stops or restarts
// the managed process. Starting clears an open circuit.
func (m *Module) handleManagedAction(w http.ResponseWriter, r *http.Request) {
	if !m.requireInstall(w) {
		return
	}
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
	if !e.managed() {
		writeErr(w, http.StatusConflict, errors.New("这个连接器没有在本机托管安装"))
		return
	}
	if !m.active(*e) && in.Action != "stop" {
		writeErr(w, http.StatusConflict, errors.New("连接器在本机已停用，请先启用"))
		return
	}
	sup := m.supervisor()
	switch in.Action {
	case "stop":
		sup.Stop(e.c.ID)
	case "start", "restart":
		sup.Remove(e.c.ID)
		spec, err := m.procSpec(*e)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), spec.ReadyTimeout+5*time.Second)
		err = sup.StartWait(ctx, spec)
		cancel()
		if err != nil {
			// Keep supervising (backoff / circuit) after a failed manual start.
			_ = sup.Start(spec)
			writeErr(w, http.StatusBadGateway, fmt.Errorf("启动失败：%v", err))
			return
		}
	default:
		writeErr(w, http.StatusBadRequest, errors.New("action 必须是 start / stop / restart"))
		return
	}
	if ne, err := m.load(e.c.ID); err == nil {
		m.setStatus(e.c.ID, title(*ne), m.checkHealth(r.Context(), *ne))
	}
	m.writeView(w, e.c.ID)
}

// removeManaged stops the process and removes the installed versions, the log and, when asked,
// the private data directory (deleting the registration on this device).
func (m *Module) removeManaged(e entry, purgeData bool) {
	sup := m.supervisor()
	sup.Remove(e.c.ID)
	_ = os.RemoveAll(filepath.Join(m.toolsDir(), e.c.ID))
	_ = os.Remove(sup.LogPath(e.c.ID))
	_ = os.Remove(sup.LogPath(e.c.ID) + ".1")
	if purgeData {
		_ = os.RemoveAll(sup.DataDir(e.c.ID))
	}
}
