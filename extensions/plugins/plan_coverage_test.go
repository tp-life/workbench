package plugins

// Tests for plan requirements that the broader suites did not pin down on their own
// (see docs/plans/plugin-plan-coverage.json for the full requirement → test map).

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/events"

	"github.com/go-chi/chi/v5"
)

// §2.2: every reserved route name is refused as a plugin id.
func TestReservedPluginIDs(t *testing.T) {
	ReserveIDs("host-module")
	for _, id := range []string{"home", "plugins", "extensions", "settings", "connectors", "api", "host-module"} {
		if _, err := ParseManifest([]byte(`{"manifest_version":1,"id":"` + id + `","name":"x","version":"1.0.0","entry":"index.js"}`)); err == nil {
			t.Errorf("reserved id %q accepted", id)
		}
	}
	if _, err := ParseManifest([]byte(`{"manifest_version":1,"id":"my-tool","name":"x","version":"1.0.0","entry":"index.js"}`)); err != nil {
		t.Fatalf("ordinary id refused: %v", err)
	}
}

// §3.1: without a .zip release asset, the zipball of the tag (or the default branch) is used and
// the manifest is found inside GitHub's top-level "<owner>-<repo>-<sha>/" folder.
func TestGitHubZipballFallback(t *testing.T) {
	e := newEnv(t)
	tagged := makeZip(t, map[string]string{"o-r-abc123/manifest.json": manifestJSON("zbp", "1.1.0", nil, nil, nil), "o-r-abc123/index.js": "x"})
	branch := makeZip(t, map[string]string{"o-b-def456/dist/manifest.json": manifestJSON("zbb", "0.3.0", nil, nil, nil), "o-b-def456/dist/index.js": "x"})
	var hits []string
	var mu sync.Mutex
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/repos/o/r/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.1.0", "assets": []any{map[string]any{"name": "notes.txt", "url": "/x", "size": 1}}})
		case "/repos/o/r/zipball/v1.1.0":
			_, _ = w.Write(tagged)
		case "/repos/o/b":
			_ = json.NewEncoder(w).Encode(map[string]any{"default_branch": "trunk"})
		case "/repos/o/b/zipball/trunk":
			_, _ = w.Write(branch)
		default:
			w.WriteHeader(404) // o/b has no releases at all
		}
	}))
	defer gh.Close()
	e.m.GitHubBase = gh.URL
	e.m.GitHubTransport = http.DefaultTransport

	var pv Preview
	// A release without a .zip asset: its tag's zipball, still recorded as that release (update checks).
	if code := e.do("POST", "/api/plugins/preview/github", map[string]any{"source": "o/r"}, &pv); code != 200 || pv.Manifest.ID != "zbp" || pv.ReleaseTag != "v1.1.0" {
		t.Fatalf("tag zipball: %d %+v", code, pv)
	}
	pv = Preview{}
	// No releases: the default branch zipball, with no release tag.
	if code := e.do("POST", "/api/plugins/preview/github", map[string]any{"source": "o/b"}, &pv); code != 200 || pv.Manifest.ID != "zbb" || pv.ReleaseTag != "" {
		t.Fatalf("default-branch zipball (manifest under dist/): %d %+v", code, pv)
	}
	joined := strings.Join(hits, " ")
	if !strings.Contains(joined, "/repos/o/r/zipball/v1.1.0") || !strings.Contains(joined, "/repos/o/b/zipball/trunk") {
		t.Fatalf("expected zipball requests, got %v", hits)
	}
}

type fakeAI struct{ got ai.Request }

func (f *fakeAI) Stream(ctx context.Context, req ai.Request, onDelta func(string)) (ai.Result, error) {
	f.got = req
	onDelta("你好")
	return ai.Result{Model: "test-model"}, nil
}

