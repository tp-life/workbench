//go:build unix

package connectors

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/syncer"
)

// TestManagedHelperProcess is the managed connector used by these tests: the supervisor runs the
// test binary itself (WORKBENCH_PROTOCOL marks a supervised launch; a normal test run returns).
// The mode is the argument after "--": serve, crash, ignore-term, ready-line.
func TestManagedHelperProcess(t *testing.T) {
	if os.Getenv("WORKBENCH_PROTOCOL") != ManagedProtocol {
		return
	}
	mode, version := "serve", "1.0.0"
	for i, a := range os.Args {
		if a == "--" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
			if i+2 < len(os.Args) {
				version = os.Args[i+2]
			}
		}
	}
	if mode == "crash" {
		fmt.Fprintln(os.Stderr, "boom")
		os.Exit(3)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM)
	var ln net.Listener
	var err error
	switch {
	case mode == "ready-line":
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err == nil {
			fmt.Printf(`{"ready":true,"addr":%q}`+"\n", ln.Addr().String())
		}
	case os.Getenv("WORKBENCH_TRANSPORT") == "unix":
		ln, err = net.Listen("unix", os.Getenv("WORKBENCH_LISTEN_UNIX"))
	default:
		ln, err = net.Listen("tcp", os.Getenv("WORKBENCH_LISTEN_ADDR"))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	token := os.Getenv("WORKBENCH_AUTH_TOKEN")
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/healthz":
			w.Write([]byte("ok"))
		case "/dashbord-ui/index.js":
			w.Write([]byte("export function activate(){}"))
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"path": r.URL.Path, "pid": os.Getpid(), "version": version, "transport": os.Getenv("WORKBENCH_TRANSPORT"),
				"data_dir": os.Getenv("WORKBENCH_DATA_DIR"), "parent": os.Getenv("WORKBENCH_PARENT_PID"),
				"secret": os.Getenv("WB_SECRET_TEST"), "cwd": func() string { d, _ := os.Getwd(); return d }(),
			})
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	fmt.Println("helper serving", mode)
	for range sig {
		if mode != "ignore-term" {
			os.Exit(0)
		}
	}
}

func helperArgs(mode string, extra ...string) []string {
	return append([]string{"-test.run=^TestManagedHelperProcess$", "--", mode}, extra...)
}

