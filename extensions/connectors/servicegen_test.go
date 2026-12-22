package connectors

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tp-life/workbench/connector"
)

type fakeRunner struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeRunner) Run(_ context.Context, c Cmd) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c.Name+" "+strings.Join(c.Args, " "))
	if c.Name == "loginctl" {
		return []byte("no\n"), nil
	}
	return nil, nil
}
func (f *fakeRunner) Stream(context.Context, Cmd) (io.ReadCloser, error) { return nil, nil }
func (f *fakeRunner) LookPath(string) bool                                      { return true }
func (f *fakeRunner) joined() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, "\n")
}

func fakeExe(t *testing.T, home string) string {
	t.Helper()
	exe := filepath.Join(home, "bin", "task-shelf")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestServiceGenSystemd(t *testing.T) {
	m, h, _ := newTestModule(t)
	u := newUpstream(t, "task-shelf")
	create(t, h, u.URL)
	home := t.TempDir()
	fakeExe(t, home)
	run := &fakeRunner{}
	m.Gen = &ServiceGen{Runner: run, GOOS: "linux", Home: home, Euid: 1000, Uid: 1000}
	var controlled []string
	m.Control = func(_ context.Context, ref connector.ServiceRef, action string) (connector.ServiceRuntime, error) {
		controlled = append(controlled, action+" "+ref.Kind+" "+ref.Ref)
		return connector.ServiceRuntime{ServiceRef: ref, State: connector.RuntimeRunning}, nil
	}

	// Validation: relative path, missing file, bad env key, newline in an argument.
	for _, bad := range []map[string]any{
		{"exec": "bin/task-shelf"},
		{"exec": "~/bin/nope"},
		{"exec": "~/bin/task-shelf", "env": map[string]string{"1BAD": "x"}},
		{"exec": "~/bin/task-shelf", "args": []string{"a\nExecStartPre=/bin/evil"}},
	} {
		if rec, _ := call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/service-unit", bad); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %v, got %d %s", bad, rec.Code, rec.Body.String())
		}
	}

	rec, out := call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/service-unit", map[string]any{
		"exec": "~/bin/task-shelf", "args": []string{"--addr", "127.0.0.1:9090", "100%$HOME"}, "env": map[string]string{"TASK_SHELF_TOKEN": `se"cret`},
		"autostart": true, "start": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("gen: %d %s", rec.Code, rec.Body.String())
	}
	dir := filepath.Join(home, ".config", "systemd", "user")
	unit, err := os.ReadFile(filepath.Join(dir, "dashbord-connector-task-shelf.service"))
	if err != nil {
		t.Fatal(err)
	}
	us := string(unit)
	if !strings.Contains(us, `ExecStart="`+filepath.Join(home, "bin", "task-shelf")+`" "--addr" "127.0.0.1:9090" "100%%$$HOME"`) {
		t.Fatalf("ExecStart quoting:\n%s", us)
	}
	if strings.Contains(us, "TASK_SHELF_TOKEN") || !strings.Contains(us, "EnvironmentFile=-"+filepath.Join(dir, "dashbord-connector-task-shelf.env")) {
		t.Fatalf("environment must live in the env file only:\n%s", us)
	}
	envFile := filepath.Join(dir, "dashbord-connector-task-shelf.env")
	env, _ := os.ReadFile(envFile)
	if !strings.Contains(string(env), `TASK_SHELF_TOKEN="se\"cret"`) {
		t.Fatalf("env file: %s", env)
	}
	if fi, _ := os.Stat(envFile); fi.Mode().Perm() != 0o600 {
		t.Fatalf("env file mode %v", fi.Mode().Perm())
	}
	calls := run.joined()
	if !strings.Contains(calls, "systemctl --user daemon-reload") || !strings.Contains(calls, "systemctl --user enable dashbord-connector-task-shelf.service") {
		t.Fatalf("systemctl calls: %s", calls)
	}
	if len(controlled) != 1 || controlled[0] != "start systemd dashbord-connector-task-shelf.service" {
		t.Fatalf("control: %v", controlled)
	}
	local := out["local"].(map[string]any)
	if local["runtime_mode"] != "service" || local["generated"] != true || !strings.Contains(out["note"].(string), "linger") {
		t.Fatalf("view after gen: %v / %v", local, out["note"])
	}
	if spec := local["service_spec"].(map[string]any); spec["exec"] != "~/bin/task-shelf" {
		t.Fatalf("spec keeps ~/ as typed: %v", spec)
	}

	// Remove the generated service: stopped, files gone, back to user-managed.
	rec, out = call(t, h, http.MethodDelete, "/api/connectors/dynamic/task-shelf/service-unit", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(envFile); !os.IsNotExist(err) {
		t.Fatal("env file should be removed")
	}
	if !strings.Contains(run.joined(), "systemctl --user disable --now dashbord-connector-task-shelf.service") {
		t.Fatalf("calls: %s", run.joined())
	}
	if l := out["local"].(map[string]any); l["runtime_mode"] != "external" || l["service_spec"] != nil {
		t.Fatalf("after remove: %v", l)
	}
}

