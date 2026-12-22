// Package moduledata implements content-addressed SHA-256 blob storage (`module_blobs`) and
// structured collection statistics for the Workbench Host Kernel.
package moduledata

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/store"
)

const MaxBlobBytes = 32 << 20 // 32 MiB per content-addressed blob

var sha256HexRe = regexp.MustCompile(`^[a-f0-9]{64}$`)

// RemoteBlobStore is an optional encrypted cloud bucket adapter (e.g. R2/S3) injected by the host.
type RemoteBlobStore interface {
	PutEncryptedBlob(ctx context.Context, key string, raw []byte) error
	GetEncryptedBlob(ctx context.Context, key string) ([]byte, error)
}

// Service manages content-addressed blobs under <dataDir>/module-blobs and exposes /api/blobs/v1/*.
type Service struct {
	st      *store.Store
	blobDir string
	Remote  RemoteBlobStore
}

var (
	_ module.Module    = (*Service)(nil)
	_ module.Describer = (*Service)(nil)
)

func New(st *store.Store, dataDir string) *Service {
	// The directory is created on the first PutBlob, so a host that never stores blobs here (or
	// drops the service) leaves no trace in its data directory.
	if dataDir == "" {
		return &Service{st: st}
	}
	return &Service{st: st, blobDir: filepath.Join(dataDir, "module-blobs")}
}

func (s *Service) ID() string   { return "module-data" }
func (s *Service) Close() error { return nil }

func (s *Service) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              s.ID(),
		Title:           "结构化模块数据与 Blob 底座",
		Description:     "Tier 2 FTS5 同步集合统计与 SHA-256 内容寻址 Blob 存储",
		Kind:            module.KindSystem,
		Enabled:         true,
		State:           "ok",
	}
}

func (s *Service) blobPath(sha string) string {
	return filepath.Join(s.blobDir, sha[:2], sha)
}

func remoteKey(sha string) string {
	return "blobs/module_data/" + sha
}

// PutBlob writes content-addressed bytes to local disk and optionally syncs to RemoteBlobStore.
func (s *Service) PutBlob(ctx context.Context, moduleID, mime string, r io.Reader, syncRemote bool) (*store.ModuleBlob, error) {
	if s.blobDir == "" {
		return nil, errors.New("blob storage directory is not configured")
	}
	raw, err := io.ReadAll(io.LimitReader(r, MaxBlobBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxBlobBytes {
		return nil, fmt.Errorf("blob exceeds %d MiB limit", MaxBlobBytes>>20)
	}
	sum := sha256.Sum256(raw)
	sha := hex.EncodeToString(sum[:])
	if strings.TrimSpace(mime) == "" {
		mime = http.DetectContentType(raw)
	}

	dst := s.blobPath(sha)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return nil, err
	}
	if _, err := os.Stat(dst); err != nil {
		tmp := dst + ".tmp"
		if err := os.WriteFile(tmp, raw, 0o600); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
	}

	synced := false
	if syncRemote && s.Remote != nil {
		if err := s.Remote.PutEncryptedBlob(ctx, remoteKey(sha), raw); err == nil {
			synced = true
		}
	}

	meta := store.ModuleBlob{
		SHA256:    sha,
		ModuleID:  moduleID,
		SizeBytes: int64(len(raw)),
		MimeType:  mime,
		Synced:    synced,
	}
	if err := s.st.UpsertModuleBlob(meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

// OpenBlob opens a cached blob on disk, pulling from RemoteBlobStore on miss if available.
func (s *Service) OpenBlob(ctx context.Context, sha string) (io.ReadCloser, *store.ModuleBlob, error) {
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !sha256HexRe.MatchString(sha) {
		return nil, nil, errors.New("invalid sha256 digest")
	}
	meta, _ := s.st.GetModuleBlob(sha)
	p := s.blobPath(sha)
	if f, err := os.Open(p); err == nil {
		return f, meta, nil
	}
	if s.Remote != nil {
		raw, err := s.Remote.GetEncryptedBlob(ctx, remoteKey(sha))
		if err == nil {
			sum := sha256.Sum256(raw)
			if hex.EncodeToString(sum[:]) == sha {
				_ = os.MkdirAll(filepath.Dir(p), 0o700)
				_ = os.WriteFile(p, raw, 0o600)
				return io.NopCloser(bytes.NewReader(raw)), meta, nil
			}
		}
	}
	return nil, nil, store.ErrNotFound
}

func (s *Service) Mount(r chi.Router) {
	r.Get("/collections/v1/stats", func(w http.ResponseWriter, req *http.Request) {
		stats, err := s.st.ListModuleCollectionStats(req.URL.Query().Get("module_id"))
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		if stats == nil {
			stats = []store.ModuleCollectionStat{}
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"collections":        stats,
			"synced_quota_bytes": store.MaxSyncedQuotaBytes,
			"local_quota_bytes":  store.MaxLocalQuotaBytes,
		})
	})

	r.Post("/blobs/v1/{moduleID}", func(w http.ResponseWriter, req *http.Request) {
		modID := strings.TrimSpace(chi.URLParam(req, "moduleID"))
		if modID == "" {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("missing moduleID"))
			return
		}
		syncRemote := req.URL.Query().Get("sync") != "0"
		mime := req.Header.Get("Content-Type")
		meta, err := s.PutBlob(req.Context(), modID, mime, req.Body, syncRemote)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, meta)
	})

	r.Get("/blobs/v1/{moduleID}/{sha}", func(w http.ResponseWriter, req *http.Request) {
		rc, meta, err := s.OpenBlob(req.Context(), chi.URLParam(req, "sha"))
		if errors.Is(err, store.ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, httpx.ErrNotFound)
			return
		}
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		defer rc.Close()
		if meta != nil && meta.MimeType != "" {
			w.Header().Set("Content-Type", meta.MimeType)
		}
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		_, _ = io.Copy(w, rc)
	})
}