func testExe(t *testing.T) string {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func newTestSupervisor(t *testing.T) *Supervisor {
	dir := shortDir(t)
	s := &Supervisor{RunDir: filepath.Join(dir, "run"), LogDir: filepath.Join(dir, "logs"), DataRoot: filepath.Join(dir, "data")}
	t.Cleanup(s.StopAll)
	return s
}

func whoami(t *testing.T, s *Supervisor, id string) (int, map[string]any) {
	t.Helper()
	rt, token, ok := s.Endpoint(id)
	if !ok {
		t.Fatalf("%s: no endpoint (%+v)", id, s.Status(id))
	}
	req, _ := http.NewRequest(http.MethodGet, "http://"+ManagedHost(id)+"/whoami", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func alive(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }

func waitFor(t *testing.T, what string, d time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestSupervisorTransportsTokenAndEnv(t *testing.T) {
	t.Setenv("WB_SECRET_TEST", "host-secret")
	for _, tr := range []string{"tcp", "unix"} {
		t.Run(tr, func(t *testing.T) {
			s := newTestSupervisor(t)
			spec := ProcSpec{ID: "shelf-" + tr, Name: "Shelf", Exec: testExe(t), Args: helperArgs("serve"), Transports: []string{tr}, Preferred: tr, HealthPath: "/healthz"}
			if err := s.StartWait(context.Background(), spec); err != nil {
				t.Fatal(err)
			}
			st := s.Status(spec.ID)
			if st.State != ProcRunning || st.Transport != tr || !alive(st.PID) {
				t.Fatalf("status = %+v", st)
			}
			code, out := whoami(t, s, spec.ID)
			if code != 200 || out["transport"] != tr || out["data_dir"] != s.DataDir(spec.ID) || out["cwd"] != s.DataDir(spec.ID) {
				t.Fatalf("whoami %d %v", code, out)
			}
			if out["secret"] != "" {
				t.Fatalf("host environment leaked to the child: %v", out["secret"])
			}
			if out["parent"] != fmt.Sprint(os.Getpid()) {
				t.Fatalf("parent pid = %v", out["parent"])
			}
			// Without the token the program refuses (the token only lives in the host).
			rt, _, _ := s.Endpoint(spec.ID)
			req, _ := http.NewRequest(http.MethodGet, "http://"+ManagedHost(spec.ID)+"/whoami", nil)
			resp, err := rt.RoundTrip(req)
			if err != nil || resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("no token: %v %v", resp, err)
			}
			resp.Body.Close()
			if tr == "unix" {
				fi, err := os.Stat(filepath.Join(s.RunDir, spec.ID+".sock"))
				if err != nil || fi.Mode().Perm() != 0o600 {
					t.Fatalf("socket: %v %v", fi, err)
				}
			}
			s.Stop(spec.ID)
			if st := s.Status(spec.ID); st.State != ProcStopped {
				t.Fatalf("after stop: %+v", st)
			}
			waitFor(t, "process exit", 2*time.Second, func() bool { return !alive(st.PID) })
			if _, _, ok := s.Endpoint(spec.ID); ok {
				t.Fatal("endpoint still served after stop")
			}
			if logs := strings.Join(s.Logs(spec.ID, 50), "\n"); !strings.Contains(logs, "helper serving") || !strings.Contains(logs, "已就绪") {
				t.Fatalf("logs: %s", logs)
			}
		})
	}
}

func TestSupervisorKillsAfterGracefulTimeout(t *testing.T) {
	s := newTestSupervisor(t)
	spec := ProcSpec{ID: "stubborn", Exec: testExe(t), Args: helperArgs("ignore-term"), HealthPath: "/healthz", Graceful: 300 * time.Millisecond}
	if err := s.StartWait(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	pid := s.Status("stubborn").PID
	start := time.Now()
	s.Stop("stubborn")
	if time.Since(start) > 3*time.Second {
		t.Fatalf("stop took %s", time.Since(start))
	}
	waitFor(t, "killed", 2*time.Second, func() bool { return !alive(pid) })
	if logs := strings.Join(s.Logs("stubborn", 50), "\n"); !strings.Contains(logs, "强制结束") {
		t.Fatalf("logs: %s", logs)
	}
}

func TestSupervisorCrashBackoffAndCircuit(t *testing.T) {
	s := newTestSupervisor(t)
	s.Backoff, s.CrashLimit, s.CrashWindow = []time.Duration{10 * time.Millisecond}, 3, 10*time.Second
	var mu sync.Mutex
	seen := []string{}
	s.OnChange = func(_ string, st ProcStatus, _ string) {
		mu.Lock()
		seen = append(seen, st.State)
		mu.Unlock()
	}
	// StartWait reports the first failure and does not restart (upgrade rollback).
	spec := ProcSpec{ID: "crashy", Exec: testExe(t), Args: helperArgs("crash"), HealthPath: "/healthz", ReadyTimeout: 5 * time.Second}
	if err := s.StartWait(context.Background(), spec); err == nil || !strings.Contains(err.Error(), "就绪前退出") {
		t.Fatalf("StartWait = %v", err)
	}
	if st := s.Status("crashy"); st.State != ProcStopped {
		t.Fatalf("after failed StartWait: %+v", st)
	}
	// Start supervises: backoff restarts, then the circuit opens.
	if err := s.Start(spec); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "circuit open", 10*time.Second, func() bool { return s.Status("crashy").State == ProcCrashed })
	st := s.Status("crashy")
	if st.Crashes != 3 || st.Restarts != 2 || !strings.Contains(st.LastError, "连续崩溃 3 次") {
		t.Fatalf("crashed status = %+v", st)
	}
	waitFor(t, "change callbacks", 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(strings.Join(seen, ","), ProcCrashed) && strings.Contains(strings.Join(seen, ","), ProcBackoff)
	})
	if logs := strings.Join(s.Logs("crashy", 100), "\n"); !strings.Contains(logs, "[stderr] boom") {
		t.Fatalf("logs: %s", logs)
	}
}

func TestSupervisorReadyLine(t *testing.T) {
	s := newTestSupervisor(t)
	spec := ProcSpec{ID: "ready", Exec: testExe(t), Args: helperArgs("ready-line"), HealthPath: "/healthz"}
	if err := s.StartWait(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if code, out := whoami(t, s, "ready"); code != 200 || out["path"] != "/whoami" {
		t.Fatalf("whoami %d %v", code, out)
	}
}

func TestRollingLogRotates(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.log")
	l := newRollingLog(p, 200)
	for i := 0; i < 20; i++ {
		l.line("stdout", fmt.Sprintf("line %02d", i))
	}
	l.close()
	fi, err := os.Stat(p)
	if err != nil || fi.Size() > 200 {
		t.Fatalf("log size %v %v", fi, err)
	}
	if _, err := os.Stat(p + ".1"); err != nil {
		t.Fatal("no rotated file")
	}
	tail := l.tail(2)
	if len(tail) != 2 || !strings.HasSuffix(tail[1], "line 19") {
		t.Fatalf("tail = %v", tail)
	}
}

// ---------------------------------------------------------------- packages

type pkgFile struct {
	name string
	body string
	mode int64
	typ  byte
	link string
	size int64
}

func tarGzFiles(t *testing.T, files []pkgFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		h := &tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.body)), Typeflag: f.typ, Linkname: f.link}
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if h.Typeflag != tar.TypeReg {
			h.Size = 0
		}
		if f.size > 0 {
			h.Size = f.size
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg && f.size == 0 {
			_, _ = tw.Write([]byte(f.body))
		}
	}
	if err := tw.Close(); err != nil && !strings.Contains(err.Error(), "missed writing") {
		t.Fatal(err)
	}
	_ = gz.Close()
	return buf.Bytes()
}

