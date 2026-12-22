package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/tp-life/workbench/connector"
	"github.com/tp-life/workbench/httpx"
)

/*
 * 「为它创建服务」: turn an executable on this machine into a service owned by the init
 * system, then bind it like any other service. The process is never a child of Dashbord.
 *
 *   Linux (non-root): ~/.config/systemd/user/<brand>-connector-<id>.service, environment in the
 *                     0600 file <brand>-connector-<id>.env next to it (not in the unit body).
 *   macOS:            ~/Library/LaunchAgents/com.<brand>.connector.<id>.plist (0600).
 *
 * The spec (local paths, environment) is kept in dynamic_connector_local.service_spec and never
 * synced. Only units with this prefix that this device generated are ever removed.
 */

const (
	maxSpecArgs = 64
	maxSpecEnv  = 64
)

// ServiceSpec is what the user filled in for a generated service.
type ServiceSpec struct {
	Exec      string            `json:"exec"` // absolute, or ~/…
	Args      []string          `json:"args"`
	WorkDir   string            `json:"work_dir,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Autostart bool              `json:"autostart"`
	// Generated describes the files written on this device (read-only for the client).
	Kind  string   `json:"kind,omitempty"` // systemd | launchd
	Ref   string   `json:"ref,omitempty"`  // unit / label
	Files []string `json:"files,omitempty"`
}

// ServiceGen holds the platform details (overridable in tests).
type ServiceGen struct {
	Runner Runner
	GOOS   string
	Home   string
	Euid   int // -1 = os.Geteuid()
	Uid    int // -1 = os.Getuid()
}

func (g *ServiceGen) goos() string {
	if g.GOOS != "" {
		return g.GOOS
	}
	return runtime.GOOS
}

func (g *ServiceGen) home() string {
	if g.Home != "" {
		return g.Home
	}
	h, _ := os.UserHomeDir()
	return h
}

func (g *ServiceGen) euid() int {
	if g.Euid >= 0 {
		return g.Euid
	}
	return os.Geteuid()
}

func (g *ServiceGen) uid() int {
	if g.Uid >= 0 {
		return g.Uid
	}
	return os.Getuid()
}

// mode reports how services are generated here ("" = not supported, with the reason).
func (g *ServiceGen) mode() (string, string) {
	if g == nil || g.Runner == nil {
		return "", "本机服务模块不可用"
	}
	switch g.goos() {
	case "linux":
		if g.euid() == 0 {
			return "", "Dashbord 以 root 运行时不生成用户服务：请自行创建系统服务后在「绑定本机系统服务」里填写"
		}
		return "systemd", ""
	case "darwin":
		return "launchd", ""
	}
	return "", "这个平台不支持生成服务，请选择「自行管理」"
}

func (g *ServiceGen) refOf(mode, id string) (ref string, files []string) {
	if mode == "launchd" {
		label := genLabelPrefix() + id
		return label, []string{filepath.Join(g.home(), "Library", "LaunchAgents", label+".plist")}
	}
	dir := filepath.Join(g.home(), ".config", "systemd", "user")
	unit := genUnitPrefix() + id + ".service"
	return unit, []string{filepath.Join(dir, unit), filepath.Join(dir, genUnitPrefix()+id+".env")}
}

var envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

func expandHome(home, p string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

func badChars(s string) bool { return strings.ContainsAny(s, "\x00\r\n") }

// normalize validates the user's input and resolves paths (the stored spec keeps ~/ as typed).
func (g *ServiceGen) normalize(in ServiceSpec) (ServiceSpec, string, string, error) {
	out := ServiceSpec{Exec: strings.TrimSpace(in.Exec), WorkDir: strings.TrimSpace(in.WorkDir), Autostart: in.Autostart, Args: []string{}, Env: map[string]string{}}
	exe := expandHome(g.home(), out.Exec)
	if exe == "" || !filepath.IsAbs(exe) || badChars(exe) {
		return out, "", "", errors.New("可执行文件需要填写绝对路径（可用 ~/ 开头）")
	}
	fi, err := os.Stat(exe)
	if err != nil {
		return out, "", "", fmt.Errorf("找不到可执行文件 %s", exe)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return out, "", "", fmt.Errorf("%s 不是可执行文件", exe)
	}
	if len(in.Args) > maxSpecArgs {
		return out, "", "", fmt.Errorf("参数最多 %d 个", maxSpecArgs)
	}
	for _, a := range in.Args {
		if badChars(a) || len(a) > 4096 {
			return out, "", "", errors.New("参数不能包含换行，且每个不超过 4096 字符")
		}
		out.Args = append(out.Args, a)
	}
	wd := filepath.Dir(exe)
	if out.WorkDir != "" {
		wd = expandHome(g.home(), out.WorkDir)
		if !filepath.IsAbs(wd) || badChars(wd) {
			return out, "", "", errors.New("工作目录需要填写绝对路径（可用 ~/ 开头）")
		}
		if fi, err := os.Stat(wd); err != nil || !fi.IsDir() {
			return out, "", "", fmt.Errorf("工作目录 %s 不存在", wd)
		}
	}
	if len(in.Env) > maxSpecEnv {
		return out, "", "", fmt.Errorf("环境变量最多 %d 个", maxSpecEnv)
	}
	for k, v := range in.Env {
		k = strings.TrimSpace(k)
		if !envKeyRe.MatchString(k) {
			return out, "", "", fmt.Errorf("环境变量名 %q 不合法", k)
		}
		if badChars(v) || len(v) > 8192 {
			return out, "", "", fmt.Errorf("环境变量 %s 的值不能包含换行", k)
		}
		out.Env[k] = v
	}
	return out, exe, wd, nil
}

// systemdArg quotes one ExecStart word: no specifier (%) or variable ($) expansion.
func systemdArg(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "%", "%%")
	s = strings.ReplaceAll(s, "$", "$$")
	return `"` + s + `"`
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func renderUnit(name, exe, wd, envFile string, args []string) string {
	// The display name goes into a comment and Description=: never let it start a new line.
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, name)
	var b strings.Builder
	fmt.Fprintf(&b, "# Generated by Dashbord for the external connector %q. Edit it in Dashbord (扩展中心), not here.\n", name)
	fmt.Fprintf(&b, "[Unit]\nDescription=%s (Dashbord external connector)\nWants=network-online.target\nAfter=network-online.target\n\n[Service]\nType=simple\n", strings.ReplaceAll(name, "%", "%%"))
	words := []string{systemdArg(exe)}
	for _, a := range args {
		words = append(words, systemdArg(a))
	}
	fmt.Fprintf(&b, "ExecStart=%s\n", strings.Join(words, " "))
	fmt.Fprintf(&b, "WorkingDirectory=%s\n", strings.ReplaceAll(wd, "%", "%%"))
	fmt.Fprintf(&b, "EnvironmentFile=-%s\n", strings.ReplaceAll(envFile, "%", "%%"))
	b.WriteString("Restart=on-failure\nRestartSec=5\n\n[Install]\nWantedBy=default.target\n")
	return b.String()
}

func renderEnvFile(env map[string]string) string {
	var b strings.Builder
	b.WriteString("# Generated by Dashbord (environment of an external connector service).\n")
	for _, k := range sortedKeys(env) {
		v := strings.ReplaceAll(env[k], `\`, `\\`)
		v = strings.ReplaceAll(v, `"`, `\"`)
		fmt.Fprintf(&b, "%s=\"%s\"\n", k, v)
	}
	return b.String()
}

