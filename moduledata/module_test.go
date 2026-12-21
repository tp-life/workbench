package moduledata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/store"
)

type memRemoteBlobs struct {
	data map[string][]byte
}

func (m *memRemoteBlobs) PutEncryptedBlob(_ context.Context, key string, raw []byte) error {
	if m.data == nil {
		m.data = map[string][]byte{}
	}
	m.data[key] = append([]byte(nil), raw...)
	return nil
}

func (m *memRemoteBlobs) GetEncryptedBlob(_ context.Context, key string) ([]byte, error) {
	b, ok := m.data[key]
	if !ok {
		return nil, errors.New("not found")
	}
	return append([]byte(nil), b...), nil
}

func TestBlobPutGetRemoteFallbackAndHTTP(t *testing.T) {
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "blobs.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	rem := &memRemoteBlobs{}
	svc := New(st, dir)
	svc.Remote = rem

	r := chi.NewRouter()
	svc.Mount(r)

	// Upload via HTTP
	payload := []byte("hello content-addressed blob")
	req := httptest.NewRequest(http.MethodPost, "/blobs/v1/demo", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST blob = %d %s", rec.Code, rec.Body.String())
	}
	var meta store.ModuleBlob
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.SHA256 == "" || meta.SizeBytes != int64(len(payload)) || !meta.Synced {
		t.Fatalf("unexpected blob meta: %+v", meta)
	}

	// Remove local cached file -> GET must recover transparently from RemoteBlobStore.
	_ = os.Remove(svc.blobPath(meta.SHA256))
	reqGet := httptest.NewRequest(http.MethodGet, "/blobs/v1/demo/"+meta.SHA256, nil)
	recGet := httptest.NewRecorder()
	r.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusOK || recGet.Body.String() != string(payload) {
		t.Fatalf("GET fallback = %d %q", recGet.Code, recGet.Body.String())
	}

	// Invalid sha256 rejected (path traversal guard).
	reqBad := httptest.NewRequest(http.MethodGet, "/blobs/v1/demo/not-a-sha", nil)
	recBad := httptest.NewRecorder()
	r.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("bad sha status = %d, want 400", recBad.Code)
	}

	// Missing valid sha returns 404.
	reqMiss := httptest.NewRequest(http.MethodGet, "/blobs/v1/demo/0000000000000000000000000000000000000000000000000000000000000000", nil)
	recMiss := httptest.NewRecorder()
	r.ServeHTTP(recMiss, reqMiss)
	if recMiss.Code != http.StatusNotFound {
		t.Fatalf("missing sha status = %d, want 404", recMiss.Code)
	}

	// Collection stats endpoint responds 200.
	reqStats := httptest.NewRequest(http.MethodGet, "/collections/v1/stats", nil)
	recStats := httptest.NewRecorder()
	r.ServeHTTP(recStats, reqStats)
	if recStats.Code != http.StatusOK {
		t.Fatalf("stats status = %d %s", recStats.Code, recStats.Body.String())
	}

	// Direct OpenBlob read check.
	rc, _, err := svc.OpenBlob(context.Background(), meta.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	got, _ := io.ReadAll(rc)
	if string(got) != string(payload) {
		t.Fatalf("OpenBlob = %q", got)
	}
}
