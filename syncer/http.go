package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/httpx"
	"github.com/tp-life/dashbord/pkg/workbench/store"

	"github.com/go-chi/chi/v5"
)

// Mount registers all /api/sync/* routes.
func (e *Engine) Mount(r chi.Router) {
	r.Get("/sync/settings", e.handleGetSettings)
	r.Put("/sync/settings", e.handleSaveSettings)
	r.Post("/sync/test", e.handleTest)
	r.Post("/sync/init-passphrase", e.handleInitPassphrase)
	r.Get("/sync/status", e.handleStatus)
	r.Post("/sync/run", e.handleRun)
	r.Get("/sync/conflicts", e.handleListConflicts)
	r.Get("/sync/conflicts/{id}", e.handleGetConflict)
	r.Post("/sync/conflicts/{id}/resolve", e.handleResolveConflict)
	r.Get("/sync/modules", e.handleModules)
	r.Get("/sync/pending/{module}", e.handlePending)
	r.Post("/sync/pending/{module}/apply", e.handlePendingApply)
	r.Post("/sync/pending/{module}/dismiss", e.handlePendingDismiss)
	r.Get("/sync/snapshots", e.handleListSnapshots)
	r.Post("/sync/snapshots/restore", e.handleRestoreSnapshot)
	r.Get("/sync/backups", e.handleListBackups)
	r.Post("/sync/backups", e.handleCreateBackup)
	r.Post("/sync/backups/restore", e.handleRestoreBackup)
	r.Post("/sync/gc", e.handleGC)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(dst); err != nil {
		return fmt.Errorf("请求格式错误: %w", err)
	}
	return nil
}

func (e *Engine) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := e.settings.GetSyncSettings()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, e.encodeSettings(cfg.Redacted()))
}

func (e *Engine) encodeSettings(cfg store.SyncSettings) any {
	if c, ok := e.settings.(SettingsCodec); ok {
		return c.EncodeSyncSettings(cfg)
	}
	return cfg
}

func (e *Engine) decodeSettings(raw []byte) (store.SyncSettings, error) {
	if c, ok := e.settings.(SettingsCodec); ok {
		return c.DecodeSyncSettings(raw)
	}
	var in store.SyncSettings
	err := json.Unmarshal(raw, &in)
	return in, err
}

func (e *Engine) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return
	}
	in, err := e.decodeSettings(raw)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return
	}
	saved, err := e.settings.SaveSyncSettings(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, e.encodeSettings(saved.Redacted()))
}

func (e *Engine) handleModules(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"modules": e.Modules()})
}

func (e *Engine) handleTest(w http.ResponseWriter, r *http.Request) {
	var override *store.SyncSettings
	if r.Body != nil && r.ContentLength != 0 {
		if raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20)); err == nil {
			if in, err := e.decodeSettings(raw); err == nil {
				override = &in
			}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := e.TestConnection(ctx, override)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (e *Engine) handleInitPassphrase(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Passphrase string `json:"passphrase"`
		Rotate     bool   `json:"rotate"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	res, err := e.InitOrVerifyPassphrase(ctx, in.Passphrase, in.Rotate)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (e *Engine) handleStatus(w http.ResponseWriter, r *http.Request) {
	refresh := r.URL.Query().Get("refresh") == "1"
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	st, err := e.Status(ctx, refresh)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, st)
}

func (e *Engine) handleRun(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Modules []string `json:"modules"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	rep, err := e.RunSync(ctx, in.Modules)
	if err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "report": rep})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rep)
}

func (e *Engine) handleListConflicts(w http.ResponseWriter, r *http.Request) {
	onlyOpen := r.URL.Query().Get("all") != "1"
	mod := strings.TrimSpace(r.URL.Query().Get("module"))
	list, err := e.ListConflictsForUI(r.Context(), onlyOpen, mod)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"conflicts": list})
}

