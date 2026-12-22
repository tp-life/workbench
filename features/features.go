// Package features is the workbench's per-device module switch registry, host capability registry
// and capability route gate.
//
// Multi-device sync policy (explicitly excluded): feature switch overrides are persisted under
// app_settings["features_local"] and are strictly machine-local so each device can independently
// enable or disable modules (a server may hide heavy modules while keeping its synced database up
// to date). They never emit to sync_outbox, are excluded from preferences sync, and are omitted
// from snapshots and full-device backups. Capabilities are runtime state and never persisted.
package features

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/store"
)

// LocalStoreKey is the app_settings row holding this device's switch overrides (never synced).
const LocalStoreKey = "features_local"

// LocalStore persists this device's switch overrides (feature id → enabled).
type LocalStore interface {
	GetLocalFeatures() (map[string]bool, error)
	SaveLocalFeatures(overrides map[string]bool) error
}

// KernelLocal is the LocalStore over a workbench store: plain JSON in app_settings["features_local"],
// written without a sync change.
type KernelLocal struct{ st *store.Store }

// NewKernelLocal returns the default LocalStore for st.
func NewKernelLocal(st *store.Store) *KernelLocal { return &KernelLocal{st: st} }

func (k *KernelLocal) GetLocalFeatures() (map[string]bool, error) {
	out := map[string]bool{}
	raw, ok, err := k.st.GetSetting(LocalStoreKey)
	if err != nil || !ok || raw == "" {
		return out, err
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return map[string]bool{}, err
	}
	if out == nil {
		out = map[string]bool{}
	}
	return out, nil
}

func (k *KernelLocal) SaveLocalFeatures(overrides map[string]bool) error {
	if overrides == nil {
		overrides = map[string]bool{}
	}
	raw, err := json.Marshal(overrides)
	if err != nil {
		return err
	}
	return k.st.SyncPutSetting(LocalStoreKey, string(raw))
}

var (
	ErrNotFound = errors.New("feature not found")
	ErrLocked   = errors.New("feature cannot be disabled")
)

// Feature describes one controllable builtin module.
type Feature struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Group          string   `json:"group"`
	Desc           string   `json:"desc"`
	Locked         bool     `json:"locked"`
	DefaultEnabled bool     `json:"default_enabled"`
	Affects        []string `json:"affects,omitempty"`
	IsNew          bool     `json:"is_new,omitempty"`
	HasWidgets     bool     `json:"has_widgets,omitempty"`
}

// State is the runtime view of a Feature returned by GET /api/features.
type State struct {
	Feature
	Enabled bool `json:"enabled"`
}

// Registry holds the feature catalog, per-device overrides, and bound module lifecycles.
type Registry struct {
	st  LocalStore
	bus *events.Bus

	// OnChange is optionally called after any switch changes (e.g. workspace.Invalidate).
	OnChange func(id string, enabled bool)

	mu         sync.RWMutex
	order      []string
	catalog    map[string]Feature
	overrides  map[string]bool
	lifecycles map[string][]module.Lifecycle
}

// New creates a Registry over the host's feature catalog, backed by st (may be nil in unit tests).
func New(st LocalStore, bus *events.Bus, feats ...Feature) *Registry {
	r := &Registry{
		st:         st,
		bus:        bus,
		order:      make([]string, 0, len(feats)),
		catalog:    make(map[string]Feature, len(feats)),
		overrides:  map[string]bool{},
		lifecycles: map[string][]module.Lifecycle{},
	}
	for _, f := range feats {
		r.order = append(r.order, f.ID)
		r.catalog[f.ID] = f
	}
	if st != nil {
		if saved, err := st.GetLocalFeatures(); err != nil {
			log.Printf("[features] 读取本机模块开关失败: %v", err)
		} else {
			for k, v := range saved {
				if f, ok := r.catalog[k]; ok && !f.Locked {
					r.overrides[k] = v
				}
			}
		}
	}
	return r
}

// ID implements module.Module.
func (r *Registry) ID() string { return "features" }

// Close implements module.Module.
func (r *Registry) Close() error { return nil }

// Manifest implements module.Describer.
func (r *Registry) Manifest() module.Manifest {
	return module.Manifest{ID: r.ID(), Title: "功能模块开关", Kind: module.KindSystem, Enabled: true, State: "ok"}
}

