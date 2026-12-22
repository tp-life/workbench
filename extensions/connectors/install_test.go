package connectors

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tp-life/workbench/connector"
	"github.com/tp-life/workbench/extensions/plugins"
)

// installRunner fakes docker / brew / systemctl.
type installRunner struct {
	mu        sync.Mutex
	calls     []string
	have      map[string]bool   // binaries on PATH
	inspect   string            // docker inspect label output; "" = no such container
	failRun   map[string]string // command prefix → error
	streamOut string
}

func (f *installRunner) record(c Cmd) string {
	line := c.Name + " " + strings.Join(c.Args, " ")
	f.mu.Lock()
	f.calls = append(f.calls, line)
	f.mu.Unlock()
	return line
}

func (f *installRunner) fail(line string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for p, msg := range f.failRun {
		if strings.HasPrefix(line, p) {
			return errors.New(msg)
		}
	}
	return nil
}

func (f *installRunner) Run(_ context.Context, c Cmd) ([]byte, error) {
	line := f.record(c)
	if err := f.fail(line); err != nil {
		return nil, err
	}
	if len(c.Args) > 0 && c.Args[0] == "inspect" {
		if f.inspect == "" {
			return nil, errors.New("no such container")
		}
		return []byte(f.inspect + "\n"), nil
	}
	if c.Name == "loginctl" {
		return []byte("yes\n"), nil
	}
	return nil, nil
}

type errReader struct {
	io.Reader
	err error
}

func (e errReader) Read(p []byte) (int, error) {
	n, err := e.Reader.Read(p)
	if err == io.EOF && e.err != nil {
		return n, e.err
	}
	return n, err
}

func (f *installRunner) Stream(_ context.Context, c Cmd) (io.ReadCloser, error) {
	line := f.record(c)
	return io.NopCloser(errReader{strings.NewReader(f.streamOut + "\n"), f.fail(line)}), nil
}

func (f *installRunner) LookPath(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.have[name]
}

func (f *installRunner) joined() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, "\n")
}

// fakeReleases serves one release from memory.
type fakeReleases struct {
	rel   *plugins.Release
	files map[string][]byte // asset URL → body
}

func (f *fakeReleases) GitHubRelease(_ context.Context, repo, tag string) (*plugins.Release, error) {
	if f.rel == nil {
		return nil, errors.New("no release")
	}
	return f.rel, nil
}

func (f *fakeReleases) GitHubAsset(_ context.Context, u string, limit int64) ([]byte, error) {
	b, ok := f.files[u]
	if !ok {
		return nil, errors.New("404")
	}
	return b, nil
}

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

// registerPending adds a registration that arrived through sync (pending on this device).
func registerPending(t *testing.T, st *testStore, methods []map[string]any) {
	t.Helper()
	hints, _ := json.Marshal(map[string]any{"install": map[string]any{"methods": methods}})
	if err := st.SyncUpsertDynamicConnector(DynamicConnector{
		ID: "my-tool", Name: "My Tool", Scope: ConnectorScopePerDevice, ExpectedManifestID: "my-tool",
		BaseURL: "http://127.0.0.1:9090", AuthType: "none", InstallHints: hints,
	}, false); err != nil {
		t.Fatal(err)
	}
}

func waitJob(t *testing.T, h http.Handler) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, out := call(t, h, http.MethodGet, "/api/connectors/dynamic/my-tool/install", nil)
		if j, ok := out["job"].(map[string]any); ok && j["done"] == true {
			return j
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("install job did not finish")
	return nil
}

func boundRef(t *testing.T, st *testStore) *connector.ServiceRef {
	t.Helper()
	l, err := st.GetDynamicConnectorLocal("my-tool")
	if err != nil {
		return nil
	}
	return serviceRefOf(l)
}

