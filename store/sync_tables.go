package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
)

// SyncTables owns the sync engine's local bookkeeping tables (sync_state, sync_outbox,
// sync_cursors, sync_conflicts). It runs no DDL, so a host that keeps its own legacy DDL (flagship
// Dashbord, whose schema fingerprint covers the exact CREATE text) can share the implementation by
// building one over its connection with NewSyncTables.
//
// All rows here are local engine metadata and are never synced themselves.
type SyncTables struct {
	db     *sql.DB
	cipher *crypto.Cipher

	mu       sync.Mutex
	onChange func(module string)
	hlcFn    func() string
	deviceFn func() string
}

// NewSyncTables builds the sync ledger over an existing connection whose sync tables already exist.
func NewSyncTables(db *sql.DB, cipher *crypto.Cipher) *SyncTables {
	return &SyncTables{db: db, cipher: cipher}
}

// SetSyncOutboxHook registers a callback invoked after local user changes enter sync_outbox.
func (t *SyncTables) SetSyncOutboxHook(fn func(module string)) {
	t.mu.Lock()
	t.onChange = fn
	t.mu.Unlock()
}

// SetSyncHLCFunc registers a monotonic HLC generator (wired by syncer.Engine) so local mutations
// receive exact HLC timestamps at edit time instead of wall-clock guesses during Pull.
func (t *SyncTables) SetSyncHLCFunc(fn func() string) {
	t.mu.Lock()
	t.hlcFn = fn
	t.mu.Unlock()
}

// SetDeviceIDFunc supplies this device's sync ID for the fallback HLC used before an engine runs.
func (t *SyncTables) SetDeviceIDFunc(fn func() string) {
	t.mu.Lock()
	t.deviceFn = fn
	t.mu.Unlock()
}

// HLCFunc returns the registered HLC generator, or nil when no engine is wired.
func (t *SyncTables) HLCFunc() func() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.hlcFn
}

// NextSyncHLC returns the HLC for a local change made at now.
func (t *SyncTables) NextSyncHLC(now time.Time) string {
	t.mu.Lock()
	fn, devFn := t.hlcFn, t.deviceFn
	t.mu.Unlock()
	if fn != nil {
		if h := fn(); h != "" {
			return h
		}
	}
	devID := "local"
	if devFn != nil {
		if id := devFn(); id != "" {
			devID = id
		}
	}
	return fmt.Sprintf("%013d-%06d-%s", now.UTC().UnixMilli(), 0, devID)
}

// MaxKnownSyncHLC returns the lexicographically highest HLC stored in sync_state, used to seed
// the sync engine's HLC clock on startup so timestamps remain monotonic across restarts.
func (t *SyncTables) MaxKnownSyncHLC() string {
	var maxBase, maxLocal sql.NullString
	_ = t.db.QueryRow(`SELECT MAX(base_hlc), MAX(local_hlc) FROM sync_state`).Scan(&maxBase, &maxLocal)
	if maxLocal.String > maxBase.String {
		return maxLocal.String
	}
	return maxBase.String
}