// Add appends features to the catalog (modules contributing their own switches); an existing id is
// replaced in place. Saved overrides for newly added ids are applied.
func (r *Registry) Add(feats ...Feature) {
	if r == nil {
		return
	}
	var saved map[string]bool
	if r.st != nil {
		saved, _ = r.st.GetLocalFeatures()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, f := range feats {
		if _, ok := r.catalog[f.ID]; !ok {
			r.order = append(r.order, f.ID)
		}
		r.catalog[f.ID] = f
		if v, ok := saved[f.ID]; ok && !f.Locked {
			r.overrides[f.ID] = v
		}
	}
}

// Has reports whether id is registered in the feature catalog.
func (r *Registry) Has(id string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.catalog[id]
	return ok
}

// Locked reports whether id cannot be toggled off.
func (r *Registry) Locked(id string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	f, ok := r.catalog[id]
	return ok && f.Locked
}

// Enabled reports whether feature id is enabled on this device.
// Unregistered IDs (system modules, connectors, plugins) default to true.
func (r *Registry) Enabled(id string) bool {
	if r == nil {
		return true
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	f, ok := r.catalog[id]
	if !ok {
		return true
	}
	if f.Locked {
		return true
	}
	if v, ok := r.overrides[id]; ok {
		return v
	}
	return f.DefaultEnabled
}

// List returns the full catalog with resolved enabled state.
func (r *Registry) List() []State {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]State, 0, len(r.order))
	for _, id := range r.order {
		f := r.catalog[id]
		en := f.DefaultEnabled
		if f.Locked {
			en = true
		} else if v, ok := r.overrides[id]; ok {
			en = v
		}
		out = append(out, State{Feature: f, Enabled: en})
	}
	return out
}

// Bind associates a module Lifecycle with feature id. Multiple lifecycles may be bound to one id.
func (r *Registry) Bind(id string, lc module.Lifecycle) {
	if r == nil || lc == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lifecycles[id] = append(r.lifecycles[id], lc)
}

// StartEnabled starts every lifecycle bound to a currently enabled feature.
func (r *Registry) StartEnabled() {
	r.mu.RLock()
	var toStart []module.Lifecycle
	for _, id := range r.order {
		f := r.catalog[id]
		en := f.DefaultEnabled
		if f.Locked {
			en = true
		} else if v, ok := r.overrides[id]; ok {
			en = v
		}
		if en {
			toStart = append(toStart, r.lifecycles[id]...)
		}
	}
	r.mu.RUnlock()
	for _, lc := range toStart {
		lc.Start()
	}
}

// Set toggles feature id, persists to features_local, starts/stops bound lifecycles, and emits features.changed.
func (r *Registry) Set(id string, on bool) error {
	r.mu.Lock()
	f, ok := r.catalog[id]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	if f.Locked {
		r.mu.Unlock()
		return ErrLocked
	}
	prev := f.DefaultEnabled
	if v, exists := r.overrides[id]; exists {
		prev = v
	}
	r.overrides[id] = on
	snapshot := make(map[string]bool, len(r.overrides))
	for k, v := range r.overrides {
		snapshot[k] = v
	}
	lcs := append([]module.Lifecycle(nil), r.lifecycles[id]...)
	cb := r.OnChange
	r.mu.Unlock()

	if r.st != nil {
		if err := r.st.SaveLocalFeatures(snapshot); err != nil {
			// Roll back in-memory override on persistence failure.
			r.mu.Lock()
			r.overrides[id] = prev
			r.mu.Unlock()
			return err
		}
	}

	if prev != on {
		for _, lc := range lcs {
			if on {
				lc.Start()
			} else {
				lc.Stop()
			}
		}
	}
	if cb != nil {
		cb(id, on)
	}
	if r.bus != nil {
		action := "停用"
		if on {
			action = "启用"
		}
		r.bus.Publish(events.Event{
			Type:    events.TypeFeaturesChanged,
			Source:  r.ID(),
			Summary: action + "功能模块：" + f.Title,
		})
	}
	return nil
}

// Gate returns a chi middleware that blocks requests with 409 when feature id is disabled.
func (r *Registry) Gate(id string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if !r.Enabled(id) {
				httpx.WriteJSON(w, http.StatusConflict, map[string]any{
					"error":  "module_disabled",
					"module": id,
				})
				return
			}
			next.ServeHTTP(w, req)
		})
	}
}

// Mount registers GET /api/features and PUT /api/features/{id}.
func (r *Registry) Mount(rt chi.Router) {
	rt.Get("/features", r.handleList)
	rt.Put("/features/{id}", r.handleSet)
}

func (r *Registry) handleList(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, r.List())
}

func (r *Registry) handleSet(w http.ResponseWriter, req *http.Request) {
	id := chi.URLParam(req, "id")
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 4<<10)).Decode(&body); err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式不正确"})
		return
	}
	if err := r.Set(id, body.Enabled); err != nil {
		switch {
		case errors.Is(err, ErrLocked):
			httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": "该模块不可停用"})
		case errors.Is(err, ErrNotFound):
			httpx.WriteJSON(w, http.StatusNotFound, map[string]any{"error": "未知功能模块"})
		default:
			httpx.WriteJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		}
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "enabled": body.Enabled, "features": r.List()})
}