func TestServiceGenLaunchdAndDeleteWithService(t *testing.T) {
	m, h, _ := newTestModule(t)
	u := newUpstream(t, "task-shelf")
	create(t, h, u.URL)
	home := t.TempDir()
	fakeExe(t, home)
	run := &fakeRunner{}
	m.Gen = &ServiceGen{Runner: run, GOOS: "darwin", Home: home, Euid: 501, Uid: 501}
	rec, _ := call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/service-unit", map[string]any{
		"exec": "~/bin/task-shelf", "args": []string{"--addr", "<127.0.0.1:9090>"}, "env": map[string]string{"A": "b&c"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("gen: %d %s", rec.Code, rec.Body.String())
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", "com.dashbord.connector.task-shelf.plist")
	b, err := os.ReadFile(plist)
	if err != nil {
		t.Fatal(err)
	}
	ps := string(b)
	for _, want := range []string{"<string>&lt;127.0.0.1:9090&gt;</string>", "<key>A</key><string>b&amp;c</string>", "<key>RunAtLoad</key><false/>"} {
		if !strings.Contains(ps, want) {
			t.Fatalf("plist missing %q:\n%s", want, ps)
		}
	}
	// Deleting the connector without the option leaves the service alone.
	m.LocalServicesAllowed = func() bool { return false }
	if rec, _ := call(t, h, http.MethodDelete, "/api/connectors/dynamic/task-shelf?remove_service=1", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("remove_service without capability: %d", rec.Code)
	}
	m.LocalServicesAllowed = func() bool { return true }
	if rec, _ := call(t, h, http.MethodDelete, "/api/connectors/dynamic/task-shelf?remove_service=1", nil); rec.Code != http.StatusOK {
		t.Fatalf("delete: %d", rec.Code)
	}
	if _, err := os.Stat(plist); !os.IsNotExist(err) {
		t.Fatal("plist should be removed with remove_service=1")
	}
	if !strings.Contains(run.joined(), "launchctl bootout gui/501/com.dashbord.connector.task-shelf") {
		t.Fatalf("calls: %s", run.joined())
	}
}

func TestServiceGenUnsupported(t *testing.T) {
	m, h, _ := newTestModule(t)
	u := newUpstream(t, "task-shelf")
	create(t, h, u.URL)
	m.Gen = &ServiceGen{Runner: &fakeRunner{}, GOOS: "linux", Home: t.TempDir(), Euid: 0, Uid: 0}
	_, info := call(t, h, http.MethodGet, "/api/connectors/dynamic/service-unit", nil)
	if info["supported"] != false {
		t.Fatalf("root must not generate user units: %v", info)
	}
	m.Gen.GOOS = "windows"
	if rec, _ := call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/service-unit", map[string]any{"exec": "/bin/sh"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("windows: %d", rec.Code)
	}
}