func zipFiles(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()
	return buf.Bytes()
}

func writeTemp(t *testing.T, data []byte) string {
	p := filepath.Join(t.TempDir(), "pkg")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExtractArchiveRejectsUnsafeEntries(t *testing.T) {
	cases := map[string][]byte{
		"zip slip":      zipFiles(t, map[string]string{"../evil.sh": "x"}),
		"zip absolute":  zipFiles(t, map[string]string{"/etc/evil": "x"}),
		"tar slip":      tarGzFiles(t, []pkgFile{{name: "a/../../evil", body: "x"}}),
		"tar symlink":   tarGzFiles(t, []pkgFile{{name: "link", typ: tar.TypeSymlink, link: "/etc/passwd"}}),
		"tar hardlink":  tarGzFiles(t, []pkgFile{{name: "hl", typ: tar.TypeLink, link: "x"}}),
		"tar oversized": tarGzFiles(t, []pkgFile{{name: "big", size: maxToolBinary + 1}}),
		"not archive":   []byte("plain text"),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "out")
			err := extractArchive(writeTemp(t, data), dest)
			if err == nil {
				t.Fatal("accepted")
			}
			if _, statErr := os.Stat(filepath.Join(filepath.Dir(dest), "evil.sh")); statErr == nil {
				t.Fatal("wrote outside the destination")
			}
		})
	}
	// A clean package with one wrapping directory.
	dest := filepath.Join(t.TempDir(), "ok")
	data := tarGzFiles(t, []pkgFile{{name: "shelf-1.0/workbench-connector.json", body: "{}"}, {name: "shelf-1.0/bin/linux_amd64/shelf", body: "#!", mode: 0o755}})
	if err := extractArchive(writeTemp(t, data), dest); err != nil {
		t.Fatal(err)
	}
	root, name, err := packageRoot(dest)
	if err != nil || filepath.Base(root) != "shelf-1.0" || name != "workbench-connector.json" {
		t.Fatalf("root %s %s %v", root, name, err)
	}
	if rel, err := findPackageBin(root, "shelf", "linux", "amd64"); err != nil || rel != "bin/linux_amd64/shelf" {
		t.Fatalf("bin %s %v", rel, err)
	}
	if _, err := findPackageBin(root, "shelf", "darwin", "arm64"); err == nil {
		t.Fatal("found a binary for another platform")
	}
}