func TestInstallDocker(t *testing.T) {
	m, h, st := newTestModule(t)
	registerPending(t, st, []map[string]any{{"kind": "docker", "image": "ghcr.io/o/tool:1.2.0", "ports": []string{"127.0.0.1:9090:9090"}}})
	run := &installRunner{have: map[string]bool{"docker": true}}
	m.Gen = &ServiceGen{Runner: run, GOOS: "linux", Home: t.TempDir(), Euid: 1000, Uid: 1000}

	_, out := call(t, h, http.MethodGet, "/api/connectors/dynamic/my-tool/install", nil)
	methods := out["methods"].([]any)
	o := methods[0].(map[string]any)
	if o["supported"] != true || !strings.Contains(strings.Join(toStrings(o["steps"]), "\n"), "docker run -d --name dashbord-connector-my-tool --restart unless-stopped --label dashbord.connector=my-tool -p 127.0.0.1:9090:9090 ghcr.io/o/tool:1.2.0") {
		t.Fatalf("preview: %v", o)
	}

	if rec, _ := call(t, h, http.MethodPost, "/api/connectors/dynamic/my-tool/install", map[string]any{"index": 0}); rec.Code != http.StatusAccepted {
		t.Fatalf("install: %d %s", rec.Code, rec.Body.String())
	}
	j := waitJob(t, h)
	if j["error"] != "" {
		t.Fatalf("job: %v", j)
	}
	calls := run.joined()
	if !strings.Contains(calls, "docker pull ghcr.io/o/tool:1.2.0") || !strings.Contains(calls, "docker run -d --name dashbord-connector-my-tool") {
		t.Fatalf("calls: %s", calls)
	}
	ref := boundRef(t, st)
	if ref == nil || ref.Kind != "docker" || ref.Ref != "dashbord-connector-my-tool" {
		t.Fatalf("bound: %+v", ref)
	}
	// Installing never trusts: the connector is still pending on this device.
	_, v := call(t, h, http.MethodGet, "/api/connectors/dynamic", nil)
	if s := v["connectors"].([]any)[0].(map[string]any)["local_state"]; s != StatePendingLocal {
		t.Fatalf("state after install: %v", s)
	}

	// A container Dashbord did not create is never touched.
	run.inspect = "<no value>"
	call(t, h, http.MethodPost, "/api/connectors/dynamic/my-tool/install", map[string]any{"index": 0})
	if j := waitJob(t, h); !strings.Contains(j["error"].(string), "不是 Dashbord 创建的") {
		t.Fatalf("foreign container: %v", j)
	}
	// Ours is reused (data inside), started, not re-created.
	run.inspect, run.calls = "my-tool", nil
	call(t, h, http.MethodPost, "/api/connectors/dynamic/my-tool/install", map[string]any{"index": 0})
	if j := waitJob(t, h); j["error"] != "" || strings.Contains(run.joined(), "docker run") || !strings.Contains(run.joined(), "docker start dashbord-connector-my-tool") {
		t.Fatalf("reuse: %v %s", j, run.joined())
	}
}

