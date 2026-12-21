// Package syncer defines the business-agnostic multi-device E2EE sync protocol, HLC clock,
// three-way conflict engine, object-storage backend abstraction, and module Adapter contract
// shared by the Workbench Host Kernel and all compiled modules.
package syncer

import (
	"context"
	"encoding/json"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/store"
)

// MaxEntityPayloadBytes guards single-entity size (2 MiB uncompressed) to protect cloud free-tier quotas.
const MaxEntityPayloadBytes = 2 << 20

// ChangeRecord is one entity mutation carried inside a per-device log batch or snapshot.
type ChangeRecord struct {
	EntityType string            `json:"entity_type"`
	EntityID   string            `json:"entity_id"`
	HLC        string            `json:"hlc"`
	BaseHLC    string            `json:"base_hlc,omitempty"`
	FieldHLCs  map[string]string `json:"field_hlcs,omitempty"`
	Hash       string            `json:"hash"`
	Deleted    bool              `json:"deleted,omitempty"`
	Payload    json.RawMessage   `json:"payload,omitempty"`
	DeviceID   string            `json:"device_id,omitempty"`
	DeviceName string            `json:"device_name,omitempty"`
	At         time.Time         `json:"at"`
}

// LogBatch is stored at sync/<module>/logs/<device_id>/<08d>.enc.
type LogBatch struct {
	Version    int            `json:"version"`
	Module     string         `json:"module"`
	DeviceID   string         `json:"device_id"`
	DeviceName string         `json:"device_name"`
	Seq        int64          `json:"seq"`
	CreatedAt  time.Time      `json:"created_at"`
	Records    []ChangeRecord `json:"records"`
}

// ModuleSnapshot is stored at sync/<module>/snapshots/<YYYYMMDDTHHMMSSZ>_<dev>.enc.
type ModuleSnapshot struct {
	Version    int              `json:"version"`
	Module     string           `json:"module"`
	DeviceID   string           `json:"device_id"`
	DeviceName string           `json:"device_name"`
	CreatedAt  time.Time        `json:"created_at"`
	Cursors    map[string]int64 `json:"cursors"` // remote_device_id -> last_seq covered by this snapshot
	Entities   []ChangeRecord   `json:"entities"`
}

// DeviceBackup is stored at backups/<device_id>/<YYYYMMDDTHHMMSSZ>_full.enc.
type DeviceBackup struct {
	Version            int                        `json:"version"`
	DeviceID           string                     `json:"device_id"`
	DeviceName         string                     `json:"device_name"`
	CreatedAt          time.Time                  `json:"created_at"`
	ContentHash        string                     `json:"content_hash"`
	IncludeCredentials bool                       `json:"include_credentials"`
	Modules            map[string][]ChangeRecord  `json:"modules"`
	Extras             map[string]json.RawMessage `json:"extras,omitempty"`
}

// ExportOpts configures adapter exports.
type ExportOpts struct {
	IncludeCredentials bool
	DeviceID           string
	DeviceName         string
}

// ApplyOpts configures remote record application.
type ApplyOpts struct {
	IncludeCredentials bool
	LocalDeviceID      string
	LocalDeviceName    string
	// ApplyMode is "preview" (stage remote changes for the user; PendingPreviewer adapters) or
	// "auto". Restores always use "preview".
	ApplyMode string
	Clock     *Clock
}

// ApplyResult summarizes applying one remote ChangeRecord locally.
type ApplyResult struct {
	Applied      bool
	Deferred     bool // target local process (e.g. per_device Tier 3 connector) is temporarily offline; hold remote cursor
	NeedsPush    bool // merged or local-win result must be pushed in Step 2 (keeps LocalDirty=true across same-round pulls)
	NewHash      string
	NewHLC       string
	NewFieldHLCs map[string]string
	Conflict     *store.SyncConflict
	ExtraPush    []ChangeRecord // e.g., deterministic note conflict copy created locally
	PendingEvent string         // non-empty: remote changes were staged for preview; reported as NoticePending with this Event
	NotifyChange bool           // notify UI that module data changed
}

// ConflictResolver is an optional interface implemented by adapters so the Conflict Center
// can apply a user-chosen snapshot (local or remote, or deletion) and sync the resolution out.
type ConflictResolver interface {
	ApplyConflictPayload(ctx context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts ApplyOpts) error
}

// PartialDeleteGuard is an optional interface implemented by adapters backed by external or
// per-device processes (e.g. Tier 3 dynamic connectors) where an entity absent from ExportAll
// may simply belong to an offline or locally disabled process rather than being deleted locally.
type PartialDeleteGuard interface {
	ConfirmLocalDelete(ctx context.Context, entityType, entityID string) bool
}