func TestManagedRuntimeValidation(t *testing.T) {
	base := `{"id":"x1","name":"X","version":"1.0.0","ui":{"entry":"index.js"},"contributes":{"page":{"title":"X"}},"permissions":[],"host_permissions":[],"runtime":%s}`
	for _, bad := range []string{
		`{"protocol":"v0","bin":"x"}`,
		`{"protocol":"workbench-managed-v1","bin":"../x"}`,
		`{"protocol":"workbench-managed-v1","bin":"x","transports":["pipe"]}`,
		`{"protocol":"workbench-managed-v1","bin":"x","transports":["tcp"],"preferred_transport":"unix"}`,
		`{"protocol":"workbench-managed-v1","bin":"x","graceful_timeout_sec":999}`,
	} {
		if _, err := ParseManifest([]byte(fmt.Sprintf(base, bad))); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	mf, err := ParseManifest([]byte(fmt.Sprintf(base, `{"protocol":"workbench-managed-v1","bin":"x","transports":["unix","tcp"]}`)))
	if err != nil {
		t.Fatal(err)
	}
	if rt := mf.Runtime; rt.PreferredTransport != "unix" || rt.GracefulTimeoutSec != 10 || rt.ReadyTimeoutSec != 20 {
		t.Fatalf("defaults %+v", rt)
	}
}

// shelfPackage builds a managed package whose bin is a script running the helper process.
func shelfPackage(t *testing.T, version, mode string, perms []string) []byte {
	t.Helper()
	mf := map[string]any{
		"manifest_version": 2, "id": "task-shelf", "name": "书签架", "version": version, "health_path": "/healthz", "api_prefix": "/api",
		"ui":          map[string]any{"entry": "index.js", "base_path": "/dashbord-ui"},
		"contributes": map[string]any{"page": map[string]any{"title": "书签"}},
		"permissions": perms, "host_permissions": []string{},
		"runtime": map[string]any{
			"protocol": ManagedProtocol, "repo": "acme/task-shelf", "asset": "task-shelf_{version}_{os}_{arch}.tar.gz", "bin": "task-shelf",
			"args": helperArgs(mode, version), "transports": []string{"unix", "tcp"}, "preferred_transport": "unix", "graceful_timeout_sec": 2, "ready_timeout_sec": 5,
		},
	}
	raw, _ := json.Marshal(mf)
	script := "#!/bin/sh\nexec " + testExe(t) + " \"$@\"\n"
	return tarGzFiles(t, []pkgFile{
		{name: "workbench-connector.json", body: string(raw)},
		{name: "bin/" + runtime.GOOS + "_" + runtime.GOARCH + "/task-shelf", body: script, mode: 0o755},
	})
}

// shortDir 为测试 t（*testing.T）创建足够短的 Unix 套接字目录并登记清理。
// 返回真实绝对路径，解析目录或创建失败时终止测试。
func shortDir(t *testing.T) string {
	t.Helper()
	// macOS 的 /tmp 是符号链接，子进程的 Getwd 返回真实路径。
	// 创建目录前先解析根路径，使进程工作目录和传入的环境变量可以直接比较。
	root, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(root, "wb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func newManagedModule(t *testing.T) (*Module, http.Handler, *testStore) {
	m, h, st := newTestModule(t)
	dir := shortDir(t)
	m.ToolsDir = filepath.Join(dir, "tools")
	m.DataDir = dir
	t.Cleanup(func() { _ = m.Close() })
	return m, h, st
}

func upload(t *testing.T, h http.Handler, data []byte, query string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "task-shelf.tar.gz")
	_, _ = fw.Write(data)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/connectors/managed/stage-archive"+query, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	out := map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func installStaged(t *testing.T, h http.Handler, token string, perms []string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	return call(t, h, http.MethodPost, "/api/connectors/managed/install", map[string]any{"token": token, "granted_perms": perms})
}

func managedProc(t *testing.T, h http.Handler, id string) map[string]any {
	t.Helper()
	_, out := call(t, h, http.MethodGet, "/api/connectors/dynamic/"+id+"/managed", nil)
	mv, _ := out["managed"].(map[string]any)
	p, _ := mv["process"].(map[string]any)
	if p == nil {
		t.Fatalf("no process: %v", out)
	}
	return p
}

func TestManagedArchiveInstallProxyUpgradeRollbackAndUninstall(t *testing.T) {
	m, h, st := newManagedModule(t)

	// Preview from the uploaded archive: nothing installed or started yet.
	rec, pv := upload(t, h, shelfPackage(t, "1.0.0", "serve", []string{"notify", "ai:invoke"}), "")
	if rec.Code != 200 {
		t.Fatalf("stage: %d %s", rec.Code, rec.Body.String())
	}
	if pv["suggested_id"] != "task-shelf" || pv["id_conflict"] != nil || pv["source"] != InstallSourceLocalArchive || pv["transport"] != "unix" {
		t.Fatalf("preview %v", pv)
	}
	if _, err := os.Stat(filepath.Join(m.ToolsDir, "task-shelf")); err == nil {
		t.Fatal("preview installed files")
	}
	rec, out := installStaged(t, h, pv["token"].(string), []string{"notify"})
	if rec.Code != 200 {
		t.Fatalf("install: %d %s", rec.Code, rec.Body.String())
	}
	v := out["connector"].(map[string]any)
	if v["runtime_mode"] != "managed" || v["local_state"] != StateEnabled || v["scope"] != ConnectorScopePerDevice {
		t.Fatalf("view %v", v)
	}
	if got := toStrings(v["granted_perms"]); len(got) != 1 || got[0] != "notify" {
		t.Fatalf("grants %v", got)
	}
	if p := managedProc(t, h, "task-shelf"); p["state"] != ProcRunning || p["transport"] != "unix" {
		t.Fatalf("process %v", p)
	}
	// The token is reused once: the preview is gone.
	if rec, _ := installStaged(t, h, pv["token"].(string), nil); rec.Code != http.StatusGone {
		t.Fatalf("token reuse: %d", rec.Code)
	}

	// Same-origin proxy: browser credentials stripped, the runtime token injected server-side.
	rec, body := call(t, h, http.MethodGet, "/api/x/task-shelf/items?q=1", nil, "Authorization", "Bearer browser", "Cookie", "s=1")
	if rec.Code != 200 || body["path"] != "/api/items" || body["version"] != "1.0.0" {
		t.Fatalf("proxy %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = call(t, h, http.MethodGet, "/connectors-ui/task-shelf/"+fmt.Sprint(v["ui_nonce"])+"/index.js", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "activate") {
		t.Fatalf("asset %d %s", rec.Code, rec.Body.String())
	}
	m.checkAll(false)
	if s := m.statusOf("task-shelf"); s.State != "ok" || s.Version != "1.0.0" {
		t.Fatalf("health %+v", s)
	}

	// Sync: the registration carries the managed metadata, never sockets, tokens or PIDs.
	recs, err := NewSyncAdapter(st.SQLStore, st.kst.SyncTables).ExportAll(context.Background(), syncer.ExportOpts{})
	if err != nil || len(recs) != 1 {
		t.Fatalf("export %v %v", recs, err)
	}
	payload := string(recs[0].Payload)
	if !strings.Contains(payload, `"managed":{"repo":"acme/task-shelf","source":"local_archive","version":"1.0.0"}`) &&
		!strings.Contains(payload, `"managed":{"source":"local_archive","repo":"acme/task-shelf","version":"1.0.0"}`) {
		t.Fatalf("payload %s", payload)
	}
	for _, leak := range []string{".sock", "managed.invalid", "pid", m.ToolsDir} {
		if strings.Contains(payload, leak) {
			t.Fatalf("payload leaks %q: %s", leak, payload)
		}
	}

	// Stop / start.
	call(t, h, http.MethodPost, "/api/connectors/dynamic/task-shelf/managed", map[string]any{"action": "stop"})
	if p := managedProc(t, h, "task-shelf"); p["state"] != ProcStopped {
		t.Fatalf("after stop %v", p)
	}
	if rec, _ := call(t, h, http.MethodGet, "/api/x/task-shelf/items", nil); rec.Code != http.StatusBadGateway {
		t.Fatalf("proxy while stopped: %d", rec.Code)
	}
	m.checkAll(false) // reconcile must not restart a connector the user stopped
	if p := managedProc(t, h, "task-shelf"); p["state"] != ProcStopped {
		t.Fatalf("reconcile restarted it: %v", p)
	}
	if rec, _ := call(t, h, http.MethodPost, "/api/connectors/dynamic/task-shelf/managed", map[string]any{"action": "start"}); rec.Code != 200 {
		t.Fatalf("start %d %s", rec.Code, rec.Body.String())
	}
	pid1 := int(managedProc(t, h, "task-shelf")["pid"].(float64))

	// A broken upgrade rolls back to the running version.
	_, pv2 := upload(t, h, shelfPackage(t, "2.0.0", "crash", []string{"notify"}), "")
	if pv2["existing_id"] != "task-shelf" || pv2["current_version"] != "1.0.0" || pv2["id_conflict"] != nil {
		t.Fatalf("upgrade preview %v", pv2)
	}
	rec, out = installStaged(t, h, pv2["token"].(string), nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(out["error"]), "已自动回滚到 1.0.0") {
		t.Fatalf("bad upgrade: %d %v", rec.Code, out)
	}
	if _, err := os.Stat(filepath.Join(m.ToolsDir, "task-shelf", "2.0.0")); err == nil {
		t.Fatal("failed version kept on disk")
	}
	if _, body := call(t, h, http.MethodGet, "/api/x/task-shelf/items", nil); body["version"] != "1.0.0" {
		t.Fatalf("after rollback %v", body)
	}
	if pidNow := int(managedProc(t, h, "task-shelf")["pid"].(float64)); !alive(pidNow) || pidNow == pid1 {
		t.Fatalf("after rollback: pid %d (was %d)", pidNow, pid1)
	}

	// A good upgrade switches versions and keeps the previous one for rollback.
	_, pv3 := upload(t, h, shelfPackage(t, "2.1.0", "serve", []string{"notify", "ai:invoke"}), "")
	rec, out = installStaged(t, h, pv3["token"].(string), nil)
	if rec.Code != 200 {
		t.Fatalf("upgrade %d %s", rec.Code, rec.Body.String())
	}
	mv := out["connector"].(map[string]any)["managed"].(map[string]any)
	if mv["local_version"] != "2.1.0" || mv["previous_version"] != "1.0.0" || mv["installed_version"] != "2.1.0" {
		t.Fatalf("managed view %v", mv)
	}
	if got := toStrings(out["connector"].(map[string]any)["pending_perms"]); len(got) != 1 || got[0] != "ai:invoke" {
		t.Fatalf("pending perms after upgrade %v", got)
	}
	if _, body := call(t, h, http.MethodGet, "/api/x/task-shelf/items", nil); body["version"] != "2.1.0" {
		t.Fatalf("after upgrade %v", body)
	}
	pid := int(managedProc(t, h, "task-shelf")["pid"].(float64))
	dataDir := m.supervisor().DataDir("task-shelf")
	if _, err := os.Stat(dataDir); err != nil {
		t.Fatal(err)
	}

	// Disabling on this device stops the process; enabling starts it again.
	call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/local", map[string]any{"enabled": false})
	waitFor(t, "stopped on disable", 5*time.Second, func() bool { return !alive(pid) })
	if rec, _ := call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/local", map[string]any{"override_base_url": "http://127.0.0.1:1"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("override accepted: %d", rec.Code)
	}
	call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/local", map[string]any{"enabled": true})
	waitFor(t, "running on enable", 5*time.Second, func() bool { return m.supervisor().Status("task-shelf").State == ProcRunning })
	pid = m.supervisor().Status("task-shelf").PID

	// Uninstall: process stopped, versions removed, data purged on request.
	if rec, _ := call(t, h, http.MethodDelete, "/api/connectors/dynamic/task-shelf?purge_data=1", nil); rec.Code != 200 {
		t.Fatalf("delete %d", rec.Code)
	}
	waitFor(t, "stopped on delete", 5*time.Second, func() bool { return !alive(pid) })
	for _, p := range []string{filepath.Join(m.ToolsDir, "task-shelf"), dataDir} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s left behind", p)
		}
	}
}

