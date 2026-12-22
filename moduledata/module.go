// Package moduledata serves the Tier 2 structured synced collections (module_records) and the
// content-addressed encrypted blob store (module_blobs) over HTTP:
//
//   - /api/module-data/v1/{stats,records,blobs}        — Settings Center data explorer (all modules);
//   - /api/collections/v1/stats                        — per-collection usage;
//   - /api/collections/v1/{moduleID}/{collection}[/…]  — a compiled module UI's ctx.collection();
//   - /api/blobs/v1/{moduleID}[/{sha}]                 — a compiled module UI's ctx.blobs.
//
// Plugins and external connectors reach the same handlers through their host routes (package
// extensions, DataRoutes), scoped to their own module_id. Every route family returns one JSON shape:
// list {items, total}, get {exists, record}, put/patch {record}, delete {ok, deleted}, blob {blob}.
package moduledata

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

const MaxBlobBytes = 32 << 20 // 32 MiB per content-addressed blob

var sha256HexRe = regexp.MustCompile(`^[a-f0-9]{64}$`)

// BlobChannelProvider is satisfied by *syncer.Engine (ModuleBlobChannel).
type BlobChannelProvider interface {
	ModuleBlobChannel(ctx context.Context, module string) (syncer.Backend, []byte, error)
}

// Service manages content-addressed blobs under <dataDir>/module-blobs and the records HTTP API.
type Service struct {
	st      *store.Store
	blobDir string
	// Blobs, when set, uploads sealed blob copies to blobs/module_data/<sha256> and pulls missing
	// ones from there (the app sets it to its sync engine).
	Blobs BlobChannelProvider
	// Events receives module_data.changed after local record writes.
	Events *events.Bus
}

var (
	_ module.Module    = (*Service)(nil)
	_ module.Describer = (*Service)(nil)
)

// New returns the service. The blob directory is created on the first stored blob, so a host that
// never stores blobs leaves no trace in its data directory.
func New(st *store.Store, dataDir string) *Service {
	s := &Service{st: st}
	if dataDir != "" {
		s.blobDir = filepath.Join(dataDir, "module-blobs")
	}
	return s
}

func (s *Service) ID() string   { return "module-data" }
func (s *Service) Close() error { return nil }

func (s *Service) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              s.ID(),
		Title:           "结构化模块数据底座",
		Description:     "Tier 2 多端字段级 HLC 同步集合与内容寻址加密 Blob 存储",
		Kind:            module.KindSystem,
		Enabled:         true,
		State:           "ok",
	}
}

// NotifyRecordChanged broadcasts a live-only module_data.changed event so open tabs and
// ctx.db.collection(name).onChange listeners refresh without polling.
func (s *Service) NotifyRecordChanged(r *http.Request, moduleID, collection, recordID string) {
	if s == nil || s.Events == nil {
		return
	}
	origin := ""
	if r != nil {
		origin = r.Header.Get("X-Dashbord-Tab")
	}
	key := collection
	if recordID != "" {
		key = collection + "/" + recordID
	}
	s.Events.Publish(events.Event{
		Type:    events.TypeModuleDataChanged,
		Source:  s.ID(),
		Summary: "更新结构化集合 " + moduleID + "/" + collection,
		Payload: events.PluginChange{ID: moduleID, Keys: []string{key}, Source: "local", Origin: origin},
	})
}

// ---------------------------------------------------------------- blobs

func (s *Service) blobPath(sha string) string {
	return filepath.Join(s.blobDir, sha[:2], sha)
}

func remoteBlobKey(sha string) string {
	return "blobs/" + store.RecordsSyncModule + "/" + sha
}