// RestoreResult summarizes restoring a full module snapshot.
type RestoreResult struct {
	Restored int
	Skipped  int
	Warnings []string
}

// Adapter plugs one Workbench module into the multi-device sync engine.
type Adapter interface {
	Module() string
	ExportAll(ctx context.Context, opts ExportOpts) ([]ChangeRecord, error)
	ExportEntity(ctx context.Context, entityType, entityID string, opts ExportOpts) (*ChangeRecord, error)
	ApplyRemote(ctx context.Context, rec ChangeRecord, base *store.SyncState, opts ApplyOpts) (ApplyResult, error)
	RestoreSnapshot(ctx context.Context, records []ChangeRecord, opts ApplyOpts) (RestoreResult, error)
}

// Provider is optionally implemented by compiled Go modules that participate in multi-device sync.
type Provider interface {
	SyncAdapter() Adapter
}

// UsageReport summarizes remote bucket storage usage and quota status.
type UsageReport struct {
	TotalBytes   int64            `json:"total_bytes"`
	QuotaBytes   int64            `json:"quota_bytes"`
	Percent      float64          `json:"percent"`
	Warning      bool             `json:"warning"`       // >= 80%
	QuotaBlocked bool             `json:"quota_blocked"` // >= 100% after GC
	ObjectCount  int              `json:"object_count"`
	ByModule     map[string]int64 `json:"by_module"`
	ByBackup     map[string]int64 `json:"by_backup"`
	UpdatedAt    time.Time        `json:"updated_at"`
}

// ModuleSyncStatus reports the latest status of one sync module.
type ModuleSyncStatus struct {
	Module       string     `json:"module"`
	Enabled      bool       `json:"enabled"`
	PendingCount int        `json:"pending_count"`
	LastSyncAt   *time.Time `json:"last_sync_at,omitempty"`
	LastError    string     `json:"last_error,omitempty"`
	Pulled       int        `json:"pulled"`
	Pushed       int        `json:"pushed"`
}

// SyncStatus is returned by GET /api/sync/status.
type SyncStatus struct {
	Configured    bool               `json:"configured"`
	Enabled       bool               `json:"enabled"`
	Running       bool               `json:"running"`
	DeviceID      string             `json:"device_id"`
	DeviceName    string             `json:"device_name"`
	LastSyncAt    *time.Time         `json:"last_sync_at,omitempty"`
	LastError     string             `json:"last_error,omitempty"`
	KeyEpoch      int                `json:"key_epoch"`
	OpenConflicts int                `json:"open_conflicts"`
	Usage         UsageReport        `json:"usage"`
	Modules       []ModuleSyncStatus `json:"modules"`
}

// RunReport summarizes one sync run.
type RunReport struct {
	StartedAt  time.Time            `json:"started_at"`
	FinishedAt time.Time            `json:"finished_at"`
	Modules    map[string]ModuleRun `json:"modules"`
	Usage      UsageReport          `json:"usage"`
	Warnings   []string             `json:"warnings,omitempty"`
	Error      string               `json:"error,omitempty"`
}

// ModuleRun summarizes one module's Pull -> Merge -> Push outcome.
type ModuleRun struct {
	Pulled    int      `json:"pulled"`
	Pushed    int      `json:"pushed"`
	Conflicts int      `json:"conflicts"`
	Compacted bool     `json:"compacted,omitempty"`
	Skipped   []string `json:"skipped,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// SnapshotInfo describes an immutable module snapshot in remote storage.
type SnapshotInfo struct {
	Key       string    `json:"key"`
	Module    string    `json:"module"`
	DeviceID  string    `json:"device_id"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

// BackupInfo describes a full encrypted device backup in remote storage.
type BackupInfo struct {
	Key                string    `json:"key"`
	DeviceID           string    `json:"device_id"`
	DeviceName         string    `json:"device_name,omitempty"`
	Size               int64     `json:"size"`
	CreatedAt          time.Time `json:"created_at"`
	Modules            []string  `json:"modules,omitempty"`
	IncludeCredentials bool      `json:"include_credentials,omitempty"`
}

// GCReport summarizes a space reclamation run.
type GCReport struct {
	DeletedLogs      int         `json:"deleted_logs"`
	DeletedSnapshots int         `json:"deleted_snapshots"`
	DeletedBackups   int         `json:"deleted_backups"`
	FreedBytes       int64       `json:"freed_bytes"`
	Usage            UsageReport `json:"usage"`
}