// RecordSyncChange records a local user-originated change into sync_outbox and upserts sync_state
// with local_dirty=1 and an exact local_hlc (AGENTS.md §1.2 #1).
// Sync engine merge writes MUST NOT call this method (preventing ping-pong loops).
func (t *SyncTables) RecordSyncChange(module, entityType, entityID string, deleted bool) error {
	if module == "" || entityType == "" || entityID == "" {
		return nil
	}
	now := time.Now().UTC()
	hlc := t.NextSyncHLC(now)
	_, err1 := t.db.Exec(`INSERT INTO sync_outbox (module, entity_type, entity_id, hlc, deleted, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		module, entityType, entityID, hlc, b2i(deleted), now)
	_, err2 := t.db.Exec(`
		INSERT INTO sync_state (module, entity_type, entity_id, base_hash, base_hlc, field_hlcs, local_dirty, local_hlc, deleted, updated_at)
		VALUES (?, ?, ?, '', '', '{}', 1, ?, ?, ?)
		ON CONFLICT(module, entity_type, entity_id) DO UPDATE SET
			local_dirty = 1,
			local_hlc   = excluded.local_hlc,
			deleted     = excluded.deleted,
			updated_at  = excluded.updated_at
	`, module, entityType, entityID, hlc, b2i(deleted), now)

	t.mu.Lock()
	fn := t.onChange
	t.mu.Unlock()
	if fn != nil {
		fn(module)
	}
	return errors.Join(err1, err2)
}

// ListSyncOutbox returns pending outbox items for a module (or all modules when module == "").
func (t *SyncTables) ListSyncOutbox(module string) ([]SyncOutboxItem, error) {
	var rows *sql.Rows
	var err error
	if module == "" {
		rows, err = t.db.Query(`SELECT id, module, entity_type, entity_id, hlc, deleted, created_at FROM sync_outbox ORDER BY id ASC`)
	} else {
		rows, err = t.db.Query(`SELECT id, module, entity_type, entity_id, hlc, deleted, created_at FROM sync_outbox WHERE module=? ORDER BY id ASC`, module)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SyncOutboxItem
	for rows.Next() {
		var it SyncOutboxItem
		var del int
		if err := rows.Scan(&it.ID, &it.Module, &it.EntityType, &it.EntityID, &it.HLC, &del, &it.CreatedAt); err != nil {
			return nil, err
		}
		it.Deleted = del != 0
		out = append(out, it)
	}
	return out, rows.Err()
}

// CountSyncOutbox returns the number of distinct pending entities per module.
func (t *SyncTables) CountSyncOutbox() (map[string]int, error) {
	rows, err := t.db.Query(`SELECT module, COUNT(DISTINCT entity_type || ':' || entity_id) FROM sync_outbox GROUP BY module`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var mod string
		var cnt int
		if err := rows.Scan(&mod, &cnt); err != nil {
			return nil, err
		}
		out[mod] = cnt
	}
	return out, rows.Err()
}

// PendingOutboxCount returns the number of queued sync_outbox rows for module (implements synctest.OutboxInspector).
func (t *SyncTables) PendingOutboxCount(module string) (int, error) {
	var n int
	err := t.db.QueryRow(`SELECT COUNT(1) FROM sync_outbox WHERE module = ?`, module).Scan(&n)
	return n, err
}

// ClearOutbox removes all queued sync_outbox entries for module (or all modules when empty).
func (t *SyncTables) ClearOutbox(module string) error {
	if module == "" {
		_, err := t.db.Exec(`DELETE FROM sync_outbox`)
		return err
	}
	_, err := t.db.Exec(`DELETE FROM sync_outbox WHERE module = ?`, module)
	return err
}

// ClearSyncOutboxUpTo removes outbox records for module with id <= maxID.
func (t *SyncTables) ClearSyncOutboxUpTo(module string, maxID int64) error {
	_, err := t.db.Exec(`DELETE FROM sync_outbox WHERE module=? AND id<=?`, module, maxID)
	return err
}

// ClearSyncOutboxEntity removes pending outbox entries for one specific entity.
func (t *SyncTables) ClearSyncOutboxEntity(module, entityType, entityID string) error {
	_, err := t.db.Exec(`DELETE FROM sync_outbox WHERE module=? AND entity_type=? AND entity_id=?`, module, entityType, entityID)
	return err
}

const syncStateCols = `module, entity_type, entity_id, base_hash, base_hlc, field_hlcs, local_dirty, local_hlc, deleted, updated_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanSyncState(r rowScanner) (SyncState, error) {
	var st SyncState
	var fieldJSON string
	var dirty, del int
	if err := r.Scan(&st.Module, &st.EntityType, &st.EntityID, &st.BaseHash, &st.BaseHLC, &fieldJSON, &dirty, &st.LocalHLC, &del, &st.UpdatedAt); err != nil {
		return st, err
	}
	st.LocalDirty = dirty != 0
	st.Deleted = del != 0
	st.FieldHLCs = map[string]string{}
	if fieldJSON != "" {
		_ = json.Unmarshal([]byte(fieldJSON), &st.FieldHLCs)
	}
	return st, nil
}

// GetSyncState loads the sync baseline for one entity, or (nil, nil) if never synced.
func (t *SyncTables) GetSyncState(module, entityType, entityID string) (*SyncState, error) {
	st, err := scanSyncState(t.db.QueryRow(`SELECT `+syncStateCols+`
		FROM sync_state WHERE module=? AND entity_type=? AND entity_id=?`, module, entityType, entityID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// ListSyncStates returns all sync_state entries for a module.
func (t *SyncTables) ListSyncStates(module string) ([]SyncState, error) {
	rows, err := t.db.Query(`SELECT `+syncStateCols+` FROM sync_state WHERE module=?`, module)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SyncState
	for rows.Next() {
		st, err := scanSyncState(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// UpsertSyncState saves or updates one entity's baseline state.
func (t *SyncTables) UpsertSyncState(st SyncState) error {
	if st.FieldHLCs == nil {
		st.FieldHLCs = map[string]string{}
	}
	rawFields, _ := json.Marshal(st.FieldHLCs)
	now := time.Now().UTC()
	_, err := t.db.Exec(`
		INSERT INTO sync_state (module, entity_type, entity_id, base_hash, base_hlc, field_hlcs, local_dirty, local_hlc, deleted, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(module, entity_type, entity_id) DO UPDATE SET
			base_hash=excluded.base_hash,
			base_hlc=excluded.base_hlc,
			field_hlcs=excluded.field_hlcs,
			local_dirty=excluded.local_dirty,
			local_hlc=excluded.local_hlc,
			deleted=excluded.deleted,
			updated_at=excluded.updated_at
	`, st.Module, st.EntityType, st.EntityID, st.BaseHash, st.BaseHLC, string(rawFields), b2i(st.LocalDirty), st.LocalHLC, b2i(st.Deleted), now)
	return err
}

// BackfillSyncFieldHLCs stores field baselines for an entity that has none yet. It writes nothing when
// the entity changed in the meantime, so a pending local edit is never marked clean.
func (t *SyncTables) BackfillSyncFieldHLCs(st SyncState) {
	raw, err := json.Marshal(st.FieldHLCs)
	if err != nil {
		return
	}
	_, _ = t.db.Exec(`UPDATE sync_state SET field_hlcs=? WHERE module=? AND entity_type=? AND entity_id=? AND base_hash=? AND base_hlc=? AND local_dirty=0`,
		string(raw), st.Module, st.EntityType, st.EntityID, st.BaseHash, st.BaseHLC)
}

// ResetSyncStateForModule clears sync_state, cursors, and outbox for one module (used on full restore).
func (t *SyncTables) ResetSyncStateForModule(module string) error {
	_, _ = t.db.Exec(`DELETE FROM sync_state WHERE module=?`, module)
	_, _ = t.db.Exec(`DELETE FROM sync_cursors WHERE module=?`, module)
	_, _ = t.db.Exec(`DELETE FROM sync_outbox WHERE module=?`, module)
	return nil
}

// GetSyncCursor returns the cursor for (module, remoteDeviceID).
func (t *SyncTables) GetSyncCursor(module, remoteDeviceID string) (SyncCursor, error) {
	var c SyncCursor
	err := t.db.QueryRow(`SELECT module, remote_device_id, last_seq, last_snapshot, updated_at
		FROM sync_cursors WHERE module=? AND remote_device_id=?`, module, remoteDeviceID).
		Scan(&c.Module, &c.RemoteDeviceID, &c.LastSeq, &c.LastSnapshot, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return SyncCursor{Module: module, RemoteDeviceID: remoteDeviceID}, nil
	}
	return c, err
}

// ListSyncCursors returns all cursors for a module.
func (t *SyncTables) ListSyncCursors(module string) ([]SyncCursor, error) {
	rows, err := t.db.Query(`SELECT module, remote_device_id, last_seq, last_snapshot, updated_at FROM sync_cursors WHERE module=?`, module)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SyncCursor
	for rows.Next() {
		var c SyncCursor
		if err := rows.Scan(&c.Module, &c.RemoteDeviceID, &c.LastSeq, &c.LastSnapshot, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpsertSyncCursor updates the cursor for (module, remoteDeviceID).
func (t *SyncTables) UpsertSyncCursor(c SyncCursor) error {
	_, err := t.db.Exec(`
		INSERT INTO sync_cursors (module, remote_device_id, last_seq, last_snapshot, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(module, remote_device_id) DO UPDATE SET
			last_seq=excluded.last_seq,
			last_snapshot=excluded.last_snapshot,
			updated_at=excluded.updated_at
	`, c.Module, c.RemoteDeviceID, c.LastSeq, c.LastSnapshot, time.Now().UTC())
	return err
}

const conflictPayloadEncPrefix = "enc:"

func (t *SyncTables) sealConflictPayload(plain string) string {
	if plain == "" || t.cipher == nil {
		return plain
	}
	enc, err := t.cipher.Encrypt(plain)
	if err != nil {
		return plain
	}
	return conflictPayloadEncPrefix + enc
}

func (t *SyncTables) openConflictPayload(stored string) string {
	if !strings.HasPrefix(stored, conflictPayloadEncPrefix) || t.cipher == nil {
		return stored
	}
	plain, err := t.cipher.Decrypt(strings.TrimPrefix(stored, conflictPayloadEncPrefix))
	if err != nil {
		return ""
	}
	return plain
}

// AddSyncConflict records a new conflict (idempotent by ID). Local/remote payloads are sealed at rest.
// An empty Kind becomes "note_copy" when a materialized copy exists, else "edit_conflict".
func (t *SyncTables) AddSyncConflict(c SyncConflict) error {
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	if c.Kind == "" {
		if c.CopyID != "" {
			c.Kind = "note_copy"
		} else {
			c.Kind = "edit_conflict"
		}
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now().UTC()
	}
	locSealed := t.sealConflictPayload(c.LocalPayload)
	remSealed := t.sealConflictPayload(c.RemotePayload)
	_, err := t.db.Exec(`
		INSERT INTO sync_conflicts (
			id, module, entity_type, entity_id, copy_id, kind, winner, summary,
			payload_json, local_payload, remote_payload, local_hlc, remote_hlc,
			remote_device_name, resolved, resolution, resolved_at, created_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			copy_id=excluded.copy_id,
			kind=excluded.kind,
			winner=excluded.winner,
			summary=excluded.summary,
			payload_json=excluded.payload_json,
			local_payload=excluded.local_payload,
			remote_payload=excluded.remote_payload,
			local_hlc=excluded.local_hlc,
			remote_hlc=excluded.remote_hlc,
			remote_device_name=excluded.remote_device_name,
			resolved=excluded.resolved,
			resolution=excluded.resolution,
			resolved_at=excluded.resolved_at
	`, c.ID, c.Module, c.EntityType, c.EntityID, c.CopyID, c.Kind, c.Winner, c.Summary,
		c.PayloadJSON, locSealed, remSealed, c.LocalHLC, c.RemoteHLC,
		c.RemoteDeviceName, b2i(c.Resolved), c.Resolution, c.ResolvedAt, c.CreatedAt)
	return err
}

const syncConflictCols = `id, module, entity_type, entity_id, copy_id, kind, winner, summary,
		payload_json, local_payload, remote_payload, local_hlc, remote_hlc,
		remote_device_name, resolved, resolution, resolved_at, created_at`

func (t *SyncTables) scanConflict(r rowScanner) (SyncConflict, error) {
	var c SyncConflict
	var res int
	var locEnc, remEnc string
	var resolvedAt sql.NullTime
	if err := r.Scan(
		&c.ID, &c.Module, &c.EntityType, &c.EntityID, &c.CopyID, &c.Kind, &c.Winner, &c.Summary,
		&c.PayloadJSON, &locEnc, &remEnc, &c.LocalHLC, &c.RemoteHLC,
		&c.RemoteDeviceName, &res, &c.Resolution, &resolvedAt, &c.CreatedAt,
	); err != nil {
		return c, err
	}
	c.Resolved = res != 0
	if resolvedAt.Valid {
		ts := resolvedAt.Time.UTC()
		c.ResolvedAt = &ts
	}
	c.LocalPayload = t.openConflictPayload(locEnc)
	c.RemotePayload = t.openConflictPayload(remEnc)
	return c, nil
}

// ListSyncConflicts returns conflicts, optionally filtering to unresolved only.
func (t *SyncTables) ListSyncConflicts(onlyOpen bool) ([]SyncConflict, error) {
	return t.ListSyncConflictsFiltered(onlyOpen, "")
}

// ListSyncConflictsFiltered returns conflicts filtered by open state and optional module.
func (t *SyncTables) ListSyncConflictsFiltered(onlyOpen bool, module string) ([]SyncConflict, error) {
	q := `SELECT ` + syncConflictCols + ` FROM sync_conflicts`
	var conds []string
	var args []any
	if onlyOpen {
		conds = append(conds, `resolved=0`)
	}
	if module != "" {
		conds = append(conds, `module=?`)
		args = append(args, module)
	}
	if len(conds) > 0 {
		q += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	q += ` ORDER BY resolved ASC, created_at DESC LIMIT 200`
	rows, err := t.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SyncConflict{}
	for rows.Next() {
		c, err := t.scanConflict(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ResolveSyncConflict marks a conflict resolved with default "dismiss" resolution.
func (t *SyncTables) ResolveSyncConflict(id string) error {
	return t.ResolveSyncConflictWithAction(id, "dismiss")
}

// ResolveSyncConflictWithAction marks a conflict resolved and records the chosen resolution action.
func (t *SyncTables) ResolveSyncConflictWithAction(id, resolution string) error {
	if resolution == "" {
		resolution = "dismiss"
	}
	res, err := t.db.Exec(`UPDATE sync_conflicts SET resolved=1, resolution=?, resolved_at=? WHERE id=?`, resolution, time.Now().UTC(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetSyncConflict returns one conflict by ID.
func (t *SyncTables) GetSyncConflict(id string) (*SyncConflict, error) {
	c, err := t.scanConflict(t.db.QueryRow(`SELECT `+syncConflictCols+` FROM sync_conflicts WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// FindSyncConflictOrigin looks up the original entity_id for a materialized conflict copy_id.
func (t *SyncTables) FindSyncConflictOrigin(module, entityType, copyID string) (string, error) {
	var orig string
	err := t.db.QueryRow(`SELECT entity_id FROM sync_conflicts WHERE module=? AND entity_type=? AND copy_id=? LIMIT 1`, module, entityType, copyID).Scan(&orig)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return orig, err
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