func TestManagedCloseLeavesNoProcess(t *testing.T) {
	m, h, _ := newManagedModule(t)
	_, pv := upload(t, h, shelfPackage(t, "1.0.0", "serve", nil), "")
	if rec, _ := installStaged(t, h, pv["token"].(string), nil); rec.Code != 200 {
		t.Fatalf("install %d", rec.Code)
	}
	pid := m.supervisor().Status("task-shelf").PID
	if !alive(pid) {
		t.Fatal("not running")
	}
	_ = m.Close()
	waitFor(t, "no orphan after Close", 5*time.Second, func() bool { return !alive(pid) })
}

func TestManagedRestartsOnModuleStart(t *testing.T) {
	m, h, st := newManagedModule(t)
	_, pv := upload(t, h, shelfPackage(t, "1.0.0", "serve", nil), "")
	if rec, _ := installStaged(t, h, pv["token"].(string), nil); rec.Code != 200 {
		t.Fatalf("install %d", rec.Code)
	}
	_ = m.Close()
	// A new main process (same database and directories) starts the enabled managed connector.
	m2 := New(StoreWith(st.SQLStore, st.pluginExists), nil)
	m2.ToolsDir, m2.DataDir = m.ToolsDir, m.DataDir
	m2.Start()
	t.Cleanup(func() { _ = m2.Close() })
	waitFor(t, "started by Start", 10*time.Second, func() bool { return m2.supervisor().Status("task-shelf").State == ProcRunning })
	// Without the install capability nothing runs.
	m3 := New(StoreWith(st.SQLStore, st.pluginExists), nil)
	m3.ToolsDir, m3.DataDir = m.ToolsDir, t.TempDir()
	m3.InstallAllowed = func() bool { return false }
	m3.startManaged(func() []entry { l, _ := m3.loadAll(); return l }())
	if m3.supervisor().Known("task-shelf") {
		t.Fatal("started without CapLocalInstall")
	}
}

