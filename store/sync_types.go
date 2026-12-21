package store

import "time"

// SyncState tracks the per-entity sync baseline for three-way comparison and ping-pong elimination.
// Explicitly excluded from cross-device sync (local sync engine metadata).
type SyncState struct {
	Module     string
	EntityType string
	EntityID   string
	BaseHash   string
	BaseHLC    string
	FieldHLCs  map[string]string
	LocalDirty bool
	LocalHLC   string
	Deleted    bool
	UpdatedAt  time.Time
}

// SyncCursor tracks the latest consumed log sequence per remote device for a module.
// Explicitly excluded from cross-device sync (local sync engine metadata).
type SyncCursor struct {
	Module         string
	RemoteDeviceID string
	LastSeq        int64
	LastSnapshot   string
	UpdatedAt      time.Time
}

// SyncOutboxItem is a pending local change waiting to be pushed.
// Explicitly excluded from cross-device sync (local sync engine metadata).
type SyncOutboxItem struct {
	ID         int64
	Module     string
	EntityType string
	EntityID   string
	HLC        string
	Deleted    bool
	CreatedAt  time.Time
}

// SyncConflict records a conflict item requiring user visibility or resolution.
// Explicitly excluded from cross-device sync (local conflict queue; resolving an item
// writes the chosen entity state which then syncs normally via the module adapter).
type SyncConflict struct {
	ID               string     `json:"id"`
	Module           string     `json:"module"`
	EntityType       string     `json:"entity_type"`
	EntityID         string     `json:"entity_id"`
	CopyID           string     `json:"copy_id,omitempty"`
	Kind             string     `json:"kind,omitempty"`
	Winner           string     `json:"winner,omitempty"`
	Summary          string     `json:"summary"`
	PayloadJSON      string     `json:"payload_json,omitempty"`
	LocalPayload     string     `json:"-"`
	RemotePayload    string     `json:"-"`
	LocalHLC         string     `json:"local_hlc,omitempty"`
	RemoteHLC        string     `json:"remote_hlc,omitempty"`
	RemoteDeviceName string     `json:"remote_device_name,omitempty"`
	Resolved         bool       `json:"resolved"`
	Resolution       string     `json:"resolution,omitempty"`
	ResolvedAt       *time.Time `json:"resolved_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}
