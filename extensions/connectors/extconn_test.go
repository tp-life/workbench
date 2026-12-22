package connectors

import (
	"bytes"
	"encoding/json"
	"github.com/tp-life/workbench/extensions/plugins"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/events"
	wbstore "github.com/tp-life/workbench/store"

	"github.com/go-chi/chi/v5"
)

type upstream struct {
	*httptest.Server
	mu       sync.Mutex
	id       string
	version  string
	perms    []string
	lastReq  http.Header
	lastPath string
	token    string
	js       string // body of /dashbord-ui/index.js ("" = default)
}

func newUpstream(t *testing.T, id string) *upstream {
	u := &upstream{id: id, version: "1.0.0", perms: []string{"notify"}, token: "secret-token"}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		defer u.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+u.token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == DefaultManifestPath:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": u.id, "name": "Task Shelf", "version": u.version, "health_path": "/healthz", "api_prefix": "/api",
				"ui":          map[string]any{"entry": "index.js", "base_path": "/dashbord-ui"},
				"contributes": map[string]any{"page": map[string]any{"title": "书签"}, "widgets": []any{map[string]any{"id": "overview", "title": "概览"}}},
				"permissions": u.perms, "host_permissions": []string{},
				"install": map[string]any{"methods": []any{map[string]any{"kind": "docker", "image": "ghcr.io/o/shelf:1.0.0"}}},
			})
		case r.URL.Path == "/healthz":
			w.Write([]byte("ok"))
		case strings.HasPrefix(r.URL.Path, "/api/"):
			u.lastReq, u.lastPath = r.Header.Clone(), r.URL.RequestURI()
			w.Header().Set("Set-Cookie", "upstream=1")
			w.Header().Set("Access-Control-Allow-Origin", "*")
			body, _ := io.ReadAll(r.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{"method": r.Method, "body": string(body)})
		case r.URL.Path == "/dashbord-ui/index.js":
			w.Header().Set("Content-Type", "text/plain")
			if u.js != "" {
				w.Write([]byte(u.js))
			} else {
				w.Write([]byte("export function activate(){}"))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(u.Close)
	return u
}