// PutBlob stores content-addressed bytes locally and, when syncRemote is true and sync is active,
// uploads an AES-256-GCM sealed copy to blobs/module_data/<sha256>.
func (s *Service) PutBlob(ctx context.Context, moduleID, mime string, r io.Reader, syncRemote bool) (*store.ModuleBlob, error) {
	if s.blobDir == "" {
		return nil, errors.New("Blob 存储目录未配置")
	}
	raw, err := io.ReadAll(io.LimitReader(r, MaxBlobBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxBlobBytes {
		return nil, fmt.Errorf("Blob 超过 %d MiB 上限", MaxBlobBytes>>20)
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
	if syncRemote && s.Blobs != nil {
		if be, key, err := s.Blobs.ModuleBlobChannel(ctx, store.RecordsSyncModule); err == nil {
			objKey := remoteBlobKey(sha)
			if _, headErr := be.Head(ctx, objKey); headErr == nil {
				synced = true
			} else if sealed, sealErr := syncer.Seal(key, objKey, raw); sealErr == nil {
				if putErr := be.Put(ctx, objKey, sealed, "application/octet-stream"); putErr == nil {
					synced = true
				}
			}
		}
	}

	meta := store.ModuleBlob{SHA256: sha, ModuleID: moduleID, Size: int64(len(raw)), MIME: mime, Synced: synced}
	if err := s.st.UpsertModuleBlobMeta(meta); err != nil {
		return nil, err
	}
	if stored, err := s.st.GetModuleBlobMeta(sha); err == nil {
		return stored, nil
	}
	return &meta, nil
}

// OpenBlob reads a blob by SHA-256 from local disk, or pulls and verifies it from the encrypted
// sync bucket on a cache miss.
func (s *Service) OpenBlob(ctx context.Context, sha string) ([]byte, string, error) {
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !sha256HexRe.MatchString(sha) {
		return nil, "", errors.New("sha256 格式不合法")
	}
	mime := "application/octet-stream"
	if meta, err := s.st.GetModuleBlobMeta(sha); err == nil && meta.MIME != "" {
		mime = meta.MIME
	}
	if s.blobDir == "" {
		return nil, "", store.ErrNotFound
	}
	dst := s.blobPath(sha)
	if raw, err := os.ReadFile(dst); err == nil {
		return raw, mime, nil
	}
	if s.Blobs != nil {
		if be, key, err := s.Blobs.ModuleBlobChannel(ctx, store.RecordsSyncModule); err == nil {
			objKey := remoteBlobKey(sha)
			if enc, getErr := be.Get(ctx, objKey); getErr == nil {
				plain, openErr := syncer.Open(key, objKey, enc)
				if openErr != nil {
					return nil, "", openErr
				}
				sum := sha256.Sum256(plain)
				if hex.EncodeToString(sum[:]) != sha {
					return nil, "", errors.New("远端 Blob SHA-256 校验失败")
				}
				_ = os.MkdirAll(filepath.Dir(dst), 0o700)
				_ = os.WriteFile(dst, plain, 0o600)
				if mime == "application/octet-stream" {
					mime = http.DetectContentType(plain)
				}
				_ = s.st.UpsertModuleBlobMeta(store.ModuleBlob{SHA256: sha, ModuleID: "synced", Size: int64(len(plain)), MIME: mime, Synced: true})
				return plain, mime, nil
			}
		}
	}
	return nil, "", store.ErrNotFound
}

// HasBlob reports whether a blob exists locally (or remotely when checkRemote is true).
func (s *Service) HasBlob(ctx context.Context, sha string, checkRemote bool) (*store.ModuleBlob, bool) {
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !sha256HexRe.MatchString(sha) {
		return nil, false
	}
	if s.blobDir != "" {
		if st, err := os.Stat(s.blobPath(sha)); err == nil && st.Mode().IsRegular() {
			if meta, err := s.st.GetModuleBlobMeta(sha); err == nil {
				return meta, true
			}
			return &store.ModuleBlob{SHA256: sha, Size: st.Size(), MIME: "application/octet-stream"}, true
		}
	}
	if checkRemote && s.Blobs != nil {
		if be, _, err := s.Blobs.ModuleBlobChannel(ctx, store.RecordsSyncModule); err == nil {
			if info, err := be.Head(ctx, remoteBlobKey(sha)); err == nil {
				return &store.ModuleBlob{SHA256: sha, Size: info.Size, Synced: true}, true
			}
		}
	}
	return nil, false
}

// DeleteBlob removes the local cached copy and metadata row of sha.
func (s *Service) DeleteBlob(sha string) error {
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !sha256HexRe.MatchString(sha) {
		return errors.New("sha256 格式不合法")
	}
	if s.blobDir != "" {
		_ = os.Remove(s.blobPath(sha))
	}
	return s.st.DeleteModuleBlobMeta(sha)
}

// ---------------------------------------------------------------- routes

// Mount registers the panel routes (see the package comment).
func (s *Service) Mount(r chi.Router) {
	admin := func(req *http.Request) (Scope, error) {
		return Scope{
			Owner:        chi.URLParam(req, "moduleId"),
			Collection:   chi.URLParam(req, "collection"),
			RecordID:     chi.URLParam(req, "recordId"),
			WriteSecrets: true,
			MissingIs404: true,
		}, nil
	}
	r.Route("/module-data/v1", func(sub chi.Router) {
		sub.Get("/stats", s.handleStats)
		sub.Get("/records", func(w http.ResponseWriter, req *http.Request) {
			s.writeQuery(w, ParseRecordQueryFromHTTP(req, "", "", false))
		})
		sub.Get("/records/{moduleId}/{collection}/{recordId}", s.RecordGet(admin))
		sub.Put("/records/{moduleId}/{collection}/{recordId}", s.RecordPut(admin))
		sub.Patch("/records/{moduleId}/{collection}/{recordId}", s.RecordPatch(admin))
		sub.Delete("/records/{moduleId}/{collection}/{recordId}", s.RecordDelete(admin))
		sub.Post("/blobs", func(w http.ResponseWriter, req *http.Request) { s.BlobUpload(w, req, "") })
		sub.Get("/blobs/{sha}", func(w http.ResponseWriter, req *http.Request) { s.BlobGet(w, req, chi.URLParam(req, "sha")) })
		sub.Head("/blobs/{sha}", func(w http.ResponseWriter, req *http.Request) { s.BlobHead(w, req, chi.URLParam(req, "sha")) })
		sub.Delete("/blobs/{sha}", func(w http.ResponseWriter, req *http.Request) { s.BlobDelete(w, req, chi.URLParam(req, "sha")) })
	})

	// A compiled module UI's own collections and blobs (ctx.collection / ctx.blobs). Module UIs may
	// write secrets but read back only their key names (secrets_set).
	moduleScope := func(req *http.Request) (Scope, error) {
		return Scope{
			Owner:        chi.URLParam(req, "moduleID"),
			Collection:   chi.URLParam(req, "collection"),
			RecordID:     chi.URLParam(req, "recordID"),
			WriteSecrets: true,
		}, nil
	}
	r.Get("/collections/v1/stats", s.handleCollectionStats)
	r.Route("/collections/v1/{moduleID}/{collection}", func(sub chi.Router) {
		sub.Get("/", s.RecordQuery(moduleScope))
		sub.Get("/{recordID}", s.RecordGet(moduleScope))
		sub.Put("/{recordID}", s.RecordPut(moduleScope))
		sub.Patch("/{recordID}", s.RecordPatch(moduleScope))
		sub.Delete("/{recordID}", s.RecordDelete(moduleScope))
	})
	r.Route("/blobs/v1/{moduleID}", func(sub chi.Router) {
		sub.Post("/", func(w http.ResponseWriter, req *http.Request) { s.BlobUpload(w, req, chi.URLParam(req, "moduleID")) })
		sub.Get("/{sha}", func(w http.ResponseWriter, req *http.Request) { s.BlobGet(w, req, chi.URLParam(req, "sha")) })
		sub.Head("/{sha}", func(w http.ResponseWriter, req *http.Request) { s.BlobHead(w, req, chi.URLParam(req, "sha")) })
	})
}

func (s *Service) handleStats(w http.ResponseWriter, _ *http.Request) {
	summaries, err := s.st.ModuleRecordsStats()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"summaries":          summaries,
		"synced_quota_bytes": store.ModuleRecordMaxSyncedQuota,
		"local_quota_bytes":  store.ModuleRecordMaxLocalQuota,
		"doc_max_bytes":      store.ModuleRecordMaxDocBytes,
	})
}

// handleCollectionStats lists per-collection usage, optionally for one module (?module_id=).
func (s *Service) handleCollectionStats(w http.ResponseWriter, r *http.Request) {
	summaries, err := s.st.ModuleRecordsStats()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	only := strings.TrimSpace(r.URL.Query().Get("module_id"))
	cols := []store.ModuleCollectionStat{}
	for _, sum := range summaries {
		if only == "" || sum.ModuleID == only {
			cols = append(cols, sum.Collections...)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"collections":        cols,
		"synced_quota_bytes": store.ModuleRecordMaxSyncedQuota,
		"local_quota_bytes":  store.ModuleRecordMaxLocalQuota,
	})
}

// ParseRecordQueryFromHTTP reads a records query from the URL (module_id / collection unless
// forced, idx_str_1, idx_str_2, num_1_min, num_1_max, q, order_by, limit, offset).
func ParseRecordQueryFromHTTP(r *http.Request, forcedModuleID, forcedCollection string, reveal bool) store.ModuleRecordQuery {
	q := r.URL.Query()
	modID := forcedModuleID
	if modID == "" {
		modID = strings.TrimSpace(q.Get("module_id"))
	}
	col := forcedCollection
	if col == "" {
		col = strings.TrimSpace(q.Get("collection"))
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	var minPtr, maxPtr *float64
	if v, err := strconv.ParseFloat(strings.TrimSpace(q.Get("num_1_min")), 64); err == nil {
		minPtr = &v
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(q.Get("num_1_max")), 64); err == nil {
		maxPtr = &v
	}
	return store.ModuleRecordQuery{
		ModuleID: modID, Collection: col,
		IdxStr1: q.Get("idx_str_1"), IdxStr2: q.Get("idx_str_2"),
		Num1Min: minPtr, Num1Max: maxPtr,
		Search: q.Get("q"), OrderBy: q.Get("order_by"),
		Limit: limit, Offset: offset, Reveal: reveal,
	}
}

// Scope says whose records a request touches and what it may do with secrets.
type Scope struct {
	Owner, Collection, RecordID string
	// WriteSecrets allows storing or clearing secrets; RevealSecrets returns their values.
	WriteSecrets, RevealSecrets bool
	// MissingIs404 answers GET of a missing record with 404 {error} and an existing one with
	// {record} (the /module-data/v1 admin API); otherwise GET answers {exists, record}.
	MissingIs404 bool
}

// ScopeFunc resolves a request's Scope; an error answers 400.
type ScopeFunc func(r *http.Request) (Scope, error)

func (s *Service) scope(w http.ResponseWriter, r *http.Request, fn ScopeFunc, needID bool) (Scope, bool) {
	sc, err := fn(r)
	if err == nil && (sc.Owner == "" || sc.Collection == "" || (needID && sc.RecordID == "")) {
		err = errors.New("路径参数不合法")
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return sc, false
	}
	return sc, true
}

func (s *Service) writeQuery(w http.ResponseWriter, q store.ModuleRecordQuery) {
	items, total, err := s.st.QueryModuleRecords(q)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func writeRecordErr(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	if errors.Is(err, store.ErrModuleRecordQuota) || errors.Is(err, store.ErrModuleRecordTooLarge) {
		code = http.StatusRequestEntityTooLarge
	}
	httpx.WriteErr(w, code, err)
}

// RecordQuery lists a scope's collection: {items, total}.
func (s *Service) RecordQuery(fn ScopeFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sc, ok := s.scope(w, r, fn, false)
		if !ok {
			return
		}
		s.writeQuery(w, ParseRecordQueryFromHTTP(r, sc.Owner, sc.Collection, sc.RevealSecrets))
	}
}

// RecordGet returns {exists, record}.
func (s *Service) RecordGet(fn ScopeFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sc, ok := s.scope(w, r, fn, true)
		if !ok {
			return
		}
		rec, err := s.st.GetModuleRecord(sc.Owner, sc.Collection, sc.RecordID, sc.RevealSecrets)
		if errors.Is(err, store.ErrNotFound) {
			if sc.MissingIs404 {
				httpx.WriteErr(w, http.StatusNotFound, errors.New("结构化记录不存在"))
				return
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"exists": false, "record": nil})
			return
		}
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		if sc.MissingIs404 {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"record": rec})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"exists": true, "record": rec})
	}
}