// §5.2-6: ai/complete needs ai:invoke, forwards only messages/system/max_tokens, never keys.
func TestHostAIComplete(t *testing.T) {
	e := newEnv(t)
	f := &fakeAI{}
	e.m.AI = f
	e.install(makeZip(t, map[string]string{"manifest.json": manifestJSON("noai", "1.0.0", nil, nil, nil), "index.js": "x"}))
	e.install(makeZip(t, map[string]string{"manifest.json": manifestJSON("withai", "1.0.0", []string{"ai:invoke"}, nil, nil), "index.js": "x"}))
	if code := e.do("POST", "/api/plugin-host/v1/noai/ai/complete", map[string]any{"prompt": "hi"}, nil); code != 403 {
		t.Fatalf("without ai:invoke: %d", code)
	}
	var out struct{ Text, Model string }
	if code := e.do("POST", "/api/plugin-host/v1/withai/ai/complete", map[string]any{"system": "s", "prompt": "hi", "max_tokens": 99999}, &out); code != 200 || out.Text != "你好" || out.Model != "test-model" {
		t.Fatalf("complete: %d %+v", code, out)
	}
	if f.got.System != "s" || len(f.got.Messages) != 1 || f.got.Messages[0].Role != "user" || f.got.MaxTokens != 4096 {
		t.Fatalf("forwarded request: %+v", f.got)
	}
	if code := e.do("POST", "/api/plugin-host/v1/withai/ai/complete", map[string]any{"messages": []any{map[string]string{"role": "system", "content": "x"}}}, nil); code != 400 {
		t.Fatalf("system role in messages must be refused: %d", code)
	}
}

// §5.2-3: a task whose plugin stops reporting is cancelled by the reaper; a heartbeat keeps it.
func TestTaskHeartbeatReaper(t *testing.T) {
	e := newEnv(t)
	var mu sync.Mutex
	var ended []events.Task
	e.bus.Tap(func(ev events.Event) {
		if tk, ok := ev.Payload.(events.Task); ok && tk.Status == "cancelled" {
			mu.Lock()
			ended = append(ended, tk)
			mu.Unlock()
		}
	})
	e.install(makeZip(t, map[string]string{"manifest.json": manifestJSON("tasky", "1.0.0", []string{"tasks"}, nil, nil), "index.js": "x"}))
	var a, b struct{ ID string }
	e.do("POST", "/api/plugin-host/v1/tasky/tasks", map[string]any{"title": "一"}, &a)
	e.do("POST", "/api/plugin-host/v1/tasky/tasks", map[string]any{"title": "二"}, &b)
	e.m.reapTasks(time.Now().Add(taskHeartbeat / 2))
	if len(ended) != 0 {
		t.Fatalf("fresh tasks reaped: %+v", ended)
	}
	// Task b reports progress; a goes silent.
	e.m.mu.Lock()
	e.m.tasks[a.ID].beat = time.Now().Add(-2 * taskHeartbeat)
	e.m.mu.Unlock()
	e.m.reapTasks(time.Now())
	mu.Lock()
	defer mu.Unlock()
	if len(ended) != 1 || ended[0].ID != a.ID {
		t.Fatalf("reaper result: %+v", ended)
	}
	if _, ok := e.m.tasks[b.ID]; !ok {
		t.Fatal("live task was reaped")
	}
}

// §3.3: plugin files are only served behind the panel's auth middleware.
func TestStaticAssetsRequireAuth(t *testing.T) {
	e := newEnv(t)
	v := e.install(makeZip(t, map[string]string{"manifest.json": manifestJSON("authp", "1.0.0", nil, nil, nil), "index.js": "export const x = 1"}))
	r := chi.NewRouter()
	e.m.MountRoot(r, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if c, err := r.Cookie("dashbord_session"); err != nil || c.Value != "ok" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			h.ServeHTTP(w, r)
		})
	})
	srv := httptest.NewServer(r)
	defer srv.Close()
	url := srv.URL + "/plugins/authp/" + v.Version + "/index.js"
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req, _ := http.NewRequest(method, url, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s without session: %d", method, resp.StatusCode)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.AddCookie(&http.Cookie{Name: "dashbord_session", Value: "ok"})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("with session: %d %v", resp.StatusCode, resp.Header)
	}
}

