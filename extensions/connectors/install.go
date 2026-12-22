package connectors

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/workbench/connector"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

/*
 * One-click install. Only the declarative methods of the manifest's install
 * hints, only on a click on this device (sync and manifest refresh never install anything), gated
 * by CapLocalInstall, and only after the exact steps were shown:
 *
 *   - docker: pull the pinned image, run a container "<brand>-connector-<id>" (restart
 *     unless-stopped, the declared ports), bind it as a docker service. An existing container of
 *     ours is reused (its data lives in it), one that Dashbord did not create is never touched.
 *   - brew: brew install <formula>; when the formula provides a service, start it and bind it.
 *   - github_release: pick the asset for this OS / architecture, verify its sha256 (the asset's
 *     GitHub digest or a checksums file of the release; refused when neither exists), extract the
 *     binary into <data>/tools/<id>/ and generate a user service for it (「为它创建服务」).
 *
 * The program becomes a service of the init system / container engine, never a child process.
 * Installing does not trust the connector: a pending connector still needs 「在本机启用」.
 */

// Releases reads GitHub releases (the plugin module's GitHub access: saved token, proxy fallback).
type Releases interface {
	GitHubRelease(ctx context.Context, repo, tag string) (*plugins.Release, error)
	GitHubAsset(ctx context.Context, apiURL string, limit int64) ([]byte, error)
}

const (
	installTimeout  = 20 * time.Minute
	maxToolDownload = 300 << 20
	maxToolBinary   = 512 << 20
)

// installOpts is the user's choice for one install run.
type installOpts struct {
	Index     int    `json:"index"`
	Tag       string `json:"tag"`       // github_release: version tag ("" = latest)
	Autostart bool   `json:"autostart"` // github_release: start the generated service at login
	Start     *bool  `json:"start"`     // start after installing (default true)
}

func (o installOpts) start() bool { return o.Start == nil || *o.Start }

// installOption is one install method as previewed to the user.
type installOption struct {
	Index     int      `json:"index"`
	Kind      string   `json:"kind"`
	Title     string   `json:"title"`
	Supported bool     `json:"supported"`
	Reason    string   `json:"reason,omitempty"`
	Steps     []string `json:"steps"`
}

// installJob is one install run, kept in memory so the UI can follow its log.
type installJob struct {
	mu       sync.Mutex
	kind     string
	Running  bool
	Done     bool
	Error    string
	Message  string
	Logs     []string
	Started  time.Time
	Finished time.Time
}

func (j *installJob) logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	j.mu.Lock()
	if len(j.Logs) < 3000 {
		j.Logs = append(j.Logs, line)
	}
	j.mu.Unlock()
}

func (j *installJob) snapshot() map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := map[string]any{
		"kind": j.kind, "running": j.Running, "done": j.Done, "error": j.Error, "message": j.Message,
		"logs": append([]string{}, j.Logs...), "started_at": j.Started,
	}
	if !j.Finished.IsZero() {
		out["finished_at"] = j.Finished
	}
	return out
}

func (m *Module) installTask(id, name string, j *installJob) events.Task {
	j.mu.Lock()
	defer j.mu.Unlock()
	t := events.Task{
		ID: fmt.Sprintf("install.connector.%s.%d", id, j.Started.UnixNano()), Kind: "install", Module: id,
		Title: "安装 " + name, Status: "running", Link: &events.Link{Module: id}, StartedAt: j.Started,
	}
	if j.Done {
		fin := j.Finished
		t.FinishedAt = &fin
		t.Status, t.Message = "success", j.Message
		if j.Error != "" {
			t.Status, t.Message = "error", j.Error
		}
	}
	return t
}