func toStrings(v any) []string {
	out := []string{}
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestInstallBrewWithoutService(t *testing.T) {
	m, h, st := newTestModule(t)
	registerPending(t, st, []map[string]any{{"kind": "brew", "formula": "o/tap/my-tool"}})
	run := &installRunner{have: map[string]bool{"brew": true}, failRun: map[string]string{"brew services info": "Error: has not implemented #service"}}
	m.Gen = &ServiceGen{Runner: run, GOOS: "darwin", Home: t.TempDir(), Euid: 501, Uid: 501}
	call(t, h, http.MethodPost, "/api/connectors/dynamic/my-tool/install", map[string]any{"index": 0})
	j := waitJob(t, h)
	if j["error"] != "" || !strings.Contains(j["message"].(string), "没有提供 brew 服务") || boundRef(t, st) != nil {
		t.Fatalf("brew without service: %v", j)
	}
	if !strings.Contains(run.joined(), "brew install o/tap/my-tool") {
		t.Fatal(run.joined())
	}
	// With a service: started and bound.
	run.failRun = nil
	call(t, h, http.MethodPost, "/api/connectors/dynamic/my-tool/install", map[string]any{"index": 0})
	if j := waitJob(t, h); j["error"] != "" || !strings.Contains(run.joined(), "brew services start my-tool") {
		t.Fatalf("brew service: %v", j)
	}
	if ref := boundRef(t, st); ref == nil || ref.Kind != "brew" || ref.Ref != "my-tool" {
		t.Fatalf("brew bound: %+v", ref)
	}
}

func TestInstallGitHubRelease(t *testing.T) {
	m, h, st := newTestModule(t)
	registerPending(t, st, []map[string]any{{"kind": "github_release", "repo": "o/my-tool", "asset": "my-tool_{version}_{os}_{arch}.tar.gz", "args": []string{"serve", "--addr", "127.0.0.1:9090"}}})
	home := t.TempDir()
	run := &installRunner{have: map[string]bool{}}
	m.Gen = &ServiceGen{Runner: run, GOOS: "linux", Home: home, Euid: 1000, Uid: 1000}
	m.GOARCH = "arm64"
	m.ToolsDir = filepath.Join(home, ".dashbord", "tools")
	var controlled []string
	m.Control = func(_ context.Context, ref connector.ServiceRef, action string) (connector.ServiceRuntime, error) {
		controlled = append(controlled, action+" "+ref.Ref)
		return connector.ServiceRuntime{ServiceRef: ref, State: connector.RuntimeRunning}, nil
	}
	archive := tarGz(t, map[string]string{"my-tool_1.4.0_linux_arm64/my-tool": "#!/bin/sh\necho hi\n", "my-tool_1.4.0_linux_arm64/README.md": "x"})
	sum := sha256.Sum256(archive)
	good := hex.EncodeToString(sum[:])
	rels := &fakeReleases{
		rel: &plugins.Release{Tag: "v1.4.0", Assets: []plugins.ReleaseAsset{
			{Name: "my-tool_1.4.0_linux_amd64.tar.gz", URL: "u/amd64", Size: 10},
			{Name: "my-tool_1.4.0_linux_arm64.tar.gz", URL: "u/arm64", Size: int64(len(archive))},
			{Name: "checksums.txt", URL: "u/sums", Size: 200},
		}},
		files: map[string][]byte{"u/arm64": archive, "u/sums": []byte(strings.Repeat("0", 64) + "  my-tool_1.4.0_linux_amd64.tar.gz\n" + good + "  my-tool_1.4.0_linux_arm64.tar.gz\n")},
	}

	// Without GitHub access the method is not offered.
	_, out := call(t, h, http.MethodGet, "/api/connectors/dynamic/my-tool/install", nil)
	if o := out["methods"].([]any)[0].(map[string]any); o["supported"] != false {
		t.Fatalf("no releases: %v", o)
	}
	m.Releases = rels

	call(t, h, http.MethodPost, "/api/connectors/dynamic/my-tool/install", map[string]any{"index": 0, "autostart": true})
	j := waitJob(t, h)
	if j["error"] != "" {
		t.Fatalf("job: %v", j)
	}
	exe := filepath.Join(home, ".dashbord", "tools", "my-tool", "my-tool")
	if b, err := os.ReadFile(exe); err != nil || !strings.Contains(string(b), "echo hi") {
		t.Fatalf("binary: %v %q", err, b)
	}
	unit, err := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", "dashbord-connector-my-tool.service"))
	if err != nil || !strings.Contains(string(unit), exe+`" "serve" "--addr" "127.0.0.1:9090"`) {
		t.Fatalf("unit: %v\n%s", err, unit)
	}
	if ref := boundRef(t, st); ref == nil || ref.Kind != "systemd" || ref.Ref != "dashbord-connector-my-tool.service" {
		t.Fatalf("bound: %+v", ref)
	}
	if strings.Join(controlled, ",") != "start dashbord-connector-my-tool.service" {
		t.Fatalf("controlled: %v", controlled)
	}
	l, _ := st.GetDynamicConnectorLocal("my-tool")
	if spec := specOf(l); spec == nil || !spec.Autostart {
		t.Fatalf("spec: %+v", spec)
	}

	// A wrong digest is refused and nothing is replaced.
	rels.files["u/sums"] = []byte(strings.Repeat("a", 64) + "  my-tool_1.4.0_linux_arm64.tar.gz\n")
	_ = os.WriteFile(exe, []byte("old"), 0o755)
	call(t, h, http.MethodPost, "/api/connectors/dynamic/my-tool/install", map[string]any{"index": 0})
	if j := waitJob(t, h); !strings.Contains(j["error"].(string), "sha256 校验失败") {
		t.Fatalf("bad digest: %v", j)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatal("binary replaced despite a bad digest")
	}
	// No published digest at all: refused.
	rels.rel.Assets = rels.rel.Assets[:2]
	call(t, h, http.MethodPost, "/api/connectors/dynamic/my-tool/install", map[string]any{"index": 0})
	if j := waitJob(t, h); !strings.Contains(j["error"].(string), "没有提供") {
		t.Fatalf("no digest: %v", j)
	}
	// The GitHub asset digest is used when present.
	rels.rel.Assets[1].Digest = "sha256:" + good
	call(t, h, http.MethodPost, "/api/connectors/dynamic/my-tool/install", map[string]any{"index": 0})
	if j := waitJob(t, h); j["error"] != "" {
		t.Fatalf("asset digest: %v", j)
	}
	// Bad index / bad tag.
	if rec, _ := call(t, h, http.MethodPost, "/api/connectors/dynamic/my-tool/install", map[string]any{"index": 3}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad index: %d", rec.Code)
	}
	if rec, _ := call(t, h, http.MethodPost, "/api/connectors/dynamic/my-tool/install", map[string]any{"index": 0, "tag": "v1; rm -rf /"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad tag: %d", rec.Code)
	}
}

func TestPickAssetAndChecksum(t *testing.T) {
	rel := &plugins.Release{Tag: "v2.0.0", Assets: []plugins.ReleaseAsset{
		{Name: "tool-2.0.0-x86_64-unknown-linux-gnu.tar.gz"},
		{Name: "tool-2.0.0-x86_64-unknown-linux-gnu.tar.gz.sha256"},
		{Name: "tool-2.0.0-aarch64-apple-darwin.zip"},
		{Name: "tool-2.0.0-x86_64-pc-windows-msvc.zip"},
		{Name: "tool_2.0.0_amd64.deb"},
	}}
	for _, c := range []struct{ os, arch, want string }{
		{"linux", "amd64", "tool-2.0.0-x86_64-unknown-linux-gnu.tar.gz"},
		{"darwin", "arm64", "tool-2.0.0-aarch64-apple-darwin.zip"},
		{"linux", "arm64", ""},
	} {
		a, err := pickAsset(rel, InstallMethod{Repo: "o/tool"}, c.os, c.arch)
		if a.Name != c.want || (c.want == "") != (err != nil) {
			t.Errorf("%s/%s: %q %v", c.os, c.arch, a.Name, err)
		}
	}
	h := strings.Repeat("b", 64)
	for body, want := range map[string]string{
		h + "  tool.tar.gz\n":   h,
		h + " *./tool.tar.gz\n": h,
		h + "\n":                h,
		h + "  other.tar.gz\n":  "",
	} {
		if got := findChecksum(body, "tool.tar.gz"); got != want {
			t.Errorf("%q → %q", body, got)
		}
	}
	if _, err := extractBinary("x.tar.xz", nil, "x"); err == nil {
		t.Error("tar.xz should be refused")
	}
}
