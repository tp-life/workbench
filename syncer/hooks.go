package syncer

import (
	"context"
	"errors"
	"sort"

	"github.com/tp-life/workbench/store"
)

// ModuleMeta describes a sync module to the engine and the settings UI.
type ModuleMeta struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Order sorts modules for display (status, settings); ties fall back to ID.
	Order int `json:"order"`
	// Priority orders a run or restore: lower first (e.g. a module holding credentials that other
	// modules reference goes before them). Ties keep the requested order.
	Priority int `json:"priority"`
	// DefaultEnabled pre-selects the module for a device without saved sync settings.
	DefaultEnabled bool `json:"default_enabled"`
	// PerMachine marks configuration that acts on this machine itself (it is never selected when
	// settings are derived for another instance).
	PerMachine bool `json:"per_machine"`
	// BlobChannel marks a module that stores file bodies at blobs/<module>/<sha256>.
	BlobChannel bool `json:"blob_channel,omitempty"`
}

// Describer is optionally implemented by adapters to supply their own ModuleMeta. Metadata set
// with Engine.SetModuleMeta takes precedence.
type Describer interface {
	SyncMeta() ModuleMeta
}

// RefreshEvent is an event published on the bus after remote changes were merged into a module,
// so its pages reload (the "<module>.changed" live-refresh contract).
type RefreshEvent struct {
	Type    string
	Summary string
	Payload any
}

// MetaProvider is optionally implemented by compiled modules (next to Provider) to declare their
// sync module metadata and the refresh events to publish after a merge, so the host needs no
// hand-written per-module tables. App.Register collects it.
type MetaProvider interface {
	SyncMeta() ModuleMeta
	SyncRefreshEvents() []RefreshEvent
}

// PrefProvider is optionally implemented by compiled modules whose portable settings sync inside
// the shared "preferences" module instead of a module of their own. App.Register collects the
// specs (App.PrefSpecs) and adds them to the App's Preferences adapter; hosts running their own
// engine add App.PrefSpecs to theirs. Orders interleave with the host's and the kernel's specs.
type PrefProvider interface {
	PrefSpecs() []PrefEntitySpec
}

// PendingPreviewer is optionally implemented by adapters whose remote changes are staged for the
// user to preview and confirm instead of being applied directly (ApplyOpts.ApplyMode "preview").
// The engine serves it at /api/sync/pending/{module}.
type PendingPreviewer interface {
	PendingPreview(ctx context.Context) (any, error)
	ApplyPending(ctx context.Context, expectedDigest string) (any, error)
	DismissPending(ctx context.Context) error
}

// ErrPendingPreviewStale is returned by ApplyPending when local or staged data changed after the
// preview the user confirmed.
var ErrPendingPreviewStale = errors.New("预览期间本机或待同步配置已变化，已刷新预览，请重新确认应用")

// ConflictCopyDiscarder is optionally implemented by adapters that materialize conflict copies
// (ApplyResult.Conflict.CopyID), so resolving a conflict with delete_copy can discard the copy.
type ConflictCopyDiscarder interface {
	DiscardConflictCopy(ctx context.Context, copyID, deviceName string) error
}

// NoticeKind classifies an engine Notice.
type NoticeKind string

const (
	NoticeStatus        NoticeKind = "status"         // a run finished (Severity ok | warn | error)
	NoticeConflict      NoticeKind = "conflict"       // a conflict was recorded
	NoticePending       NoticeKind = "pending"        // a PendingPreviewer module staged remote changes
	NoticeModuleChanged NoticeKind = "module_changed" // remote data changed a module's local data
)

// Notice is what the engine reports to its host (activity feed, SSE refresh, in-process reloads).
type Notice struct {
	Kind     NoticeKind
	Module   string
	Severity string // info | ok | warn | error
	Summary  string
	Detail   string
	// Event is the adapter's ApplyResult.PendingEvent for NoticePending.
	Event string
}

// SettingsStore persists the device's sync settings.
type SettingsStore interface {
	GetSyncSettings() (store.SyncSettings, error)
	SaveSyncSettings(store.SyncSettings) (store.SyncSettings, error)
}

// SettingsCodec is optionally implemented by a SettingsStore whose HTTP representation differs from
// store.SyncSettings (a host keeping an older JSON shape for its UI). Encode receives redacted settings.
type SettingsCodec interface {
	EncodeSyncSettings(store.SyncSettings) any
	DecodeSyncSettings(raw []byte) (store.SyncSettings, error)
}

// SetModuleMeta registers metadata for a sync module (overrides the adapter's Describer).
func (e *Engine) SetModuleMeta(m ModuleMeta) {
	e.mu.Lock()
	e.meta[m.ID] = m
	e.mu.Unlock()
}

// ModuleMeta returns the metadata for module id (from SetModuleMeta, the adapter, or a default).
func (e *Engine) ModuleMeta(id string) ModuleMeta {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.metaLocked(id)
}

func (e *Engine) metaLocked(id string) ModuleMeta {
	if m, ok := e.meta[id]; ok {
		if m.Title == "" {
			m.Title = id
		}
		return m
	}
	if a, ok := e.adapters[id]; ok {
		if d, ok := a.(Describer); ok {
			m := d.SyncMeta()
			m.ID = id
			if m.Title == "" {
				m.Title = id
			}
			return m
		}
	}
	return ModuleMeta{ID: id, Title: id, Order: 1 << 20}
}

// Modules lists the sync modules (registered adapters plus modules declared with SetModuleMeta) in
// display order.
func (e *Engine) Modules() []ModuleMeta {
	e.mu.Lock()
	seen := make(map[string]bool, len(e.adapters)+len(e.meta))
	out := make([]ModuleMeta, 0, len(e.adapters)+len(e.meta))
	for id := range e.adapters {
		seen[id] = true
		out = append(out, e.metaLocked(id))
	}
	for id := range e.meta {
		if !seen[id] {
			out = append(out, e.metaLocked(id))
		}
	}
	e.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// DefaultModules returns the module selection for a device without saved settings.
func (e *Engine) DefaultModules() map[string]bool {
	out := map[string]bool{}
	for _, m := range e.Modules() {
		if m.DefaultEnabled {
			out[m.ID] = true
		}
	}
	return out
}

// enabledModules lists the selected modules in display order.
func (e *Engine) enabledModules(cfg store.SyncSettings) []string {
	var out []string
	for _, m := range e.Modules() {
		if cfg.ModuleEnabled(m.ID) {
			out = append(out, m.ID)
		}
	}
	return out
}

// prioritize stably orders modules by ModuleMeta.Priority, keeping the requested order otherwise.
func (e *Engine) prioritize(mods []string) []string {
	out := append([]string(nil), mods...)
	e.mu.Lock()
	prio := make(map[string]int, len(out))
	for _, m := range out {
		prio[m] = e.metaLocked(m).Priority
	}
	e.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool { return prio[out[i]] < prio[out[j]] })
	return out
}

func (e *Engine) notify(n Notice) {
	if e.Notify != nil {
		e.Notify(n)
	}
}