func (e *Engine) handleGetConflict(w http.ResponseWriter, r *http.Request) {
	detail, err := e.GetConflictDetailForUI(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("冲突记录不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, detail)
}

func (e *Engine) handleResolveConflict(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action     string `json:"action"`
		DeleteCopy bool   `json:"delete_copy"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
			return
		}
	}
	res, err := e.ResolveConflict(r.Context(), chi.URLParam(r, "id"), in.Action, in.DeleteCopy)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("冲突记录不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// MountPendingRoutes serves one PendingPreviewer module under base (GET base/pending,
// POST base/apply, POST base/dismiss), for hosts that keep module-specific legacy paths.
func (e *Engine) MountPendingRoutes(r chi.Router, base, module string) {
	r.Get(base+"/pending", func(w http.ResponseWriter, r *http.Request) { e.servePending(w, r, module) })
	r.Post(base+"/apply", func(w http.ResponseWriter, r *http.Request) { e.servePendingApply(w, r, module) })
	r.Post(base+"/dismiss", func(w http.ResponseWriter, r *http.Request) { e.servePendingDismiss(w, r, module) })
}

func (e *Engine) previewer(module string) PendingPreviewer {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, _ := e.adapters[module].(PendingPreviewer)
	return p
}

func (e *Engine) handlePending(w http.ResponseWriter, r *http.Request) {
	e.servePending(w, r, chi.URLParam(r, "module"))
}

func (e *Engine) handlePendingApply(w http.ResponseWriter, r *http.Request) {
	e.servePendingApply(w, r, chi.URLParam(r, "module"))
}

func (e *Engine) handlePendingDismiss(w http.ResponseWriter, r *http.Request) {
	e.servePendingDismiss(w, r, chi.URLParam(r, "module"))
}

func (e *Engine) servePending(w http.ResponseWriter, r *http.Request, module string) {
	p := e.previewer(module)
	if p == nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"pending": false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := p.PendingPreview(ctx)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (e *Engine) servePendingApply(w http.ResponseWriter, r *http.Request, module string) {
	p := e.previewer(module)
	if p == nil {
		httpx.WriteErr(w, http.StatusNotFound, fmt.Errorf("没有待应用的「%s」变更", e.ModuleMeta(module).Title))
		return
	}
	var in struct {
		ExpectedDigest string `json:"expected_digest"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := p.ApplyPending(ctx, strings.TrimSpace(in.ExpectedDigest))
	if err != nil {
		if errors.Is(err, ErrPendingPreviewStale) {
			httpx.WriteErr(w, http.StatusConflict, err)
			return
		}
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (e *Engine) servePendingDismiss(w http.ResponseWriter, r *http.Request, module string) {
	if p := e.previewer(module); p != nil {
		if err := p.DismissPending(r.Context()); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (e *Engine) handleListSnapshots(w http.ResponseWriter, r *http.Request) {
	mod := r.URL.Query().Get("module")
	if mod == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请指定模块"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	list, err := e.ListSnapshots(ctx, mod)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"snapshots": list})
}

func (e *Engine) handleRestoreSnapshot(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Module string `json:"module"`
		Key    string `json:"key"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Module == "" || in.Key == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请指定模块和快照"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	res, err := e.RestoreModuleSnapshot(ctx, in.Module, in.Key)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (e *Engine) handleListBackups(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	list, err := e.ListDeviceBackups(ctx)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"backups": list})
}

func (e *Engine) handleCreateBackup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Force bool `json:"force"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	res, err := e.CreateDeviceBackup(ctx, in.Force)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (e *Engine) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key     string   `json:"key"`
		Modules []string `json:"modules"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Key == "" || len(in.Modules) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请指定备份文件与要恢复的模块"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	res, err := e.RestoreDeviceBackup(ctx, in.Key, in.Modules)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "results": res})
}

func (e *Engine) handleGC(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	rep, err := e.ManualGC(ctx)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rep)
}