// A registration from another device can get a generated service before it is enabled here; it
// stays 待在本机启用 (no probing, no UI) until trust is confirmed, and the trust flow keeps the binding.
func TestServiceGenBeforeTrustStaysPending(t *testing.T) {
	up := newUpstream(t, "task-shelf")
	m, h, st := newTestModule(t)
	if err := st.SyncUpsertDynamicConnector(DynamicConnector{
		ID: "task-shelf", Name: "Task Shelf", Scope: ConnectorScopeShared, ExpectedManifestID: "task-shelf",
		BaseURL: up.URL, AuthType: "bearer", Secrets: map[string]string{"token": "secret-token"},
	}, false); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	fakeExe(t, home)
	m.Gen = &ServiceGen{Runner: &fakeRunner{}, GOOS: "linux", Home: home, Euid: 1000, Uid: 1000}
	rec, out := call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/service-unit", map[string]any{"exec": "~/bin/task-shelf"})
	if rec.Code != http.StatusOK {
		t.Fatalf("gen: %d %s", rec.Code, rec.Body.String())
	}
	if out["local_state"] != StatePendingLocal {
		t.Fatalf("generating a service must not enable the connector: %v", out["local_state"])
	}
	if rec, _ := call(t, h, http.MethodGet, "/api/x/task-shelf/items", nil); rec.Code != http.StatusConflict {
		t.Fatalf("proxy before trust: %d", rec.Code)
	}
	rec, out = call(t, h, http.MethodPost, "/api/connectors/dynamic/task-shelf/trust", map[string]any{"confirm": true})
	if rec.Code != http.StatusOK || out["local_state"] != StateEnabled {
		t.Fatalf("trust: %d %v", rec.Code, out["local_state"])
	}
	if l := out["local"].(map[string]any); l["runtime_mode"] != "service" || l["generated"] != true {
		t.Fatalf("binding kept after trust: %v", l)
	}
}

func TestDevModeReloadsOnUIChange(t *testing.T) {
	m, h, st := newTestModule(t)
	u := newUpstream(t, "task-shelf")
	create(t, h, u.URL)
	if rec, _ := call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/local", map[string]any{"dev_mode": true}); rec.Code != http.StatusOK {
		t.Fatalf("dev mode: %d", rec.Code)
	}
	rec, _ := call(t, h, http.MethodGet, "/connectors-ui/task-shelf/1/index.js", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("dev asset: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	nonce := func() int64 {
		l, err := st.GetDynamicConnectorLocal("task-shelf")
		if err != nil {
			t.Fatal(err)
		}
		return l.UINonce
	}
	m.devTick() // first look records the hash
	before := nonce()
	m.devTick()
	if nonce() != before {
		t.Fatal("unchanged files must not reload")
	}
	u.mu.Lock()
	u.js = "export function activate(){ /* v2 */ }"
	u.mu.Unlock()
	m.devTick()
	if nonce() != before+1 {
		t.Fatalf("changed entry should bump the nonce: %d -> %d", before, nonce())
	}
	// Dev mode off: no more polling.
	call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/local", map[string]any{"dev_mode": false})
	after := nonce()
	u.mu.Lock()
	u.js = "export function activate(){ /* v3 */ }"
	u.mu.Unlock()
	m.devTick()
	m.devTick()
	if nonce() != after {
		t.Fatal("dev mode off must not reload")
	}
}

func TestRenderUnitNameCannotInjectLines(t *testing.T) {
	u := renderUnit("x\nExecStartPre=/bin/evil", "/bin/t", "/", "/e.env", nil)
	if strings.Contains(u, "\nExecStartPre") {
		t.Fatalf("name injected a line:\n%s", u)
	}
}