// RecordPut creates or replaces a record from {data, secrets?, idx_str_1?, …, local_only?}: {record}.
func (s *Service) RecordPut(fn ScopeFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sc, ok := s.scope(w, r, fn, true)
		if !ok {
			return
		}
		var in store.ModuleRecordInput
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, store.ModuleRecordMaxDocBytes+64<<10)).Decode(&in); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求 JSON 格式错误"))
			return
		}
		if len(in.Secrets) > 0 && !sc.WriteSecrets {
			httpx.WriteErr(w, http.StatusForbidden, errors.New("未获得 storage:secret 权限，不能保存加密字段"))
			return
		}
		in.ModuleID, in.Collection, in.ID = sc.Owner, sc.Collection, sc.RecordID
		rec, err := s.st.PutModuleRecord(in, sc.RevealSecrets)
		if err != nil {
			writeRecordErr(w, err)
			return
		}
		s.NotifyRecordChanged(r, sc.Owner, sc.Collection, sc.RecordID)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"record": rec})
	}
}

// RecordPatch merges {patch, secrets?, clear_secrets?, idx_str_1?, …} into a record: {record}.
func (s *Service) RecordPatch(fn ScopeFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sc, ok := s.scope(w, r, fn, true)
		if !ok {
			return
		}
		var in store.ModuleRecordPatch
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, store.ModuleRecordMaxDocBytes+64<<10)).Decode(&in); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求 JSON 格式错误"))
			return
		}
		if (len(in.Secrets) > 0 || len(in.ClearSecrets) > 0) && !sc.WriteSecrets {
			httpx.WriteErr(w, http.StatusForbidden, errors.New("未获得 storage:secret 权限，不能修改加密字段"))
			return
		}
		in.ModuleID, in.Collection, in.ID = sc.Owner, sc.Collection, sc.RecordID
		rec, err := s.st.PatchModuleRecord(in, sc.RevealSecrets)
		if err != nil {
			writeRecordErr(w, err)
			return
		}
		s.NotifyRecordChanged(r, sc.Owner, sc.Collection, sc.RecordID)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"record": rec})
	}
}