// installMethods reads (and re-validates on this device) the install hints of a registration.
func installMethods(raw json.RawMessage) []InstallMethod {
	var h struct {
		Install *Install `json:"install"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &h) != nil || h.Install == nil {
		return nil
	}
	return h.Install.Methods
}

func (m *Module) runner() Runner {
	if m.Gen == nil {
		return nil
	}
	return m.Gen.Runner
}

func (m *Module) goarch() string {
	if m.GOARCH != "" {
		return m.GOARCH
	}
	return runtime.GOARCH
}

func (m *Module) toolsDir() string {
	if m.ToolsDir != "" {
		return m.ToolsDir
	}
	home := ""
	if m.Gen != nil {
		home = m.Gen.home()
	}
	return filepath.Join(home, "."+Brand, "tools")
}

func (m *Module) dockerEngine() string {
	r := m.runner()
	if r == nil {
		return ""
	}
	for _, e := range []string{"docker", "podman"} {
		if r.LookPath(e) {
			return e
		}
	}
	return ""
}

func containerName(id string) string { return genUnitPrefix() + id }

func brewName(formula string) string { return path.Base(formula) }

func repoBin(im InstallMethod) string {
	if im.Bin != "" {
		return im.Bin
	}
	return path.Base(im.Repo)
}

// option previews one method: whether it can run here and the exact steps.
func (m *Module) option(id string, i int, im InstallMethod) installOption {
	o := installOption{Index: i, Kind: im.Kind, Steps: []string{}}
	if err := validateInstall(im); err != nil {
		o.Title, o.Reason = im.Kind, "安装方式不合法："+err.Error()
		return o
	}
	r := m.runner()
	switch im.Kind {
	case "docker":
		o.Title = "Docker 容器"
		eng := m.dockerEngine()
		if eng == "" {
			o.Reason = "本机没有 docker 或 podman"
			eng = "docker"
		}
		run := []string{eng, "run", "-d", "--name", containerName(id), "--restart", "unless-stopped", "--label", containerLabel() + "=" + id}
		for _, p := range im.Ports {
			run = append(run, "-p", p)
		}
		run = append(append(run, im.Image), im.Args...)
		o.Steps = []string{
			eng + " pull " + im.Image,
			strings.Join(run, " ") + "（同名容器已存在且由 Dashbord 创建时沿用它）",
			"绑定为本机服务：docker · " + containerName(id),
		}
	case "brew":
		o.Title = "Homebrew"
		if r == nil || !r.LookPath("brew") {
			o.Reason = "本机没有 Homebrew（brew）"
		}
		o.Steps = []string{
			"brew install " + im.Formula,
			"如果它提供 brew 服务：brew services start " + brewName(im.Formula) + "，并绑定为本机服务",
		}
	case "github_release":
		o.Title = "GitHub Release"
		mode, reason := "", "本机服务模块不可用"
		if m.Gen != nil {
			mode, reason = m.Gen.mode()
		}
		switch {
		case m.Releases == nil:
			o.Reason = "无法访问 GitHub"
		case mode == "":
			o.Reason = reason
		}
		asset := im.Asset
		if asset == "" {
			asset = "与本机系统、架构匹配的附件"
		} else {
			asset = expandAsset(asset, m.genGOOS(), m.goarch(), "<版本>")
		}
		svc := "systemd 用户服务 " + genUnitPrefix() + id + ".service"
		if mode == "launchd" {
			svc = "LaunchAgent " + genLabelPrefix() + id
		}
		dest := filepath.Join(m.toolsDir(), id, repoBin(im))
		o.Steps = []string{
			fmt.Sprintf("从 github.com/%s 的 Release 下载 %s", im.Repo, asset),
			"校验 sha256 摘要（Release 没有提供摘要时拒绝安装）",
			"解压出 " + repoBin(im) + "，保存为 " + m.tildify(dest),
			"生成 " + svc + "：" + strings.Join(append([]string{m.tildify(dest)}, im.Args...), " "),
		}
	}
	o.Supported = o.Reason == ""
	return o
}

// tildify shows paths under the home directory as ~/….
func (m *Module) tildify(p string) string {
	if m.Gen == nil {
		return p
	}
	if home := m.Gen.home(); home != "" && strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}

func (m *Module) genGOOS() string {
	if m.Gen != nil {
		return m.Gen.goos()
	}
	return runtime.GOOS
}

// handleInstallInfo (GET /{id}/install) previews the install methods and the current job.
func (m *Module) handleInstallInfo(w http.ResponseWriter, r *http.Request) {
	e := m.loadOr404(w, r)
	if e == nil {
		return
	}
	opts := []installOption{}
	for i, im := range installMethods(e.c.InstallHints) {
		opts = append(opts, m.option(e.c.ID, i, im))
	}
	out := map[string]any{
		"methods": opts,
		"allowed": m.InstallAllowed == nil || m.InstallAllowed(),
	}
	m.mu.Lock()
	job := m.jobs[e.c.ID]
	m.mu.Unlock()
	if job != nil {
		out["job"] = job.snapshot()
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// handleInstall (POST /{id}/install) starts an install in the background (202 + job).
func (m *Module) handleInstall(w http.ResponseWriter, r *http.Request) {
	e := m.loadOr404(w, r)
	if e == nil {
		return
	}
	var in installOpts
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Tag != "" && !regexp.MustCompile(`^[A-Za-z0-9._+-]{1,100}$`).MatchString(in.Tag) {
		writeErr(w, http.StatusBadRequest, errors.New("版本号不合法"))
		return
	}
	methods := installMethods(e.c.InstallHints)
	if in.Index < 0 || in.Index >= len(methods) {
		writeErr(w, http.StatusBadRequest, errors.New("没有这种安装方式"))
		return
	}
	im := methods[in.Index]
	if o := m.option(e.c.ID, in.Index, im); !o.Supported {
		writeErr(w, http.StatusBadRequest, errors.New(o.Reason))
		return
	}
	m.mu.Lock()
	if m.jobs == nil {
		m.jobs = map[string]*installJob{}
	}
	if j := m.jobs[e.c.ID]; j != nil {
		j.mu.Lock()
		running := j.Running
		j.mu.Unlock()
		if running {
			m.mu.Unlock()
			writeErr(w, http.StatusConflict, errors.New("安装正在进行中"))
			return
		}
	}
	job := &installJob{kind: im.Kind, Running: true, Started: time.Now(), Logs: []string{}}
	m.jobs[e.c.ID] = job
	m.mu.Unlock()

	id, name := e.c.ID, title(*e)
	if m.bus != nil {
		m.bus.Publish(events.TaskEvent(m.installTask(id, name, job), true))
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.runInstall(id, im, in, job)
		if m.bus != nil {
			m.bus.Publish(events.TaskEvent(m.installTask(id, name, job), false))
		}
	}()
	httpx.WriteJSON(w, http.StatusAccepted, job.snapshot())
}

func (m *Module) runInstall(id string, im InstallMethod, opts installOpts, job *installJob) {
	ctx, cancel := context.WithTimeout(context.Background(), installTimeout)
	defer cancel()
	go func() {
		select {
		case <-m.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	msg, err := m.install(ctx, id, im, opts, job.logf)
	job.mu.Lock()
	job.Running, job.Done, job.Finished = false, true, time.Now()
	if err != nil {
		job.Error = err.Error()
	} else {
		job.Message = msg
	}
	job.mu.Unlock()
	if err != nil {
		job.logf("[失败] %v", err)
		log.Printf("extconn %s: install (%s) failed: %v", id, im.Kind, err)
		return
	}
	job.logf("[完成] %s", msg)
}

// install runs one method and binds the result on this device.
func (m *Module) install(ctx context.Context, id string, im InstallMethod, opts installOpts, logf func(string, ...any)) (string, error) {
	e, err := m.load(id)
	if err != nil {
		return "", err
	}
	var (
		ref  *connector.ServiceRef
		spec *ServiceSpec
		msgs []string
	)
	switch im.Kind {
	case "docker":
		ref, msgs, err = m.installDocker(ctx, id, title(*e), im, opts, logf)
	case "brew":
		ref, msgs, err = m.installBrew(ctx, im, opts, logf)
	case "github_release":
		ref, spec, msgs, err = m.installRelease(ctx, e, im, opts, logf)
	default:
		err = fmt.Errorf("不支持的安装方式 %q", im.Kind)
	}
	if err != nil {
		return "", err
	}
	if ref != nil {
		if err := m.bindInstalled(id, *ref, spec); err != nil {
			return "", err
		}
		logf("已绑定本机服务 %s · %s", ref.Kind, ref.Ref)
	}
	ne, err := m.load(id)
	if err == nil {
		if m.active(*ne) {
			m.checkOne(ctx, *ne, false)
		} else {
			msgs = append(msgs, "接下来在本机启用它（确认地址和身份）")
		}
	}
	msg := strings.Join(msgs, "，")
	nonce := int64(0)
	if ne != nil && ne.l != nil {
		nonce = ne.l.UINonce
	}
	m.changed(id, nonce, title(*e)+"："+msg)
	return msg, nil
}

// bindInstalled binds the installed service on this device (creating an untrusted local row when
// the connector is still pending here, like 「为它创建服务」).
func (m *Module) bindInstalled(id string, ref connector.ServiceRef, spec *ServiceSpec) error {
	e, err := m.load(id)
	if err != nil {
		return err
	}
	l := DynamicConnectorLocal{ConnectorID: id, UINonce: 1}
	if e.l != nil {
		l = *e.l
	}
	if spec != nil {
		l.ServiceSpec, _ = json.Marshal(spec)
	}
	l.ServiceRef, _ = json.Marshal(ref)
	l.RuntimeMode = runtimeService
	return m.st.SaveDynamicConnectorLocal(l)
}

// stream runs a command, logging its output line by line.
func (m *Module) stream(ctx context.Context, logf func(string, ...any), name string, args ...string) error {
	logf("$ %s %s", name, strings.Join(args, " "))
	rc, err := m.runner().Stream(ctx, Cmd{Name: name, Args: args})
	if err != nil {
		return err
	}
	defer rc.Close()
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if line := strings.TrimRight(sc.Text(), "\r"); strings.TrimSpace(line) != "" {
			logf("  %s", line)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%s %s 失败：%w", name, args[0], err)
	}
	return nil
}

func (m *Module) installDocker(ctx context.Context, id, name string, im InstallMethod, opts installOpts, logf func(string, ...any)) (*connector.ServiceRef, []string, error) {
	eng := m.dockerEngine()
	if eng == "" {
		return nil, nil, errors.New("本机没有 docker 或 podman")
	}
	cname := containerName(id)
	if err := m.stream(ctx, logf, eng, "pull", im.Image); err != nil {
		return nil, nil, dockerHint(err)
	}
	msgs := []string{}
	out, err := m.runner().Run(ctx, Cmd{Name: eng, Args: []string{"inspect", "-f", `{{index .Config.Labels "` + containerLabel() + `"}}`, cname}})
	if err == nil {
		if strings.TrimSpace(string(out)) != id {
			return nil, nil, fmt.Errorf("已经有一个不是 Dashbord 创建的容器 %s，为安全起见不改动它：请换个名字或直接在「绑定本机系统服务」里绑定它", cname)
		}
		logf("容器 %s 已存在（由 Dashbord 创建），沿用它，不重建（容器里的数据保持不变）", cname)
		msgs = append(msgs, "沿用已有容器 "+cname)
		if opts.start() {
			if err := m.stream(ctx, logf, eng, "start", cname); err != nil {
				return nil, nil, err
			}
		}
	} else {
		verb := "create"
		if opts.start() {
			verb = "run"
		}
		args := []string{verb}
		if verb == "run" {
			args = append(args, "-d")
		}
		args = append(args, "--name", cname, "--restart", "unless-stopped", "--label", containerLabel()+"="+id)
		for _, p := range im.Ports {
			args = append(args, "-p", p)
		}
		args = append(append(args, im.Image), im.Args...)
		if err := m.stream(ctx, logf, eng, args...); err != nil {
			return nil, nil, dockerHint(err)
		}
		msgs = append(msgs, "已创建容器 "+cname)
	}
	if opts.start() {
		msgs = append(msgs, "已启动")
	}
	return &connector.ServiceRef{Kind: "docker", Scope: "user", Ref: cname, Name: name}, msgs, nil
}

func dockerHint(err error) error {
	if s := err.Error(); strings.Contains(s, "permission denied") && strings.Contains(s, "docker") {
		return fmt.Errorf("%w（当前用户无权访问 docker：把它加入 docker 组，或使用 podman）", err)
	}
	return err
}

func (m *Module) installBrew(ctx context.Context, im InstallMethod, opts installOpts, logf func(string, ...any)) (*connector.ServiceRef, []string, error) {
	if err := m.stream(ctx, logf, "brew", "install", im.Formula); err != nil {
		return nil, nil, err
	}
	name := brewName(im.Formula)
	msgs := []string{"已安装 " + im.Formula}
	if _, err := m.runner().Run(ctx, Cmd{Name: "brew", Args: []string{"services", "info", name, "--json"}}); err != nil {
		logf("%s 没有提供 brew 服务", name)
		msgs = append(msgs, "它没有提供 brew 服务：请用「为它创建服务」或自行启动")
		return nil, msgs, nil
	}
	if opts.start() {
		if err := m.stream(ctx, logf, "brew", "services", "start", name); err != nil {
			return nil, nil, err
		}
		msgs = append(msgs, "已启动 brew 服务")
	}
	return &connector.ServiceRef{Kind: "brew", Scope: "user", Ref: name, Name: name}, msgs, nil
}

// ---------------------------------------------------------------- github_release

var archAliases = map[string][]string{
	"amd64": {"amd64", "x86_64", "x64"},
	"arm64": {"arm64", "aarch64"},
	"386":   {"386", "i386", "x86"},
	"arm":   {"armv7", "armhf", "arm"},
}

var osAliases = map[string][]string{
	"linux":  {"linux"},
	"darwin": {"darwin", "macos", "apple", "osx"},
}

// expandAsset fills the {os} {arch} {version} {tag} placeholders of an asset name template.
func expandAsset(tpl, goos, goarch, tag string) string {
	return strings.NewReplacer("{os}", goos, "{arch}", goarch, "{version}", strings.TrimPrefix(tag, "v"), "{tag}", tag).Replace(tpl)
}

func archiveKind(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.HasSuffix(n, ".tar.gz"), strings.HasSuffix(n, ".tgz"):
		return "tar.gz"
	case strings.HasSuffix(n, ".zip"):
		return "zip"
	case strings.HasSuffix(n, ".gz"):
		return "gz"
	}
	ext := path.Ext(n)
	if ext == "" || ext == ".bin" || regexp.MustCompile(`^\.v?\d+$`).MatchString(ext) {
		return "raw"
	}
	return "" // .tar.xz, .deb, .rpm, .dmg, .pkg, .exe, … are not supported
}

var sideFileRe = regexp.MustCompile(`(?i)(\.(sha256|sha256sum|sha512|md5|sig|asc|pem|sbom|json|txt|intoto\.jsonl)$|checksums?|sha256sums)`)

// pickAsset resolves the asset for this platform.
func pickAsset(rel *plugins.Release, im InstallMethod, goos, goarch string) (plugins.ReleaseAsset, error) {
	if im.Asset != "" {
		want := expandAsset(im.Asset, goos, goarch, rel.Tag)
		for _, a := range rel.Assets {
			if a.Name == want {
				return a, nil
			}
		}
		return plugins.ReleaseAsset{}, fmt.Errorf("Release %s 里没有 %s", rel.Tag, want)
	}
	var hits []plugins.ReleaseAsset
	for _, a := range rel.Assets {
		n := strings.ToLower(a.Name)
		if sideFileRe.MatchString(n) || archiveKind(n) == "" {
			continue
		}
		if containsAny(n, osAliases[goos]) && containsAny(n, archAliases[goarch]) {
			hits = append(hits, a)
		}
	}
	if len(hits) > 1 {
		var tgz []plugins.ReleaseAsset
		for _, a := range hits {
			if archiveKind(a.Name) == "tar.gz" {
				tgz = append(tgz, a)
			}
		}
		if len(tgz) == 1 {
			return tgz[0], nil
		}
	}
	if len(hits) == 1 {
		return hits[0], nil
	}
	if len(hits) == 0 {
		return plugins.ReleaseAsset{}, fmt.Errorf("Release %s 里没有适合 %s/%s 的附件", rel.Tag, goos, goarch)
	}
	names := []string{}
	for _, a := range hits {
		names = append(names, a.Name)
	}
	return plugins.ReleaseAsset{}, fmt.Errorf("Release %s 里有多个可能的附件（%s），清单需要用 install.asset 指明", rel.Tag, strings.Join(names, "、"))
}

func containsAny(s string, subs []string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

var hexSHA256 = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// expectedSHA256 finds the published sha256 of asset: its GitHub digest, a "<asset>.sha256" file,
// or a checksums file of the release. No published digest → error (never install unverified).
func (m *Module) expectedSHA256(ctx context.Context, rel *plugins.Release, asset plugins.ReleaseAsset) (string, string, error) {
	if d, ok := strings.CutPrefix(asset.Digest, "sha256:"); ok && hexSHA256.MatchString(d) {
		return strings.ToLower(d), "GitHub 附件摘要", nil
	}
	lname := strings.ToLower(asset.Name)
	var single, lists []plugins.ReleaseAsset
	for _, a := range rel.Assets {
		n := strings.ToLower(a.Name)
		switch {
		case n == lname+".sha256" || n == lname+".sha256sum":
			single = append(single, a)
		case strings.Contains(n, "checksum") || strings.Contains(n, "sha256sums") || n == "sha256sum.txt":
			lists = append(lists, a)
		}
	}
	for _, a := range append(single, lists...) {
		if a.Size > 1<<20 {
			continue
		}
		body, err := m.Releases.GitHubAsset(ctx, a.URL, 1<<20)
		if err != nil {
			return "", "", fmt.Errorf("下载校验文件 %s 失败：%w", a.Name, err)
		}
		if sum := findChecksum(string(body), asset.Name); sum != "" {
			return sum, a.Name, nil
		}
	}
	return "", "", fmt.Errorf("Release %s 没有提供 %s 的 sha256 摘要（GitHub 附件摘要或 checksums 文件），为安全起见不安装", rel.Tag, asset.Name)
}

// findChecksum parses "sha256sum" style lines ("<hex>  [*]name") or a bare digest.
func findChecksum(body, name string) string {
	lines := strings.Split(strings.TrimSpace(body), "\n")
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) >= 2 && hexSHA256.MatchString(f[0]) {
			n := strings.TrimPrefix(strings.TrimPrefix(f[len(f)-1], "*"), "./")
			if n == name || path.Base(n) == name {
				return strings.ToLower(f[0])
			}
		}
	}
	if len(lines) == 1 {
		if f := strings.Fields(lines[0]); len(f) >= 1 && hexSHA256.MatchString(f[0]) && (len(f) == 1 || path.Base(strings.TrimPrefix(f[1], "*")) == name) {
			return strings.ToLower(f[0])
		}
	}
	return ""
}

// extractBinary returns the file named bin from the downloaded asset.
func extractBinary(assetName string, data []byte, bin string) ([]byte, error) {
	read := func(r io.Reader) ([]byte, error) {
		b, err := io.ReadAll(io.LimitReader(r, maxToolBinary+1))
		if err != nil {
			return nil, err
		}
		if len(b) > maxToolBinary {
			return nil, fmt.Errorf("%s 超过 %d MB 上限", bin, maxToolBinary>>20)
		}
		return b, nil
	}
	switch archiveKind(assetName) {
	case "raw":
		return data, nil
	case "gz":
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return read(gz)
	case "tar.gz":
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		tr := tar.NewReader(gz)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			if h.Typeflag == tar.TypeReg && path.Base(h.Name) == bin {
				return read(tr)
			}
		}
	case "zip":
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if !f.FileInfo().Mode().IsRegular() || path.Base(f.Name) != bin {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return read(rc)
		}
	default:
		return nil, fmt.Errorf("不支持的附件格式：%s（支持 .tar.gz / .tgz / .zip / .gz 和单个可执行文件）", assetName)
	}
	return nil, fmt.Errorf("%s 里没有名为 %s 的文件（清单可以用 install.bin 指明）", assetName, bin)
}

func (m *Module) installRelease(ctx context.Context, e *entry, im InstallMethod, opts installOpts, logf func(string, ...any)) (*connector.ServiceRef, *ServiceSpec, []string, error) {
	id := e.c.ID
	goos, goarch := m.genGOOS(), m.goarch()
	logf("读取 github.com/%s 的 Release%s", im.Repo, map[bool]string{true: "（最新）", false: " " + opts.Tag}[opts.Tag == ""])
	rel, err := m.Releases.GitHubRelease(ctx, im.Repo, opts.Tag)
	if err != nil {
		return nil, nil, nil, err
	}
	asset, err := pickAsset(rel, im, goos, goarch)
	if err != nil {
		return nil, nil, nil, err
	}
	want, source, err := m.expectedSHA256(ctx, rel, asset)
	if err != nil {
		return nil, nil, nil, err
	}
	if asset.Size > maxToolDownload {
		return nil, nil, nil, fmt.Errorf("%s 超过 %d MB 上限", asset.Name, maxToolDownload>>20)
	}
	logf("下载 %s（%s，%.1f MB）", asset.Name, rel.Tag, float64(asset.Size)/(1<<20))
	data, err := m.Releases.GitHubAsset(ctx, asset.URL, maxToolDownload)
	if err != nil {
		return nil, nil, nil, err
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != want {
		return nil, nil, nil, fmt.Errorf("sha256 校验失败：期望 %s（来自 %s），实际 %s。已丢弃下载内容", want, source, got)
	}
	logf("sha256 校验通过（%s）", source)
	bin := repoBin(im)
	exe, err := extractBinary(asset.Name, data, bin)
	if err != nil {
		return nil, nil, nil, err
	}
	dir := filepath.Join(m.toolsDir(), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, nil, err
	}
	dest := filepath.Join(dir, bin)
	tmp := dest + ".tmp-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := os.WriteFile(tmp, exe, 0o755); err != nil {
		return nil, nil, nil, err
	}
	if err := os.Rename(tmp, dest); err != nil { // atomic: a running old binary keeps its inode
		_ = os.Remove(tmp)
		return nil, nil, nil, err
	}
	_ = os.WriteFile(filepath.Join(dir, "VERSION"), []byte(rel.Tag+"\n"+asset.Name+"\nsha256:"+want+"\n"), 0o644)
	logf("已保存 %s", dest)

	spec := ServiceSpec{Exec: dest, Args: im.Args, Autostart: opts.Autostart}
	if prev := specOf(e.l); prev != nil {
		spec.Env, spec.WorkDir = prev.Env, prev.WorkDir // keep the user's environment / work dir
	}
	gen, ref, note, err := m.Gen.write(ctx, id, title(*e), spec)
	if err != nil {
		return nil, nil, nil, err
	}
	logf("已生成服务 %s", ref.Ref)
	if note != "" {
		logf("%s", note)
	}
	msgs := []string{"已安装 " + rel.Tag}
	if opts.start() && m.Control != nil {
		action := "start"
		if m.Probe != nil && m.Probe(ctx, ref).State == connector.RuntimeRunning {
			action = "restart"
		}
		if _, err := m.Control(ctx, ref, action); err != nil {
			logf("启动失败：%v", err)
			msgs = append(msgs, "启动失败："+err.Error())
		} else {
			logf("已%s服务", serviceActions[action])
			msgs = append(msgs, "已"+serviceActions[action])
		}
	}
	return &ref, &gen, msgs, nil
}

// routes (registered from Mount).
func (m *Module) mountInstall(r chi.Router) {
	r.Get("/connectors/dynamic/{id}/install", m.handleInstallInfo)
	r.Post("/connectors/dynamic/{id}/install", m.handleInstall)
}