func renderPlist(label, exe, wd, logFile string, args []string, env map[string]string, autostart bool) string {
	x := html.EscapeString
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Generated by Dashbord for an external connector. Edit it in Dashbord (扩展中心), not here. -->
<plist version="1.0">
<dict>
  <key>Label</key><string>` + x(label) + `</string>
  <key>ProgramArguments</key><array>
    <string>` + x(exe) + `</string>
`)
	for _, a := range args {
		b.WriteString("    <string>" + x(a) + "</string>\n")
	}
	b.WriteString("  </array>\n  <key>WorkingDirectory</key><string>" + x(wd) + "</string>\n")
	if autostart {
		b.WriteString("  <key>RunAtLoad</key><true/>\n")
	} else {
		b.WriteString("  <key>RunAtLoad</key><false/>\n")
	}
	b.WriteString(`  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>10</integer>
  <key>StandardOutPath</key><string>` + x(logFile) + `</string>
  <key>StandardErrorPath</key><string>` + x(logFile) + `</string>
`)
	if len(env) > 0 {
		b.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
		for _, k := range sortedKeys(env) {
			fmt.Fprintf(&b, "    <key>%s</key><string>%s</string>\n", x(k), x(env[k]))
		}
		b.WriteString("  </dict>\n")
	}
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

func (g *ServiceGen) systemctl(ctx context.Context, args ...string) error {
	_, err := g.Runner.Run(ctx, Cmd{Name: "systemctl", Args: append([]string{"--user"}, args...)})
	return err
}

func (g *ServiceGen) launchctl(ctx context.Context, args ...string) error {
	_, err := g.Runner.Run(ctx, Cmd{Name: "launchctl", Args: args})
	return err
}

// write generates (or regenerates) the service files and registers them with the init system.
// It does not start the service. Returns the bound ref and a note for the user.
func (g *ServiceGen) write(ctx context.Context, id, name string, spec ServiceSpec) (ServiceSpec, connector.ServiceRef, string, error) {
	mode, why := g.mode()
	if mode == "" {
		return spec, connector.ServiceRef{}, "", errors.New(why)
	}
	spec, exe, wd, err := g.normalize(spec)
	if err != nil {
		return spec, connector.ServiceRef{}, "", err
	}
	ref, files := g.refOf(mode, id)
	spec.Kind, spec.Ref, spec.Files = mode, ref, files
	if err := os.MkdirAll(filepath.Dir(files[0]), 0o755); err != nil {
		return spec, connector.ServiceRef{}, "", err
	}
	note := ""
	if mode == "launchd" {
		// A loaded job keeps its old definition: unload it first (start bootstraps the new plist).
		_ = g.launchctl(ctx, "bootout", fmt.Sprintf("gui/%d/%s", g.uid(), ref))
		logFile := filepath.Join(g.home(), "Library", "Logs", genUnitPrefix()+id+".log")
		if err := os.WriteFile(files[0], []byte(renderPlist(ref, exe, wd, logFile, spec.Args, spec.Env, spec.Autostart)), 0o600); err != nil {
			return spec, connector.ServiceRef{}, "", err
		}
		if spec.Autostart {
			note = "登录本机账户时会自动启动"
		}
	} else {
		if err := os.WriteFile(files[1], []byte(renderEnvFile(spec.Env)), 0o600); err != nil {
			return spec, connector.ServiceRef{}, "", err
		}
		if err := os.WriteFile(files[0], []byte(renderUnit(name, exe, wd, files[1], spec.Args)), 0o600); err != nil {
			return spec, connector.ServiceRef{}, "", err
		}
		if err := g.systemctl(ctx, "daemon-reload"); err != nil {
			return spec, connector.ServiceRef{}, "", fmt.Errorf("systemctl --user daemon-reload 失败: %w", err)
		}
		if spec.Autostart {
			if err := g.systemctl(ctx, "enable", ref); err != nil {
				return spec, connector.ServiceRef{}, "", fmt.Errorf("设置开机自启失败: %w", err)
			}
			if out, err := g.Runner.Run(ctx, Cmd{Name: "loginctl", Args: []string{"show-user", currentUser(), "--property=Linger", "--value"}}); err != nil || strings.TrimSpace(string(out)) != "yes" {
				note = "已设为开机自启，但本机账户未开启 linger，只会在登录后启动（可执行 loginctl enable-linger）"
			} else {
				note = "已设为开机自启"
			}
		} else {
			_ = g.systemctl(ctx, "disable", ref)
		}
	}
	return spec, connector.ServiceRef{Kind: mode, Scope: "user", Ref: ref, Name: name}, note, nil
}

// remove stops, unregisters and deletes the generated files. Only acts on generated refs.
func (g *ServiceGen) remove(ctx context.Context, spec ServiceSpec) error {
	if (spec.Kind != "systemd" || !strings.HasPrefix(spec.Ref, genUnitPrefix())) && (spec.Kind != "launchd" || !strings.HasPrefix(spec.Ref, genLabelPrefix())) {
		return errors.New("只能删除由 Dashbord 生成的服务")
	}
	if spec.Kind == "launchd" {
		_ = g.launchctl(ctx, "bootout", fmt.Sprintf("gui/%d/%s", g.uid(), spec.Ref))
	} else {
		_ = g.systemctl(ctx, "disable", "--now", spec.Ref)
	}
	for _, f := range spec.Files {
		base := filepath.Base(f)
		if !strings.HasPrefix(base, genUnitPrefix()) && !strings.HasPrefix(base, genLabelPrefix()) {
			continue // never delete anything this feature did not name
		}
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if spec.Kind == "systemd" {
		_ = g.systemctl(ctx, "daemon-reload")
	}
	return nil
}

func currentUser() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return fmt.Sprint(os.Getuid())
}

func specOf(l *DynamicConnectorLocal) *ServiceSpec {
	if l == nil || len(l.ServiceSpec) == 0 {
		return nil
	}
	var s ServiceSpec
	if json.Unmarshal(l.ServiceSpec, &s) != nil || s.Ref == "" {
		return nil
	}
	return &s
}

// generatedBound reports whether the bound service is the one this device generated.
func generatedBound(l *DynamicConnectorLocal) bool {
	s, ref := specOf(l), serviceRefOf(l)
	return s != nil && ref != nil && ref.Kind == s.Kind && ref.Ref == s.Ref
}

// ---------------------------------------------------------------- HTTP

func (m *Module) handleServiceGenInfo(w http.ResponseWriter, r *http.Request) {
	mode, why := m.Gen.mode()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"supported": mode != "", "kind": mode, "message": why})
}

// handleServiceGen (PUT /{id}/service-unit) writes the service, binds it, and optionally starts
// (or restarts) it. The local row is created when missing, still untrusted, so a per-device
// connector can be started before it is enabled here (the state stays 待在本机启用).
func (m *Module) handleServiceGen(w http.ResponseWriter, r *http.Request) {
	e := m.loadOr404(w, r)
	if e == nil {
		return
	}
	var in struct {
		ServiceSpec
		Start bool `json:"start"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	spec, ref, note, err := m.Gen.write(ctx, e.c.ID, title(*e), in.ServiceSpec)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	l := DynamicConnectorLocal{ConnectorID: e.c.ID, UINonce: 1}
	if e.l != nil {
		l = *e.l
	}
	l.ServiceSpec, _ = json.Marshal(spec)
	l.ServiceRef, _ = json.Marshal(ref)
	l.RuntimeMode = runtimeService
	if err := m.st.SaveDynamicConnectorLocal(l); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	msgs := []string{"已生成服务 " + ref.Ref}
	if note != "" {
		msgs = append(msgs, note)
	}
	if in.Start && m.Control != nil {
		action := "start"
		if m.Probe != nil && m.Probe(ctx, ref).State == connector.RuntimeRunning {
			action = "restart"
		}
		if _, err := m.Control(ctx, ref, action); err != nil {
			msgs = append(msgs, "启动失败："+err.Error())
		} else {
			msgs = append(msgs, "已"+serviceActions[action])
		}
	}
	m.changed(e.c.ID, l.UINonce, strings.Join(msgs, "，"))
	if ne, err := m.load(e.c.ID); err == nil && m.active(*ne) {
		go m.checkOne(context.Background(), *ne, false)
	}
	m.writeViewNote(w, e.c.ID, strings.Join(msgs, "，"))
}

// handleServiceGenDelete (DELETE /{id}/service-unit) stops and deletes the generated service and
// switches the connector back to user-managed.
func (m *Module) handleServiceGenDelete(w http.ResponseWriter, r *http.Request) {
	e := m.loadOr404(w, r)
	if e == nil {
		return
	}
	spec := specOf(e.l)
	if spec == nil {
		writeErr(w, http.StatusNotFound, errors.New("这台设备没有为它生成过服务"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	if err := m.Gen.remove(ctx, *spec); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	l := *e.l
	if generatedBound(&l) {
		l.ServiceRef, l.RuntimeMode = nil, runtimeExternal
	}
	l.ServiceSpec = nil
	if err := m.st.SaveDynamicConnectorLocal(l); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed(e.c.ID, l.UINonce, "已删除生成的服务 "+spec.Ref)
	m.writeView(w, e.c.ID)
}