func newTestModule(t *testing.T) (*Module, http.Handler, *testStore) {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	kst, err := wbstore.Open(filepath.Join(dir, "workbench.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kst.Close() })
	sq := NewSQLStore(kst.DB(), c, func(mod, et, id string, del bool) { _ = kst.RecordSyncChange(mod, et, id, del) })
	if err := sq.Migrate(); err != nil {
		t.Fatal(err)
	}
	st := &testStore{SQLStore: sq, kst: kst}
	m := New(StoreWith(sq, st.pluginExists), events.New())
	r := chi.NewRouter()
	r.Route("/api", m.Mount)
	m.MountRoot(r, func(h http.Handler) http.Handler { return h })
	return m, r, st
}

func call(t *testing.T, h http.Handler, method, path string, body any, hdr ...string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	out := map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func create(t *testing.T, h http.Handler, base string) map[string]any {
	t.Helper()
	rec, out := call(t, h, http.MethodPost, "/api/connectors/dynamic", map[string]any{
		"base_url": base, "auth_type": "bearer", "secrets": map[string]string{"token": "secret-token"}, "granted_perms": []string{"notify", "ai:invoke"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	return out
}

func TestManifestValidation(t *testing.T) {
	ok := `{"id":"my-tool","name":"T","version":"1.0.0","ui":{"entry":"index.js"},"permissions":["notify","storage"]}`
	mf, err := ParseManifest([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(mf.Permissions, ",") != "notify" || mf.UI.BasePath != "/dashbord-ui" {
		t.Fatalf("normalization: %+v", mf)
	}
	for name, raw := range map[string]string{
		"reserved id":    `{"id":"notes","name":"T","version":"1.0.0","ui":{"entry":"index.js"}}`,
		"traversal":      `{"id":"my-tool","name":"T","version":"1.0.0","api_prefix":"/../etc","ui":{"entry":"index.js"}}`,
		"scheme":         `{"id":"my-tool","name":"T","version":"1.0.0","ui":{"entry":"index.js","base_path":"http://evil/x"}}`,
		"latest image":   `{"id":"my-tool","name":"T","version":"1.0.0","ui":{"entry":"index.js"},"install":{"methods":[{"kind":"docker","image":"x/y:latest"}]}}`,
		"script install": `{"id":"my-tool","name":"T","version":"1.0.0","ui":{"entry":"index.js"},"install":{"methods":[{"kind":"script"}]}}`,
		"iframe widgets": `{"id":"my-tool","name":"T","version":"1.0.0","ui":{"mode":"iframe"},"contributes":{"widgets":[{"id":"w","title":"W"}]}}`,
		"bad service":    `{"id":"my-tool","name":"T","version":"1.0.0","ui":{"entry":"index.js"},"services":[{"kind":"exec","ref":"x"}]}`,
	} {
		if _, err := ParseManifest([]byte(raw)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestCreateProxyAndAssets(t *testing.T) {
	up := newUpstream(t, "task-shelf")
	m, h, st := newTestModule(t)

	// Probe without credentials fails with an actionable message; with them it previews.
	rec, out := call(t, h, http.MethodPost, "/api/connectors/dynamic/probe", map[string]any{"base_url": up.URL})
	if rec.Code != http.StatusBadGateway || !strings.Contains(out["error"].(string), "认证") {
		t.Fatalf("probe without token: %d %v", rec.Code, out)
	}
	rec, out = call(t, h, http.MethodPost, "/api/connectors/dynamic/probe", map[string]any{"base_url": up.URL, "auth_type": "bearer", "secrets": map[string]string{"token": "secret-token"}})
	if rec.Code != http.StatusOK || out["suggested_id"] != "task-shelf" || out["inferred_scope"] != ConnectorScopePerDevice {
		t.Fatalf("probe: %d %v", rec.Code, out)
	}

	v := create(t, h, up.URL)
	if v["local_state"] != StateEnabled || v["scope"] != ConnectorScopePerDevice {
		t.Fatalf("created view: %v", v)
	}
	// Only declared permissions are granted (ai:invoke was not declared).
	if perms := v["granted_perms"].([]any); len(perms) != 1 || perms[0] != "notify" {
		t.Fatalf("grants: %v", perms)
	}
	if _, ok := v["secrets_set"]; !ok || strings.Contains(rec.Body.String(), "secret-token") {
		t.Fatal("secret must never be returned")
	}
	c, _ := st.GetDynamicConnector("task-shelf")
	if !strings.Contains(string(c.InstallHints), "ghcr.io/o/shelf:1.0.0") {
		t.Fatalf("install hints not stored: %s", c.InstallHints)
	}

	// Proxy: credentials injected, browser identity stripped, query/body kept, cookies dropped.
	req := httptest.NewRequest(http.MethodPost, "/api/x/task-shelf/items?tag=a%2Fb", strings.NewReader(`{"t":1}`))
	req.Header.Set("Cookie", "dashbord_session=abc")
	req.Header.Set("Authorization", "Bearer browser")
	req.Header.Set("X-Dashbord-Tab", "tab1")
	req.Header.Set("Origin", "http://panel")
	req.Header.Set("Content-Type", "application/json")
	prec := httptest.NewRecorder()
	h.ServeHTTP(prec, req)
	if prec.Code != http.StatusOK {
		t.Fatalf("proxy: %d %s", prec.Code, prec.Body.String())
	}
	if up.lastPath != "/api/items?tag=a%2Fb" || up.lastReq.Get("Authorization") != "Bearer secret-token" ||
		up.lastReq.Get("Cookie") != "" || up.lastReq.Get("X-Dashbord-Tab") != "" || up.lastReq.Get("Origin") != "" {
		t.Fatalf("upstream saw %s %v", up.lastPath, up.lastReq)
	}
	if prec.Header().Get("Set-Cookie") != "" || prec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("upstream cookies / CORS headers must be stripped")
	}
	if !strings.Contains(prec.Body.String(), `{\"t\":1}`) {
		t.Fatalf("body not forwarded: %s", prec.Body.String())
	}

	// Assets: forced JS content type, nosniff; traversal refused.
	arec, _ := call(t, h, http.MethodGet, "/connectors-ui/task-shelf/1/index.js", nil)
	if arec.Code != http.StatusOK || arec.Header().Get("Content-Type") != "application/javascript; charset=utf-8" || arec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("asset: %d %v", arec.Code, arec.Header())
	}
	if arec, _ := call(t, h, http.MethodGet, "/connectors-ui/task-shelf/1/a/../../x", nil); arec.Code == http.StatusOK {
		t.Fatal("traversal must be refused")
	}

	// Host identity carries only declared and granted permissions.
	p, code, err := m.hostIdentity(nil, "task-shelf")
	if err != nil || code != 0 || strings.Join(p.GrantedPerms, ",") != "notify" {
		t.Fatalf("host identity: %+v %d %v", p, code, err)
	}

	// Workspace hooks.
	if pages := m.VisiblePages(); len(pages) != 1 || pages[0] != "connector:task-shelf" {
		t.Fatalf("pages: %v", pages)
	}
	if w := m.VisibleWidgets(); len(w) != 1 || w[0] != "connector:task-shelf:overview" {
		t.Fatalf("widgets: %v", w)
	}

	// ID conflicts: a second instance needs an alias.
	rec, _ = call(t, h, http.MethodPost, "/api/connectors/dynamic", map[string]any{"base_url": up.URL, "auth_type": "bearer", "secrets": map[string]string{"token": "secret-token"}})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate id: %d", rec.Code)
	}
	rec, _ = call(t, h, http.MethodPost, "/api/connectors/dynamic", map[string]any{"id": "task-shelf-nas", "base_url": up.URL, "auth_type": "bearer", "secrets": map[string]string{"token": "secret-token"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("alias: %d %s", rec.Code, rec.Body.String())
	}
}

func TestPendingLocalTrustAndIdentity(t *testing.T) {
	up := newUpstream(t, "task-shelf")
	m, h, st := newTestModule(t)
	// A registration that arrived through sync: no local row.
	if err := st.SyncUpsertDynamicConnector(DynamicConnector{
		ID: "task-shelf", Name: "Task Shelf", Scope: ConnectorScopeShared, ExpectedManifestID: "task-shelf",
		BaseURL: up.URL, AuthType: "bearer", Secrets: map[string]string{"token": "secret-token"}, GrantedPerms: []string{"notify"},
	}, false); err != nil {
		t.Fatal(err)
	}
	_, out := call(t, h, http.MethodGet, "/api/connectors/dynamic", nil)
	list := out["connectors"].([]any)
	if list[0].(map[string]any)["local_state"] != StatePendingLocal {
		t.Fatalf("synced registration should be pending local: %v", list[0])
	}
	// Nothing is served before local enablement.
	if rec, _ := call(t, h, http.MethodGet, "/api/x/task-shelf/items", nil); rec.Code != http.StatusConflict {
		t.Fatalf("proxy before trust: %d", rec.Code)
	}
	if rec, _ := call(t, h, http.MethodGet, "/connectors-ui/task-shelf/1/index.js", nil); rec.Code != http.StatusConflict {
		t.Fatalf("assets before trust: %d", rec.Code)
	}
	if _, _, err := m.hostIdentity(nil, "task-shelf"); err == nil {
		t.Fatal("host API before trust")
	}

	// Preview lists permissions the manifest declares beyond the approved ones.
	up.perms = []string{"notify", "tasks"}
	rec, out := call(t, h, http.MethodPost, "/api/connectors/dynamic/task-shelf/trust", map[string]any{})
	if rec.Code != http.StatusOK || len(out["new_perms"].([]any)) != 1 {
		t.Fatalf("trust preview: %d %v", rec.Code, out)
	}
	rec, out = call(t, h, http.MethodPost, "/api/connectors/dynamic/task-shelf/trust", map[string]any{"confirm": true, "granted_perms": []string{"tasks"}})
	if rec.Code != http.StatusOK || out["local_state"] != StateEnabled {
		t.Fatalf("trust confirm: %d %v", rec.Code, out)
	}
	if c, _ := st.GetDynamicConnector("task-shelf"); strings.Join(c.GrantedPerms, ",") != "notify,tasks" {
		t.Fatalf("approved grant not stored: %v", c.GrantedPerms)
	}

	// The shared address changes remotely → pending trust (no code loaded).
	c, _ := st.GetDynamicConnector("task-shelf")
	c.BaseURL = "http://other.example:1"
	_ = st.SyncUpsertDynamicConnector(*c, true)
	_, out = call(t, h, http.MethodGet, "/api/connectors/dynamic", nil)
	if s := out["connectors"].([]any)[0].(map[string]any); s["local_state"] != StatePendingTrust {
		t.Fatalf("address change should require re-confirmation: %v", s)
	}
	c.BaseURL = up.URL
	_ = st.SyncUpsertDynamicConnector(*c, true)

	// The upstream now claims another identity → refresh untrusts it.
	up.id, up.version = "imposter", "2.0.0"
	rec, _ = call(t, h, http.MethodPost, "/api/connectors/dynamic/task-shelf/refresh", nil)
	if rec.Code == http.StatusOK {
		t.Fatal("identity mismatch must fail the refresh")
	}
	_, out = call(t, h, http.MethodGet, "/api/connectors/dynamic", nil)
	if s := out["connectors"].([]any)[0].(map[string]any); s["local_state"] != StatePendingTrust || !strings.Contains(s["trust_reason"].(string), "imposter") {
		t.Fatalf("identity mismatch state: %v", s)
	}
	if rec, _ := call(t, h, http.MethodPost, "/api/connectors/dynamic/task-shelf/trust", map[string]any{"confirm": true}); rec.Code != http.StatusConflict {
		t.Fatalf("trusting an imposter must be refused: %d", rec.Code)
	}
}

func TestPermissionEscalationOnRefresh(t *testing.T) {
	up := newUpstream(t, "task-shelf")
	m, h, st := newTestModule(t)
	create(t, h, up.URL)
	up.version, up.perms = "1.1.0", []string{"notify", "todos:read"}
	rec, out := call(t, h, http.MethodPost, "/api/connectors/dynamic/task-shelf/refresh", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh: %d %v", rec.Code, out)
	}
	if pp := out["pending_perms"].([]any); len(pp) != 1 || pp[0] != "todos:read" || out["ui_nonce"].(float64) < 2 {
		t.Fatalf("pending perms / nonce: %v", out)
	}
	// Not usable until approved.
	p, _, _ := m.hostIdentity(nil, "task-shelf")
	if strings.Contains(strings.Join(p.GrantedPerms, ","), "todos") {
		t.Fatal("new permission active before approval")
	}
	rec, out = call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/permissions", map[string]any{"granted_perms": []string{"notify", "todos:read"}})
	if rec.Code != http.StatusOK || len(out["pending_perms"].([]any)) != 0 {
		t.Fatalf("approve: %d %v", rec.Code, out)
	}
	// Undeclared permissions cannot be granted.
	if rec, _ := call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/permissions", map[string]any{"granted_perms": []string{"ai:invoke"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("undeclared grant: %d", rec.Code)
	}
	c, _ := st.GetDynamicConnector("task-shelf")
	if strings.Join(c.GrantedPerms, ",") != "notify,todos:read" {
		t.Fatalf("grants: %v", c.GrantedPerms)
	}
}

func TestServerModeBlocksPrivateTargets(t *testing.T) {
	up := newUpstream(t, "task-shelf")
	m, h, _ := newTestModule(t)
	create(t, h, up.URL)
	m.PrivateNetAllowed = func() bool { return false }
	if rec, out := call(t, h, http.MethodPost, "/api/connectors/dynamic/probe", map[string]any{"base_url": up.URL}); rec.Code != http.StatusBadGateway || !strings.Contains(out["error"].(string), "内网") {
		t.Fatalf("probe in server mode: %d %v", rec.Code, out)
	}
	if rec, _ := call(t, h, http.MethodGet, "/api/x/task-shelf/items", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("proxy in server mode: %d", rec.Code)
	}
}

func TestLocalDisableAndDelete(t *testing.T) {
	up := newUpstream(t, "task-shelf")
	m, h, st := newTestModule(t)
	create(t, h, up.URL)
	rec, out := call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/local", map[string]any{"enabled": false})
	if rec.Code != http.StatusOK || out["local_state"] != StateDisabled {
		t.Fatalf("disable: %d %v", rec.Code, out)
	}
	if len(m.VisiblePages()) != 0 {
		t.Fatal("disabled connector should leave the rail")
	}
	// Binding a service requires a valid ref.
	if rec, _ := call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/local", map[string]any{"runtime_mode": "service"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("service mode without ref: %d", rec.Code)
	}
	rec, out = call(t, h, http.MethodPut, "/api/connectors/dynamic/task-shelf/local", map[string]any{"runtime_mode": "service", "service_ref": map[string]any{"kind": "systemd", "ref": "task-shelf.service"}})
	if rec.Code != http.StatusOK || out["local"].(map[string]any)["service_ref"] == nil {
		t.Fatalf("bind service: %d %v", rec.Code, out)
	}
	if rec, _ := call(t, h, http.MethodDelete, "/api/connectors/dynamic/task-shelf", nil); rec.Code != http.StatusOK {
		t.Fatalf("delete: %d", rec.Code)
	}
	if _, err := st.GetDynamicConnectorLocal("task-shelf"); err == nil {
		t.Fatal("local row should be removed")
	}
}

// testStore is the kernel store fixture: connector SQL plus the outbox it records into.
type testStore struct {
	*SQLStore
	kst     *wbstore.Store
	plugins map[string]bool
}

func (s *testStore) pluginExists(id string) bool { return s.plugins[id] }

// CountSyncOutbox reports pending outbox entries per module (flagship-compatible shape).
func (s *testStore) CountSyncOutbox() (map[string]int, error) {
	out := map[string]int{}
	for _, mod := range []string{SyncModule, "plugins"} {
		n, err := s.kst.SyncTables.PendingOutboxCount(mod)
		if err != nil {
			return nil, err
		}
		out[mod] = n
	}
	return out, nil
}

// The connector tests run as a host would configure the package: its brand (generated service and
// container names), one host permission and its module IDs.
func init() {
	Brand = "dashbord"
	plugins.RegisterPermission("todos:read", "读取待办事项")
	plugins.ReserveIDs("proxyd", "tailscale", "notes")
}