// RecordDelete removes a record: {ok, deleted}.
func (s *Service) RecordDelete(fn ScopeFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sc, ok := s.scope(w, r, fn, true)
		if !ok {
			return
		}
		deleted, err := s.st.DeleteModuleRecord(sc.Owner, sc.Collection, sc.RecordID)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		if deleted {
			s.NotifyRecordChanged(r, sc.Owner, sc.Collection, sc.RecordID)
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
	}
}

// BlobUpload stores a blob from a raw body (Content-Type = MIME, ?sync=0 keeps it local) or from
// JSON {module_id?, mime, data_base64, sync?}: {blob}. forcedModuleID, when set, owns the blob.
func (s *Service) BlobUpload(w http.ResponseWriter, r *http.Request, forcedModuleID string) {
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		var in struct {
			ModuleID   string `json:"module_id"`
			MIME       string `json:"mime"`
			DataBase64 string `json:"data_base64"`
			Sync       *bool  `json:"sync"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, (MaxBlobBytes*4)/3+4096)).Decode(&in); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("Blob JSON 格式错误"))
			return
		}
		raw, err := base64.StdEncoding.DecodeString(in.DataBase64)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("data_base64 解码失败"))
			return
		}
		modID := forcedModuleID
		if modID == "" {
			modID = strings.TrimSpace(in.ModuleID)
		}
		if modID == "" {
			modID = "panel"
		}
		blob, err := s.PutBlob(r.Context(), modID, in.MIME, bytes.NewReader(raw), in.Sync == nil || *in.Sync)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"blob": blob})
		return
	}
	modID := forcedModuleID
	if modID == "" {
		modID = strings.TrimSpace(r.URL.Query().Get("module_id"))
	}
	if modID == "" {
		modID = "panel"
	}
	syncRemote := r.URL.Query().Get("sync") != "0" && r.URL.Query().Get("sync") != "false"
	blob, err := s.PutBlob(r.Context(), modID, r.Header.Get("Content-Type"), http.MaxBytesReader(w, r.Body, MaxBlobBytes+1024), syncRemote)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"blob": blob})
}

// BlobGet streams a blob with immutable cache headers (and a sandbox CSP, as blobs are user data).
func (s *Service) BlobGet(w http.ResponseWriter, r *http.Request, sha string) {
	raw, mime, err := s.OpenBlob(r.Context(), sha)
	if errors.Is(err, store.ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("Blob 不存在"))
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Content-Length", strconv.Itoa(len(raw)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(raw)
	}
}

// BlobHead answers whether a blob exists (?remote=1 also checks the sync bucket).
func (s *Service) BlobHead(w http.ResponseWriter, r *http.Request, sha string) {
	meta, ok := s.HasBlob(r.Context(), sha, r.URL.Query().Get("remote") == "1")
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if meta.MIME != "" {
		w.Header().Set("Content-Type", meta.MIME)
	}
	w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
	w.WriteHeader(http.StatusOK)
}

// BlobDelete removes a blob's local copy: {ok}.
func (s *Service) BlobDelete(w http.ResponseWriter, _ *http.Request, sha string) {
	if err := s.DeleteBlob(sha); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}