func TestManagedGitHubInstall(t *testing.T) {
	m, h, _ := newManagedModule(t)
	pkg := shelfPackage(t, "1.2.0", "serve", []string{"notify"})
	// The release carries the offline manifest and the platform package with a GitHub digest.
	var manifest []byte
	{
		dir := filepath.Join(t.TempDir(), "x")
		if err := extractArchive(writeTemp(t, pkg), dir); err != nil {
			t.Fatal(err)
		}
		manifest, _ = os.ReadFile(filepath.Join(dir, "workbench-connector.json"))
	}
	sum := sha256.Sum256(pkg)
	asset := "task-shelf_1.2.0_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
	rel := &plugins.Release{Tag: "v1.2.0", Assets: []plugins.ReleaseAsset{
		{Name: "workbench-connector.json", URL: "u:manifest", Size: int64(len(manifest))},
		{Name: asset, URL: "u:pkg", Size: int64(len(pkg)), Digest: "sha256:" + hex.EncodeToString(sum[:])},
	}}
	fr := &fakeReleases{rel: rel, files: map[string][]byte{"u:manifest": manifest, "u:pkg": pkg}}
	m.Releases = fr
	rec, pv := call(t, h, http.MethodPost, "/api/connectors/managed/stage-github", map[string]any{"repo": "https://github.com/acme/task-shelf"})
	if rec.Code != 200 || pv["asset"] != asset || pv["sha256_source"] != "GitHub 附件摘要" || pv["repo"] != "acme/task-shelf" {
		t.Fatalf("stage %d %v", rec.Code, pv)
	}
	rec, out := installStaged(t, h, pv["token"].(string), []string{"notify"})
	if rec.Code != 200 {
		t.Fatalf("install %d %s", rec.Code, rec.Body.String())
	}
	mv := out["connector"].(map[string]any)["managed"].(map[string]any)
	if mv["source"] != InstallSourceGitHub || mv["repo"] != "acme/task-shelf" || mv["local_version"] != "1.2.0" {
		t.Fatalf("managed %v", mv)
	}
	if _, body := call(t, h, http.MethodGet, "/api/x/task-shelf/ping", nil); body["version"] != "1.2.0" {
		t.Fatalf("proxy %v", body)
	}
	// A tampered package is refused.
	fr.files["u:pkg"] = append([]byte{}, pkg[:len(pkg)-1]...)
	_, pv = call(t, h, http.MethodPost, "/api/connectors/managed/stage-github", map[string]any{"repo": "acme/task-shelf"})
	rec, out = installStaged(t, h, pv["token"].(string), nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(out["error"]), "sha256 校验失败") {
		t.Fatalf("tampered: %d %v", rec.Code, out)
	}
	// No digest at all: refused at preview.
	rel.Assets[1].Digest = ""
	if rec, _ := call(t, h, http.MethodPost, "/api/connectors/managed/stage-github", map[string]any{"repo": "acme/task-shelf"}); rec.Code != http.StatusBadGateway {
		t.Fatalf("no digest: %d", rec.Code)
	}
}