// §5.2-1: KV writes broadcast plugins.kv_changed with the key and the writing tab (for echo
// suppression); local_only writes broadcast too (other tabs) but stay out of sync.
func TestKVChangedEvent(t *testing.T) {
	e := newEnv(t)
	var mu sync.Mutex
	var got []events.PluginChange
	e.bus.Tap(func(ev events.Event) {
		if ev.Type == events.TypePluginsKVChanged {
			if pc, ok := ev.Payload.(events.PluginChange); ok {
				mu.Lock()
				got = append(got, pc)
				mu.Unlock()
			}
		}
	})
	e.install(makeZip(t, map[string]string{"manifest.json": manifestJSON("kvev", "1.0.0", []string{"storage"}, nil, nil), "index.js": "x"}))
	req, _ := http.NewRequest("PUT", e.srv.URL+"/api/plugin-host/v1/kvev/kv/count", strings.NewReader(`{"value":3}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Dashbord-Tab", "tab-123")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("kv put: %v %v", err, resp)
	}
	resp.Body.Close()
	e.do("DELETE", "/api/plugin-host/v1/kvev/kv/count", nil, nil)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0].ID != "kvev" || len(got[0].Keys) != 1 || got[0].Keys[0] != "count" || got[0].Origin != "tab-123" || got[0].Source != "local" {
		t.Fatalf("kv_changed events: %+v", got)
	}
}

// §3.3: fetch never forwards the panel request's own credentials, honours a plugin-supplied
// Authorization for third-party APIs, and enforces the timeout and response-size limits.
func TestFetchHeadersTimeoutAndSize(t *testing.T) {
	e := newEnv(t)
	var seen http.Header
	var mu sync.Mutex
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow":
			time.Sleep(2 * time.Second)
		case "/big":
			_, _ = w.Write([]byte(strings.Repeat("x", fetchMaxBody+10)))
		default:
			mu.Lock()
			seen = r.Header.Clone()
			mu.Unlock()
			w.Header().Set("Set-Cookie", "evil=1")
			_, _ = w.Write([]byte(`ok`))
		}
	}))
	defer target.Close()
	host := strings.TrimPrefix(target.URL, "http://")
	e.install(makeZip(t, map[string]string{"manifest.json": manifestJSON("hdr", "1.0.0", nil, []string{"http://" + host + "/*"}, nil), "index.js": "x"}))
	allow := true
	if _, err := e.st.SetPluginGrants("hdr", nil, nil, &allow); err != nil {
		t.Fatal(err)
	}
	call := func(body map[string]any, panelHeaders map[string]string) (int, FetchResponse) {
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/plugin-host/v1/hdr/fetch", strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range panelHeaders {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out FetchResponse
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	code, out := call(map[string]any{"url": target.URL + "/h"}, map[string]string{"Authorization": "Bearer panel-secret", "Cookie": "dashbord_session=s"})
	mu.Lock()
	if code != 200 || seen.Get("Authorization") != "" || seen.Get("Cookie") != "" {
		t.Fatalf("panel credentials forwarded: %d %v", code, seen)
	}
	mu.Unlock()
	if _, ok := out.Headers["Set-Cookie"]; ok {
		t.Fatalf("Set-Cookie passed back to the plugin: %v", out.Headers)
	}
	code, _ = call(map[string]any{"url": target.URL + "/h", "headers": map[string]string{"Authorization": "token third-party"}}, nil)
	mu.Lock()
	if code != 200 || seen.Get("Authorization") != "token third-party" {
		t.Fatalf("plugin Authorization not sent: %d %v", code, seen)
	}
	mu.Unlock()
	if code, _ := call(map[string]any{"url": target.URL + "/slow", "timeout_ms": 300}, nil); code == 200 {
		t.Fatal("timeout not enforced")
	}
	if code, _ := call(map[string]any{"url": target.URL + "/big"}, nil); code == 200 {
		t.Fatal("response size limit not enforced")
	}
}

// §3.2 / §5.1 update: no new permissions → applied at once; new permissions → perm_diff and an
// install token, nothing applied until confirmed; same version → up to date.
func TestGitHubUpdateFlow(t *testing.T) {
	e := newEnv(t)
	var mu sync.Mutex
	latest := "v1.0.0"
	pkgs := map[string][]byte{
		"v1.0.0": makeZip(t, map[string]string{"manifest.json": manifestJSON("upd", "1.0.0", []string{"storage"}, nil, nil), "index.js": "x"}),
		"v1.1.0": makeZip(t, map[string]string{"manifest.json": manifestJSON("upd", "1.1.0", []string{"storage"}, nil, nil), "index.js": "y"}),
		"v2.0.0": makeZip(t, map[string]string{"manifest.json": manifestJSON("upd", "2.0.0", []string{"storage", "notify"}, nil, nil), "index.js": "z"}),
	}
	var gh *httptest.Server
	gh = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		tag := latest
		mu.Unlock()
		switch {
		case r.URL.Path == "/repos/o/upd/releases/latest":
		case strings.HasPrefix(r.URL.Path, "/repos/o/upd/releases/tags/"):
			tag = strings.TrimPrefix(r.URL.Path, "/repos/o/upd/releases/tags/")
		case strings.HasPrefix(r.URL.Path, "/assets/"):
			_, _ = w.Write(pkgs[strings.TrimPrefix(r.URL.Path, "/assets/")])
			return
		default:
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": tag, "assets": []any{map[string]any{"name": "upd.zip", "url": gh.URL + "/assets/" + tag, "size": len(pkgs[tag])}}})
	}))
	defer gh.Close()
	e.m.GitHubBase = gh.URL
	e.m.GitHubTransport = http.DefaultTransport
	var pv Preview
	e.do("POST", "/api/plugins/preview/github", map[string]any{"source": "o/upd"}, &pv)
	e.do("POST", "/api/plugins/install", map[string]string{"install_token": pv.InstallToken}, nil)

	pv = Preview{}
	if code := e.do("POST", "/api/plugins/upd/update", nil, &pv); code != 200 || !pv.UpToDate {
		t.Fatalf("same version: %d %+v", code, pv)
	}
	mu.Lock()
	latest = "v1.1.0"
	mu.Unlock()
	pv = Preview{}
	if code := e.do("POST", "/api/plugins/upd/update", nil, &pv); code != 200 || pv.Applied == nil || pv.Applied.Version != "1.1.0" || pv.InstallToken != "" {
		t.Fatalf("non-expanding update should apply: %d %+v", code, pv)
	}
	mu.Lock()
	latest = "v2.0.0"
	mu.Unlock()
	pv = Preview{}
	if code := e.do("POST", "/api/plugins/upd/update", nil, &pv); code != 200 || pv.Applied != nil || pv.InstallToken == "" || pv.PermDiff == nil || !pv.PermDiff.Expands() {
		t.Fatalf("expanding update must wait for confirmation: %d %+v", code, pv)
	}
	var list struct{ Plugins []PluginView }
	e.do("GET", "/api/plugins", nil, &list)
	if len(list.Plugins) != 1 || list.Plugins[0].Version != "1.1.0" {
		t.Fatalf("version changed before confirmation: %+v", list.Plugins)
	}
	var v PluginView
	if code := e.do("POST", "/api/plugins/install", map[string]string{"install_token": pv.InstallToken}, &v); code != 200 || v.Version != "2.0.0" {
		t.Fatalf("confirmed upgrade: %d %+v", code, v)
	}
}

// §1.1: the host API is a fixed allow-list; ops domains are not reachable through it.
func TestOpsModulesNotExposed(t *testing.T) {
	e := newEnv(t)
	e.install(makeZip(t, map[string]string{"manifest.json": manifestJSON("ops", "1.0.0", []string{"storage", "notify", "tasks"}, nil, nil), "index.js": "x"}))
	for _, p := range []string{"/deploy/apps", "/local/services", "/hosts", "/proxyd/status", "/tailscale/status", "/rss/feeds", "/market/quotes", "/projects", "/sync/settings", "/../../hosts"} {
		for _, method := range []string{"GET", "POST"} {
			if code := e.do(method, "/api/plugin-host/v1/ops"+p, nil, nil); code != 404 && code != 405 {
				t.Errorf("%s %s reachable: %d", method, p, code)
			}
		}
	}
}
