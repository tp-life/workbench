package syncer

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/store"

	"github.com/go-chi/chi/v5"
)

func TestSyncHTTPHandlersAndSecretRedaction(t *testing.T) {
	st, dir := openSyncTestStore(t)
	be := NewMemoryBackend()

	eng := New(st.SyncTables, st, dir)
	eng.BackendOverride = be
	eng.KDFMinIters = 1000
	kv := newKVAdapter("notes")
	kv.Set("n1", "hello")
	eng.Register(kv)

	r := chi.NewRouter()
	eng.Mount(r)

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// 1. Save settings with SecretKey + Passphrase -> response MUST redact both!
	rec := doReq(http.MethodPut, "/sync/settings", map[string]any{
		"enabled":          true,
		"device_name":      "Work-Mac",
		"provider":         "r2",
		"endpoint":         "https://mock.r2.example",
		"bucket":           "priv-sync",
		"access_key":       "ak-123",
		"secret_key":       "super-secret-r2-key",
		"passphrase":       "my-e2ee-passphrase",
		"quota_mb":         512,
		"modules":          map[string]bool{"notes": true},
		"sync_credentials": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /sync/settings failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "super-secret-r2-key") || strings.Contains(rec.Body.String(), "my-e2ee-passphrase") {
		t.Fatalf("secrets leaked in PUT /sync/settings response: %s", rec.Body.String())
	}

	// 2. GET /sync/settings must also redact secrets and report has_secret / has_passphrase.
	rec = doReq(http.MethodGet, "/sync/settings", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /sync/settings: %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "super-secret-r2-key") || strings.Contains(rec.Body.String(), "my-e2ee-passphrase") {
		t.Fatalf("secrets leaked in GET /sync/settings: %s", rec.Body.String())
	}
	var gotCfg store.SyncSettings
	_ = json.Unmarshal(rec.Body.Bytes(), &gotCfg)
	if !gotCfg.HasSecret || !gotCfg.HasPassphrase || gotCfg.DeviceName != "Work-Mac" {
		t.Fatalf("unexpected redacted settings: %+v", gotCfg)
	}

	// 3. Test connection + Init passphrase + Run sync.
	rec = doReq(http.MethodPost, "/sync/test", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /sync/test: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodPost, "/sync/init-passphrase", map[string]any{"passphrase": "my-e2ee-passphrase"})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /sync/init-passphrase: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodPost, "/sync/run", map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /sync/run: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Status + Snapshots + Backups + GC.
	rec = doReq(http.MethodGet, "/sync/status?refresh=1", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"configured":true`) {
		t.Fatalf("GET /sync/status: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, "/sync/snapshots?module=notes", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `sync/notes/snapshots/`) {
		t.Fatalf("GET /sync/snapshots: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodPost, "/sync/backups", map[string]any{"force": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /sync/backups: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, "/sync/backups", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `backups/`) {
		t.Fatalf("GET /sync/backups: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodPost, "/sync/gc", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /sync/gc: %d %s", rec.Code, rec.Body.String())
	}

	// 5. Module catalog.
	rec = doReq(http.MethodGet, "/sync/modules", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"notes"`) {
		t.Fatalf("GET /sync/modules: %d %s", rec.Code, rec.Body.String())
	}
}

type previewKV struct {
	*kvAdapter
	staged    bool
	dismissed bool
}

func (p *previewKV) PendingPreview(context.Context) (any, error) {
	return map[string]any{"pending": p.staged, "digest": "d1"}, nil
}

func (p *previewKV) ApplyPending(_ context.Context, digest string) (any, error) {
	if digest != "d1" {
		return nil, ErrPendingPreviewStale
	}
	p.staged = false
	return map[string]any{"ok": true}, nil
}

func (p *previewKV) DismissPending(context.Context) error {
	p.dismissed = true
	return nil
}

func TestPendingPreviewRoutes(t *testing.T) {
	st, dir := openSyncTestStore(t)
	eng := New(st.SyncTables, st, dir)
	p := &previewKV{kvAdapter: newKVAdapter("cfg"), staged: true}
	eng.Register(p)
	eng.Register(newKVAdapter("plain"))
	eng.SetModuleMeta(ModuleMeta{ID: "cfg", Title: "配置"})

	r := chi.NewRouter()
	eng.Mount(r)
	eng.MountPendingRoutes(r, "/sync/legacy", "cfg")
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	if rec := do(http.MethodGet, "/sync/pending/cfg", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending":true`) {
		t.Fatalf("pending: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodGet, "/sync/pending/plain", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending":false`) {
		t.Fatalf("non-previewer pending: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/sync/pending/cfg/apply", `{"expected_digest":"old"}`); rec.Code != http.StatusConflict {
		t.Fatalf("stale apply: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/sync/legacy/apply", `{"expected_digest":"d1"}`); rec.Code != http.StatusOK || p.staged {
		t.Fatalf("legacy apply: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/sync/pending/plain/apply", `{}`); rec.Code != http.StatusNotFound {
		t.Fatalf("non-previewer apply: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/sync/pending/cfg/dismiss", ""); rec.Code != http.StatusOK || !p.dismissed {
		t.Fatalf("dismiss: %d %s", rec.Code, rec.Body.String())
	}
}