func TestManagedSyncedRegistrationIsPendingUntilInstalled(t *testing.T) {
	_, h, st := newManagedModule(t)
	c := DynamicConnector{ID: "task-shelf", Name: "书签架", ExpectedManifestID: "task-shelf", RuntimeMode: RuntimeModeManaged,
		InstallSource: InstallSourceGitHub, SourceRepo: "acme/task-shelf", InstalledVersion: "1.2.0"}
	if err := st.SyncUpsertDynamicConnector(c, true); err != nil {
		t.Fatal(err)
	}
	_, out := call(t, h, http.MethodGet, "/api/connectors/dynamic", nil)
	v := out["connectors"].([]any)[0].(map[string]any)
	mv := v["managed"].(map[string]any)
	if v["local_state"] != StatePendingLocal || mv["installed"] != false || mv["repo"] != "acme/task-shelf" || mv["installed_version"] != "1.2.0" {
		t.Fatalf("pending view %v", v)
	}
	if rec, _ := call(t, h, http.MethodPost, "/api/connectors/dynamic/task-shelf/trust", map[string]any{"confirm": true}); rec.Code != http.StatusConflict {
		t.Fatalf("trust without install: %d", rec.Code)
	}
	// External registrations keep their old payload shape (no managed key, same hash).
	ext := connPayloadOf(DynamicConnector{ID: "nas", BaseURL: "https://nas.example"}, false)
	raw, _ := json.Marshal(ext)
	if strings.Contains(string(raw), "managed") {
		t.Fatalf("external payload changed: %s", raw)
	}
}

func TestManagedRoutesNeedInstallCapability(t *testing.T) {
	m, h, _ := newManagedModule(t)
	m.InstallAllowed = func() bool { return false }
	rec, _ := upload(t, h, []byte("x"), "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("stage without capability: %d", rec.Code)
	}
	if rec, _ := call(t, h, http.MethodPost, "/api/connectors/managed/stage-github", map[string]any{"repo": "a/b"}); rec.Code != http.StatusForbidden {
		t.Fatalf("github stage without capability: %d", rec.Code)
	}
}
