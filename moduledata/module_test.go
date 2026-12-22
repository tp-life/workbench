package moduledata

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

type memChannel struct {
	be  *syncer.MemoryBackend
	key []byte
}

func (m memChannel) ModuleBlobChannel(context.Context, string) (syncer.Backend, []byte, error) {
	return m.be, m.key, nil
}

func newTestService(t *testing.T) (*Service, *syncer.MemoryBackend, chi.Router, *[]events.Event) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "data.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be := syncer.NewMemoryBackend()
	svc := New(st, dir)
	svc.Blobs = memChannel{be: be, key: bytes.Repeat([]byte{7}, 32)}
	bus := events.New()
	var seen []events.Event
	bus.Tap(func(ev events.Event) { seen = append(seen, ev) })
	svc.Events = bus
	r := chi.NewRouter()
	svc.Mount(r)
	return svc, be, r, &seen
}

func call(t *testing.T, r http.Handler, method, path string, body any, out any) int {
	t.Helper()
	var rd *bytes.Reader
	switch b := body.(type) {
	case nil:
		rd = bytes.NewReader(nil)
	case []byte:
		rd = bytes.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rd)
	if _, raw := body.([]byte); raw {
		req.Header.Set("Content-Type", "text/plain")
	} else if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if out != nil && rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: decode %q: %v", method, path, rec.Body.String(), err)
		}
	}
	return rec.Code
}

func TestBlobPutGetRemoteFallbackAndHTTP(t *testing.T) {
	svc, be, r, _ := newTestService(t)

	payload := []byte("hello content-addressed blob")
	var up struct {
		Blob store.ModuleBlob `json:"blob"`
	}
	if code := call(t, r, http.MethodPost, "/blobs/v1/demo", payload, &up); code != http.StatusOK {
		t.Fatalf("POST blob = %d", code)
	}
	meta := up.Blob
	if meta.SHA256 == "" || meta.Size != int64(len(payload)) || !meta.Synced || meta.ModuleID != "demo" || meta.MIME != "text/plain" {
		t.Fatalf("unexpected blob meta: %+v", meta)
	}
	sealed, err := be.Get(context.Background(), "blobs/module_data/"+meta.SHA256)
	if err != nil || bytes.Contains(sealed, payload) {
		t.Fatalf("remote copy must exist and be sealed (err=%v)", err)
	}

	// Remove the local file: GET recovers it from the sync bucket.
	_ = os.Remove(svc.blobPath(meta.SHA256))
	req := httptest.NewRequest(http.MethodGet, "/blobs/v1/demo/"+meta.SHA256, nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != string(payload) || rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("GET fallback = %d %q", rec.Code, rec.Body.String())
	}
	if code := call(t, r, http.MethodHead, "/blobs/v1/demo/"+meta.SHA256, nil, nil); code != http.StatusOK {
		t.Fatalf("HEAD = %d", code)
	}
	if code := call(t, r, http.MethodGet, "/blobs/v1/demo/not-a-sha", nil, nil); code != http.StatusBadRequest {
		t.Fatalf("bad sha status = %d, want 400", code)
	}
	if code := call(t, r, http.MethodGet, "/blobs/v1/demo/"+strings.Repeat("0", 64), nil, nil); code != http.StatusNotFound {
		t.Fatalf("missing sha status = %d, want 404", code)
	}
	if code := call(t, r, http.MethodDelete, "/module-data/v1/blobs/"+meta.SHA256, nil, nil); code != http.StatusOK {
		t.Fatalf("DELETE blob = %d", code)
	}
	if _, err := svc.st.GetModuleBlobMeta(meta.SHA256); err == nil {
		t.Fatal("blob meta kept after delete")
	}
}

