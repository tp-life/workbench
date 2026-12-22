package extensions_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/extensions"
	"github.com/tp-life/workbench/store"
)

func open(t *testing.T) (*store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "workbench.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, dir
}

// A v0.1.0 kernel database carried plugin_kv with a NOT NULL sealed column and
// dynamic_connectors with sync_mode/enabled; Migrate upgrades both in place.
func TestMigrateUpgradesV010Tables(t *testing.T) {
	st, dir := open(t)
	for _, q := range []string{
		`CREATE TABLE plugins (id TEXT PRIMARY KEY, name TEXT NOT NULL, version TEXT NOT NULL, description TEXT NOT NULL DEFAULT '',
			author TEXT NOT NULL DEFAULT '', source TEXT NOT NULL DEFAULT 'local', repo TEXT NOT NULL DEFAULT '', ref TEXT NOT NULL DEFAULT '',
			dev_path TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL DEFAULT 1, manifest_json TEXT NOT NULL, granted_perms TEXT NOT NULL DEFAULT '[]',
			granted_caps TEXT NOT NULL DEFAULT '[]', granted_hosts TEXT NOT NULL DEFAULT '[]', allow_local_network INTEGER NOT NULL DEFAULT 0,
			installed_at DATETIME NOT NULL, updated_at DATETIME NOT NULL)`,
		`INSERT INTO plugins (id, name, version, manifest_json, installed_at, updated_at) VALUES ('old-one', 'Old', '1.0.0', '{}', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		`CREATE TABLE plugin_kv (plugin_id TEXT NOT NULL, key TEXT NOT NULL, value_json TEXT NOT NULL DEFAULT '', sealed TEXT NOT NULL DEFAULT '',
			secret INTEGER NOT NULL DEFAULT 0, local_only INTEGER NOT NULL DEFAULT 0, updated_at DATETIME NOT NULL, PRIMARY KEY (plugin_id, key))`,
		`INSERT INTO plugin_kv (plugin_id, key, value_json, updated_at) VALUES ('old-one', 'k', '"v"', '2026-01-01T00:00:00Z')`,
		`CREATE TABLE dynamic_connectors (id TEXT PRIMARY KEY, name TEXT NOT NULL, base_url TEXT NOT NULL, sync_mode TEXT NOT NULL DEFAULT 'per_device',
			enabled INTEGER NOT NULL DEFAULT 1, manifest_json TEXT NOT NULL DEFAULT '{}', granted_perms TEXT NOT NULL DEFAULT '[]',
			granted_caps TEXT NOT NULL DEFAULT '[]', sealed_auth TEXT NOT NULL DEFAULT '', updated_at DATETIME NOT NULL)`,
		`INSERT INTO dynamic_connectors (id, name, base_url, enabled, granted_perms, updated_at) VALUES ('tool', 'Tool', 'http://127.0.0.1:7000', 0, '["notify"]', '2026-01-01T00:00:00Z')`,
	} {
		if _, err := st.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	h := extensions.New(st, broker.New(nil, nil), events.New(), dir)
	if err := h.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := h.Migrate(); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	ps, err := h.PluginStore().ListPlugins()
	if err != nil || len(ps) != 1 || ps[0].ID != "old-one" {
		t.Fatalf("plugins after upgrade: %v %+v", err, ps)
	}
	kv, err := h.PluginStore().GetPluginKV("old-one", "k")
	if err != nil || string(kv.Value) != `"v"` {
		t.Fatalf("kv after upgrade: %v %+v", err, kv)
	}
	c, err := h.ConnectorStore().GetDynamicConnector("tool")
	if err != nil || c.BaseURL != "http://127.0.0.1:7000" || len(c.GrantedPerms) != 1 {
		t.Fatalf("connector after upgrade: %v %+v", err, c)
	}
	loc, err := h.ConnectorStore().GetDynamicConnectorLocal("tool")
	if err != nil || loc.Enabled {
		t.Fatalf("local state after upgrade: %v %+v", err, loc)
	}
}

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()
	return buf.Bytes()
}

func do(t *testing.T, h http.Handler, method, path string, body any, out any) int {
	t.Helper()
	var rd io.Reader
	ct := "application/json"
	switch b := body.(type) {
	case nil:
	case []byte:
		rd, ct = bytes.NewReader(b), "application/zip"
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", ct)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if out != nil {
		_ = json.Unmarshal(rec.Body.Bytes(), out)
	}
	return rec.Code
}

// Tier 2 collections on the kernel record store: owned by the plugin, gated by "collections",
// and purged with the plugin on request.
func TestPluginCollectionsOnKernelStore(t *testing.T) {
	st, dir := open(t)
	h := extensions.New(st, broker.New(nil, nil), events.New(), dir)
	if err := h.Migrate(); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Route("/api", h.Mount)
	h.MountRoot(r, func(n http.Handler) http.Handler { return n })
	h.SetAPIHandler(r)

	manifest := `{"manifest_version":1,"id":"book-log","name":"书","version":"1.0.0","entry":"index.js","permissions":["collections"]}`
	var pv struct {
		InstallToken string `json:"install_token"`
	}
	if code := do(t, r, http.MethodPost, "/api/plugins/preview/zip", zipOf(t, map[string]string{"manifest.json": manifest, "index.js": "x"}), &pv); code != 200 {
		t.Fatalf("preview: %d", code)
	}
	if code := do(t, r, http.MethodPost, "/api/plugins/install", map[string]string{"install_token": pv.InstallToken}, nil); code != 200 {
		t.Fatalf("install: %d", code)
	}
	if code := do(t, r, http.MethodPut, "/api/plugin-host/v1/book-log/db/books/b1", map[string]any{"data": map[string]any{"title": "三体"}, "idx_str_1": "sf"}, nil); code != 200 {
		t.Fatalf("put: %d", code)
	}
	var got struct {
		Exists bool `json:"exists"`
	}
	if do(t, r, http.MethodGet, "/api/plugin-host/v1/book-log/db/books/b1", nil, &got); !got.Exists {
		t.Fatal("record not stored")
	}
	if code := do(t, r, http.MethodPut, "/api/plugin-host/v1/book-log/db/books/b2", map[string]any{"data": map[string]any{}, "secrets": map[string]string{"k": "v"}}, nil); code != http.StatusForbidden {
		t.Fatalf("secret field without storage:secret: %d", code)
	}
	if code := do(t, r, http.MethodDelete, "/api/plugins/book-log?purge_data=true", nil, nil); code != 200 {
		t.Fatalf("uninstall: %d", code)
	}
	if _, err := st.GetModuleRecord("book-log", "books", "b1", false); err == nil {
		t.Fatal("records kept after purge")
	}
}