func TestRecordsHTTPShapes(t *testing.T) {
	_, _, r, seen := newTestService(t)
	base := "/collections/v1/habits/days"

	var put struct {
		Record store.ModuleRecord `json:"record"`
	}
	if code := call(t, r, http.MethodPut, base+"/d1", map[string]any{
		"data": map[string]any{"title": "Run", "km": 5}, "secrets": map[string]string{"k": "v"}, "idx_str_1": "sport",
	}, &put); code != http.StatusOK {
		t.Fatalf("PUT = %d", code)
	}
	if put.Record.ID != "d1" || put.Record.Secrets != nil || len(put.Record.SecretsSet) != 1 {
		t.Fatalf("module UI may write secrets but only see their keys: %+v", put.Record)
	}
	if len(*seen) == 0 || (*seen)[0].Type != events.TypeModuleDataChanged {
		t.Fatalf("PUT must publish module_data.changed, got %+v", *seen)
	}

	var patched struct {
		Record store.ModuleRecord `json:"record"`
	}
	if code := call(t, r, http.MethodPatch, base+"/d1", map[string]any{"patch": map[string]any{"km": 8}}, &patched); code != http.StatusOK {
		t.Fatalf("PATCH = %d", code)
	}
	var doc map[string]any
	_ = json.Unmarshal(patched.Record.Data, &doc)
	if doc["title"] != "Run" || doc["km"] != float64(8) {
		t.Fatalf("PATCH result: %v", doc)
	}

	var list struct {
		Items []store.ModuleRecord `json:"items"`
		Total int                  `json:"total"`
	}
	if code := call(t, r, http.MethodGet, base+"?idx_str_1=sport", nil, &list); code != http.StatusOK || list.Total != 1 || list.Items[0].ID != "d1" {
		t.Fatalf("list = %d %+v", code, list)
	}
	var got struct {
		Exists bool                `json:"exists"`
		Record *store.ModuleRecord `json:"record"`
	}
	if call(t, r, http.MethodGet, base+"/d1", nil, &got); !got.Exists || got.Record.ID != "d1" {
		t.Fatalf("get = %+v", got)
	}
	got.Exists = false
	if call(t, r, http.MethodGet, base+"/missing", nil, &got); got.Exists {
		t.Fatal("missing record reported as existing")
	}

	// The data explorer sees every module; stats count the record.
	if code := call(t, r, http.MethodGet, "/module-data/v1/records?module_id=habits", nil, &list); code != http.StatusOK || list.Total != 1 {
		t.Fatalf("explorer list = %d %+v", code, list)
	}
	// The explorer's single-record GET keeps the flagship contract: {record}, 404 when missing.
	var one struct {
		Exists *bool               `json:"exists"`
		Record *store.ModuleRecord `json:"record"`
	}
	if code := call(t, r, http.MethodGet, "/module-data/v1/records/habits/days/d1", nil, &one); code != http.StatusOK || one.Exists != nil || one.Record == nil || one.Record.ID != "d1" {
		t.Fatalf("explorer get = %d %+v", code, one)
	}
	if code := call(t, r, http.MethodGet, "/module-data/v1/records/habits/days/nope", nil, nil); code != http.StatusNotFound {
		t.Fatalf("explorer get missing = %d, want 404", code)
	}
	var stats struct {
		Collections []store.ModuleCollectionStat `json:"collections"`
	}
	if call(t, r, http.MethodGet, "/collections/v1/stats?module_id=habits", nil, &stats); len(stats.Collections) != 1 || stats.Collections[0].RecordCount != 1 {
		t.Fatalf("stats = %+v", stats)
	}

	var del struct {
		Deleted bool `json:"deleted"`
	}
	if call(t, r, http.MethodDelete, base+"/d1", nil, &del); !del.Deleted {
		t.Fatal("delete did not report deleted")
	}
	if code := call(t, r, http.MethodPut, base+"/bad%20id!", map[string]any{"data": map[string]any{}}, nil); code != http.StatusBadRequest {
		t.Fatalf("invalid record id = %d, want 400", code)
	}
}
