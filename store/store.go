// Package store implements the pure Workbench Kernel SQLite store and the split-schema migration
// engine. The kernel manages only its 11 business-agnostic system tables (tracked in PRAGMA
// user_version), while each registered Go module manages its own "<module_id>_*" tables tracked
// independently in _module_schema_versions.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	_ "modernc.org/sqlite"
)

// KernelSchemaVersion is the schema version of the pure Workbench Kernel tables.
const KernelSchemaVersion = 1

var (
	ErrSchemaTooNew       = errors.New("database kernel schema was migrated by a newer application version")
	ErrModuleSchemaTooNew = errors.New("module schema in database is newer than this binary supports")
	ErrNamespaceViolation = errors.New("module migration created table outside its <module_id>_ namespace")
	ErrNotFound           = errors.New("not_found")
)

// SyncNamespaceUUID matches flagship Dashbord's canonical UUIDv5 namespace so natural-key
// EntityIDs are 100% identical across standalone Workbench apps and flagship Dashbord.
var SyncNamespaceUUID = uuid.MustParse("7c6b9b42-9c83-4e54-8a11-3d21a8e5f102")

// SyncDeterministicUUID5 produces a canonical natural-key entity ID for sync_outbox / sync_state,
// joining parts with NUL bytes identically to internal/store.SyncDeterministicUUID5.
func SyncDeterministicUUID5(parts ...string) string {
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			b.WriteByte(0)
		}
		b.WriteString(p)
	}
	return uuid.NewSHA1(SyncNamespaceUUID, []byte(b.String())).String()
}

type WorkbenchLayout struct {
	Order  []string       `json:"order"`
	Hidden []string       `json:"hidden"`
	Spans  map[string]int `json:"spans,omitempty"`
	Side   []string       `json:"side,omitempty"`
}

type PanelSettings struct {
	PasswordHash string            `json:"-"`
	HasPassword  bool              `json:"has_password"`
	Preferences  map[string]string `json:"preferences"`
}

type ActivityItem struct {
	ID        int64     `json:"id"`
	Type      string    `json:"type"`
	Source    string    `json:"source"`
	Severity  string    `json:"severity"`
	Summary   string    `json:"summary"`
	Detail    string    `json:"detail,omitempty"`
	LinkJSON  string    `json:"link_json,omitempty"`
	Read      bool      `json:"read"`
	CreatedAt time.Time `json:"created_at"`
}

type Store struct {
	db              *sql.DB
	cacheDB         *sql.DB
	cipher          *crypto.Cipher
	borrowed        bool
	skipKernelUV    bool
	settingsEncOnly bool
	syncHook        func(mod, entityType, entityID string, deleted bool) error
	beforeMigrate   func(moduleID string, db *sql.DB) error

	hasFTS5     bool
	recIDCol    string
	recBodyCol  string
	recHLCCol   string
	ftsBodyCol  string
	blobSizeCol string
	blobMimeCol string
}

// WrapOption configures a Store created via Wrap over a host-owned SQLite connection.
type WrapOption func(*Store)

// WithCacheDB attaches an optional non-synced cache database (e.g. flagship cache.db).
// Modules calling CacheDB() receive this handle when set, or fall back to the main DB.
func WithCacheDB(db *sql.DB) WrapOption {
	return func(s *Store) { s.cacheDB = db }
}

// WithSyncHook delegates RecordSyncChange to a host-provided hook (e.g. internal/store.Store)
// so wrapped modules share the host's sync outbox writer and live-sync wakeups.
func WithSyncHook(fn func(mod, entityType, entityID string, deleted bool) error) WrapOption {
	return func(s *Store) { s.syncHook = fn }
}

// WithBeforeMigrate registers a hook executed right before MigrateModule inspects or runs
// migrations for moduleID (used to migrate legacy monolithic tables into <module_id>_* namespaces).
func WithBeforeMigrate(fn func(moduleID string, db *sql.DB) error) WrapOption {
	return func(s *Store) { s.beforeMigrate = fn }
}

// WithSkipKernelUserVersion prevents migrateKernel from validating or modifying PRAGMA user_version
// when wrapping a host-managed legacy SQLite database.
func WithSkipKernelUserVersion() WrapOption {
	return func(s *Store) { s.skipKernelUV = true }
}

// Wrap builds a Workbench Store over an existing host-owned *sql.DB without opening a second
// SQLite connection. Closing a wrapped Store does NOT close the underlying *sql.DB.
func Wrap(db *sql.DB, cipher *crypto.Cipher, opts ...WrapOption) (*Store, error) {
	if db == nil {
		return nil, errors.New("workbench/store: nil db")
	}
	st := &Store{
		db:          db,
		cipher:      cipher,
		borrowed:    true,
		recIDCol:    "record_id",
		recBodyCol:  "body_json",
		recHLCCol:   "field_hlcs",
		ftsBodyCol:  "search_text",
		blobSizeCol: "size_bytes",
		blobMimeCol: "mime_type",
	}
	for _, opt := range opts {
		if opt != nil {
			opt(st)
		}
	}
	if err := st.migrateKernel(); err != nil {
		return nil, err
	}
	return st, nil
}

func Open(dbPath string, cipher *crypto.Cipher) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	dsn := dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	st := &Store{
		db:          db,
		cipher:      cipher,
		recIDCol:    "record_id",
		recBodyCol:  "body_json",
		recHLCCol:   "field_hlcs",
		ftsBodyCol:  "search_text",
		blobSizeCol: "size_bytes",
		blobMimeCol: "mime_type",
	}
	if err := st.migrateKernel(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return st, nil
}

func (s *Store) DB() *sql.DB { return s.db }

// CacheDB returns the host's non-synced cache database if configured, falling back to the main DB.
func (s *Store) CacheDB() *sql.DB {
	if s.cacheDB != nil {
		return s.cacheDB
	}
	return s.db
}

func (s *Store) Cipher() *crypto.Cipher { return s.cipher }

func (s *Store) SetBeforeMigrate(fn func(moduleID string, db *sql.DB) error) {
	s.beforeMigrate = fn
}

func (s *Store) SetSyncHook(fn func(mod, entityType, entityID string, deleted bool) error) {
	s.syncHook = fn
}

func (s *Store) Close() error {
	if s.borrowed || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) tableColumns(table string) map[string]bool {
	cols := map[string]bool{}
	rows, err := s.db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return cols
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err == nil {
			cols[name] = true
		}
	}
	return cols
}

func (s *Store) isLegacyDashbordDB() bool {
	var cnt int
	_ = s.db.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type = 'table' AND name IN ('notes', 'kv', 'todos', 'projects')`).Scan(&cnt)
	return cnt > 0
}

func (s *Store) migrateKernel() error {
	var uv int
	if !s.skipKernelUV {
		if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil {
			return fmt.Errorf("read PRAGMA user_version: %w", err)
		}
		// Legacy flagship dashbord.db compatibility: Dashbord tracks its own monolithic schema version
		// in PRAGMA user_version alongside legacy tables (`notes`, `kv`, `todos`, `projects`).
		if uv > KernelSchemaVersion && !s.isLegacyDashbordDB() {
			return fmt.Errorf("%w (db=%d, supported=%d)", ErrSchemaTooNew, uv, KernelSchemaVersion)
		}
	}

	const kernelDDL = `
CREATE TABLE IF NOT EXISTS _module_schema_versions (
    module_id   TEXT PRIMARY KEY,
    version     INTEGER NOT NULL,
    updated_at  DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS app_settings (
    key         TEXT PRIMARY KEY,
    value       TEXT NOT NULL DEFAULT '',
    sealed      BLOB,
    updated_at  DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS api_tokens (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    token_hash  TEXT NOT NULL UNIQUE,
    scopes_json TEXT NOT NULL DEFAULT '[]',
    created_at  DATETIME NOT NULL,
    last_used   DATETIME
);

CREATE TABLE IF NOT EXISTS idempotency_keys (
    key         TEXT PRIMARY KEY,
    status_code INTEGER NOT NULL,
    body_json   TEXT NOT NULL,
    created_at  DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS activity_events (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    type        TEXT NOT NULL,
    source      TEXT NOT NULL,
    severity    TEXT NOT NULL DEFAULT 'info',
    summary     TEXT NOT NULL,
    detail      TEXT NOT NULL DEFAULT '',
    link_json   TEXT NOT NULL DEFAULT '',
    is_read     INTEGER NOT NULL DEFAULT 0,
    created_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_activity_created ON activity_events(created_at DESC);

CREATE TABLE IF NOT EXISTS sync_state (
    module      TEXT NOT NULL,
    entity_type TEXT NOT NULL,
    entity_id   TEXT NOT NULL,
    base_hlc    TEXT NOT NULL DEFAULT '',
    base_hash   TEXT NOT NULL DEFAULT '',
    field_hlcs  TEXT NOT NULL DEFAULT '{}',
    local_dirty INTEGER NOT NULL DEFAULT 0,
    local_hlc   TEXT NOT NULL DEFAULT '',
    deleted     INTEGER NOT NULL DEFAULT 0,
    updated_at  DATETIME NOT NULL,
    PRIMARY KEY (module, entity_type, entity_id)
);

CREATE TABLE IF NOT EXISTS sync_outbox (
    module      TEXT NOT NULL,
    entity_type TEXT NOT NULL,
    entity_id   TEXT NOT NULL,
    deleted     INTEGER NOT NULL DEFAULT 0,
    queued_at   DATETIME NOT NULL,
    PRIMARY KEY (module, entity_type, entity_id)
);

CREATE TABLE IF NOT EXISTS sync_conflicts (
    id          TEXT PRIMARY KEY,
    module      TEXT NOT NULL,
    entity_type TEXT NOT NULL,
    entity_id   TEXT NOT NULL,
    copy_id     TEXT NOT NULL DEFAULT '',
    local_json  TEXT NOT NULL,
    remote_json TEXT NOT NULL,
    created_at  DATETIME NOT NULL,
    resolved_at DATETIME
);

CREATE TABLE IF NOT EXISTS plugins (
    id                  TEXT PRIMARY KEY,
    name                TEXT NOT NULL,
    version             TEXT NOT NULL,
    description         TEXT NOT NULL DEFAULT '',
    author              TEXT NOT NULL DEFAULT '',
    source              TEXT NOT NULL DEFAULT 'local',
    repo                TEXT NOT NULL DEFAULT '',
    ref                 TEXT NOT NULL DEFAULT '',
    dev_path            TEXT NOT NULL DEFAULT '',
    enabled             INTEGER NOT NULL DEFAULT 1,
    manifest_json       TEXT NOT NULL,
    granted_perms       TEXT NOT NULL DEFAULT '[]',
    granted_caps        TEXT NOT NULL DEFAULT '[]',
    granted_hosts       TEXT NOT NULL DEFAULT '[]',
    allow_local_network INTEGER NOT NULL DEFAULT 0,
    installed_at        DATETIME NOT NULL,
    updated_at          DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS plugin_kv (
    plugin_id   TEXT NOT NULL,
    key         TEXT NOT NULL,
    value_json  TEXT NOT NULL DEFAULT '',
    sealed      TEXT NOT NULL DEFAULT '',
    secret      INTEGER NOT NULL DEFAULT 0,
    local_only  INTEGER NOT NULL DEFAULT 0,
    updated_at  DATETIME NOT NULL,
    PRIMARY KEY (plugin_id, key)
);

CREATE TABLE IF NOT EXISTS dynamic_connectors (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    base_url      TEXT NOT NULL,
    sync_mode     TEXT NOT NULL DEFAULT 'per_device',
    enabled       INTEGER NOT NULL DEFAULT 1,
    manifest_json TEXT NOT NULL DEFAULT '{}',
    granted_perms TEXT NOT NULL DEFAULT '[]',
    granted_caps  TEXT NOT NULL DEFAULT '[]',
    sealed_auth   TEXT NOT NULL DEFAULT '',
    updated_at    DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS module_records (
    module_id     TEXT NOT NULL,
    collection    TEXT NOT NULL,
    record_id     TEXT NOT NULL,
    body_json     TEXT NOT NULL DEFAULT '{}',
    sealed_secret TEXT NOT NULL DEFAULT '',
    field_hlcs    TEXT NOT NULL DEFAULT '{}',
    idx_str_1     TEXT NOT NULL DEFAULT '',
    idx_str_2     TEXT NOT NULL DEFAULT '',
    idx_num_1     REAL NOT NULL DEFAULT 0,
    search_text   TEXT NOT NULL DEFAULT '',
    local_only    INTEGER NOT NULL DEFAULT 0,
    created_at    DATETIME NOT NULL,
    updated_at    DATETIME NOT NULL,
    PRIMARY KEY (module_id, collection, record_id)
);
CREATE INDEX IF NOT EXISTS idx_mod_rec_s1 ON module_records(module_id, collection, idx_str_1, idx_num_1 DESC);
CREATE INDEX IF NOT EXISTS idx_mod_rec_s2 ON module_records(module_id, collection, idx_str_2, updated_at DESC);

CREATE TABLE IF NOT EXISTS module_blobs (
    sha256     TEXT PRIMARY KEY,
    module_id  TEXT NOT NULL,
    size_bytes INTEGER NOT NULL,
    mime_type  TEXT NOT NULL DEFAULT 'application/octet-stream',
    synced     INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mod_blobs_mod ON module_blobs(module_id, created_at DESC);
`
	if _, err := s.db.Exec(kernelDDL); err != nil {
		return fmt.Errorf("migrate kernel tables: %w", err)
	}

	// Detect existing Dashbord flagship column names if opened against an upgraded dashbord.db.
	setCols := s.tableColumns("app_settings")
	if setCols["value_enc"] && !setCols["value"] {
		s.settingsEncOnly = true
	}
	recCols := s.tableColumns("module_records")
	if recCols["id"] && !recCols["record_id"] {
		s.recIDCol = "id"
	}
	if recCols["data_json"] && !recCols["body_json"] {
		s.recBodyCol = "data_json"
	}
	if recCols["field_hlcs_json"] && !recCols["field_hlcs"] {
		s.recHLCCol = "field_hlcs_json"
	}
	blobCols := s.tableColumns("module_blobs")
	if blobCols["size"] && !blobCols["size_bytes"] {
		s.blobSizeCol = "size"
	}
	if blobCols["mime"] && !blobCols["mime_type"] {
		s.blobMimeCol = "mime"
	}

	// Idempotent column & FTS5 upgrade for existing v1 databases.
	_, _ = s.db.Exec(`ALTER TABLE module_records ADD COLUMN search_text TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE sync_state ADD COLUMN local_hlc TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE sync_conflicts ADD COLUMN copy_id TEXT NOT NULL DEFAULT ''`)
	ftsCols := s.tableColumns("module_records_fts")
	if ftsCols["search_body"] && !ftsCols["search_text"] {
		s.ftsBodyCol = "search_body"
		s.hasFTS5 = true
	} else if _, ftsErr := s.db.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS module_records_fts USING fts5(module_id UNINDEXED, collection UNINDEXED, record_id UNINDEXED, search_text)`); ftsErr == nil {
		s.hasFTS5 = true
	}
	if !s.skipKernelUV && uv < KernelSchemaVersion {
		if _, err := s.db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, KernelSchemaVersion)); err != nil {
			return fmt.Errorf("set kernel user_version: %w", err)
		}
	}
	return nil
}

// MigrateModule applies pending migrations for a module and enforces per-module downgrade safety
// and "<module_id>_" table namespace isolation.
func (s *Store) MigrateModule(moduleID string, migrations []module.Migration) error {
	if s.beforeMigrate != nil {
		if err := s.beforeMigrate(moduleID, s.db); err != nil {
			return fmt.Errorf("beforeMigrate(%s): %w", moduleID, err)
		}
	}
	if len(migrations) == 0 {
		return nil
	}
	prefix := strings.ReplaceAll(moduleID, "-", "_") + "_"
	altPrefix := moduleID + "_"
	singularPrefix := ""
	if strings.HasSuffix(moduleID, "s") && len(moduleID) > 2 {
		singularPrefix = strings.ReplaceAll(strings.TrimSuffix(moduleID, "s"), "-", "_") + "_"
	}

	var current int
	err := s.db.QueryRow(`SELECT version FROM _module_schema_versions WHERE module_id = ?`, moduleID).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read module schema version (%s): %w", moduleID, err)
	}

	maxVer := 0
	for _, m := range migrations {
		if m.Version > maxVer {
			maxVer = m.Version
		}
	}
	if current > maxVer {
		return fmt.Errorf("%w: module %s db=%d > binary=%d", ErrModuleSchemaTooNew, moduleID, current, maxVer)
	}

	beforeTables, err := s.listUserTables()
	if err != nil {
		return err
	}
	legacy := map[string]bool{}
	for _, m := range migrations {
		for _, t := range m.LegacyTables {
			legacy[t] = true
		}
	}

	for _, m := range migrations {
		if m.Version <= current {
			continue
		}
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if strings.TrimSpace(m.UpSQL) != "" {
			if _, err := tx.Exec(m.UpSQL); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("module %s migration v%d sql: %w", moduleID, m.Version, err)
			}
		}
		if m.UpFunc != nil {
			if err := m.UpFunc(tx); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("module %s migration v%d func: %w", moduleID, m.Version, err)
			}
		}
		_, err = tx.Exec(`
			INSERT INTO _module_schema_versions(module_id, version, updated_at)
			VALUES (?, ?, ?)
			ON CONFLICT(module_id) DO UPDATE SET version = excluded.version, updated_at = excluded.updated_at
		`, moduleID, m.Version, time.Now().UTC())
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		current = m.Version
	}

	afterTables, err := s.listUserTables()
	if err != nil {
		return err
	}
	for tbl := range afterTables {
		if beforeTables[tbl] || legacy[tbl] {
			continue
		}
		if tbl != moduleID && !strings.HasPrefix(tbl, prefix) && !strings.HasPrefix(tbl, altPrefix) && (singularPrefix == "" || !strings.HasPrefix(tbl, singularPrefix)) {
			return fmt.Errorf("%w: module %q created table %q (must start with %q)", ErrNamespaceViolation, moduleID, tbl, prefix)
		}
	}
	return nil
}

func (s *Store) ModuleSchemaVersion(moduleID string) (int, error) {
	var v int
	err := s.db.QueryRow(`SELECT version FROM _module_schema_versions WHERE module_id = ?`, moduleID).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return v, err
}

func (s *Store) listUserTables() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

// RecordSyncChange queues an outbox entry and marks sync_state dirty (AGENTS.md §1.2 #1).
// Never call this from SyncApply* replay methods.
func (s *Store) RecordSyncChange(mod, entityType, entityID string, deleted bool) error {
	if s.syncHook != nil {
		return s.syncHook(mod, entityType, entityID, deleted)
	}
	now := time.Now().UTC()
	delInt := 0
	if deleted {
		delInt = 1
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	_, err = tx.Exec(`
		INSERT INTO sync_outbox(module, entity_type, entity_id, deleted, queued_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(module, entity_type, entity_id) DO UPDATE SET
			deleted = excluded.deleted,
			queued_at = excluded.queued_at
	`, mod, entityType, entityID, delInt, now)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	_, err = tx.Exec(`
		INSERT INTO sync_state(module, entity_type, entity_id, local_dirty, deleted, updated_at)
		VALUES (?, ?, ?, 1, ?, ?)
		ON CONFLICT(module, entity_type, entity_id) DO UPDATE SET
			local_dirty = 1,
			deleted = excluded.deleted,
			updated_at = excluded.updated_at
	`, mod, entityType, entityID, delInt, now)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// PendingOutboxCount returns the number of queued sync_outbox rows for module (implements synctest.OutboxInspector).
func (s *Store) PendingOutboxCount(module string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(1) FROM sync_outbox WHERE module = ?`, module).Scan(&n)
	return n, err
}

// ClearOutbox removes all queued sync_outbox entries for module (or all modules when empty).
func (s *Store) ClearOutbox(module string) error {
	if module == "" {
		_, err := s.db.Exec(`DELETE FROM sync_outbox`)
		return err
	}
	_, err := s.db.Exec(`DELETE FROM sync_outbox WHERE module = ?`, module)
	return err
}

// ---------------- Settings, Auth & Layout Helpers ----------------

func (s *Store) GetSetting(key string) (string, bool, error) {
	if s.settingsEncOnly {
		return s.GetSealedSetting(key)
	}
	var val string
	err := s.db.QueryRow(`SELECT value FROM app_settings WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return val, err == nil, err
}

func (s *Store) PutSetting(key, value string, syncable bool) error {
	if err := s.SyncPutSetting(key, value); err != nil {
		return err
	}
	if syncable {
		return s.RecordSyncChange("preferences", "setting", SyncDeterministicUUID5("pref", key), false)
	}
	return nil
}

// SyncPutSetting writes app_settings[key] without emitting to sync_outbox.
func (s *Store) SyncPutSetting(key, value string) error {
	if s.settingsEncOnly {
		return s.SyncPutSealedSetting(key, value)
	}
	now := time.Now().UTC()
	_, err := s.db.Exec(`
		INSERT INTO app_settings(key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`, key, value, now)
	return err
}

// PutPrefSetting writes a preference setting (encrypted when running on flagship Dashbord's
// value_enc table) and emits a preferences ("pref", key) outbox entry matching flagship wire format.
func (s *Store) PutPrefSetting(key, value string, sealed bool) error {
	if sealed {
		if err := s.SyncPutSealedSetting(key, value); err != nil {
			return err
		}
	} else {
		if err := s.SyncPutSetting(key, value); err != nil {
			return err
		}
	}
	return s.RecordSyncChange("preferences", "pref", key, false)
}

// GetSealedSetting reads and decrypts an encrypted setting from app_settings.
// On standalone Workbench DBs it reads the `sealed` column (falling back to `value`);
// on flagship Dashbord DBs it reads `value_enc`.
func (s *Store) GetSealedSetting(key string) (string, bool, error) {
	if s.settingsEncOnly {
		var enc string
		err := s.db.QueryRow(`SELECT value_enc FROM app_settings WHERE key = ?`, key).Scan(&enc)
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		if enc == "" || s.cipher == nil {
			return enc, true, nil
		}
		plain, err := s.cipher.Decrypt(enc)
		if err != nil {
			return "", false, err
		}
		return plain, true, nil
	}
	var val string
	var sealed []byte
	err := s.db.QueryRow(`SELECT value, sealed FROM app_settings WHERE key = ?`, key).Scan(&val, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if len(sealed) > 0 {
		enc := string(sealed)
		if s.cipher == nil {
			return enc, true, nil
		}
		plain, err := s.cipher.Decrypt(enc)
		if err != nil {
			return "", false, err
		}
		return plain, true, nil
	}
	return val, true, nil
}

// PutSealedSetting encrypts plaintext with s.cipher and stores it in app_settings.
func (s *Store) PutSealedSetting(key, plaintext string, syncable bool) error {
	if err := s.SyncPutSealedSetting(key, plaintext); err != nil {
		return err
	}
	if syncable {
		return s.RecordSyncChange("preferences", "setting", SyncDeterministicUUID5("pref", key), false)
	}
	return nil
}

// SyncPutSealedSetting encrypts plaintext and writes app_settings[key] without emitting to sync_outbox.
func (s *Store) SyncPutSealedSetting(key, plaintext string) error {
	now := time.Now().UTC()
	enc := plaintext
	if plaintext != "" && s.cipher != nil {
		var err error
		enc, err = s.cipher.Encrypt(plaintext)
		if err != nil {
			return err
		}
	}
	if s.settingsEncOnly {
		_, err := s.db.Exec(`
			INSERT INTO app_settings(key, value_enc, updated_at) VALUES (?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET value_enc = excluded.value_enc, updated_at = excluded.updated_at
		`, key, enc, now)
		return err
	}
	var sealedVal any
	if enc != "" {
		sealedVal = []byte(enc)
	}
	_, err := s.db.Exec(`
		INSERT INTO app_settings(key, value, sealed, updated_at) VALUES (?, '', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = '', sealed = excluded.sealed, updated_at = excluded.updated_at
	`, key, sealedVal, now)
	return err
}

// HasSetting reports whether app_settings contains a row for key (regardless of whether its value
// is empty or encrypted).
func (s *Store) HasSetting(key string) (bool, error) {
	var exists int
	err := s.db.QueryRow(`SELECT 1 FROM app_settings WHERE key = ? LIMIT 1`, key).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// GetSyncState returns the per-entity sync baseline or (nil, nil) if not yet recorded.
func (s *Store) GetSyncState(module, entityType, entityID string) (*SyncState, error) {
	var st SyncState
	var fieldJSON string
	var dirty, del int
	err := s.db.QueryRow(`SELECT module, entity_type, entity_id, base_hash, base_hlc, field_hlcs, local_dirty, local_hlc, deleted, updated_at
		FROM sync_state WHERE module=? AND entity_type=? AND entity_id=?`, module, entityType, entityID).
		Scan(&st.Module, &st.EntityType, &st.EntityID, &st.BaseHash, &st.BaseHLC, &fieldJSON, &dirty, &st.LocalHLC, &del, &st.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	st.LocalDirty = dirty != 0
	st.Deleted = del != 0
	st.FieldHLCs = map[string]string{}
	if fieldJSON != "" {
		_ = json.Unmarshal([]byte(fieldJSON), &st.FieldHLCs)
	}
	return &st, nil
}

// ListSyncStates returns all sync_state entries recorded for a module.
func (s *Store) ListSyncStates(module string) ([]SyncState, error) {
	rows, err := s.db.Query(`SELECT module, entity_type, entity_id, base_hash, base_hlc, field_hlcs, local_dirty, local_hlc, deleted, updated_at
		FROM sync_state WHERE module=?`, module)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SyncState
	for rows.Next() {
		var st SyncState
		var fieldJSON string
		var dirty, del int
		if err := rows.Scan(&st.Module, &st.EntityType, &st.EntityID, &st.BaseHash, &st.BaseHLC, &fieldJSON, &dirty, &st.LocalHLC, &del, &st.UpdatedAt); err != nil {
			return nil, err
		}
		st.LocalDirty = dirty != 0
		st.Deleted = del != 0
		st.FieldHLCs = map[string]string{}
		if fieldJSON != "" {
			_ = json.Unmarshal([]byte(fieldJSON), &st.FieldHLCs)
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// UpsertSyncState saves or updates one entity's baseline sync_state row.
func (s *Store) UpsertSyncState(st SyncState) error {
	if st.FieldHLCs == nil {
		st.FieldHLCs = map[string]string{}
	}
	rawFields, _ := json.Marshal(st.FieldHLCs)
	now := time.Now().UTC()
	dirtyInt := 0
	if st.LocalDirty {
		dirtyInt = 1
	}
	delInt := 0
	if st.Deleted {
		delInt = 1
	}
	_, err := s.db.Exec(`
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
	`, st.Module, st.EntityType, st.EntityID, st.BaseHash, st.BaseHLC, string(rawFields), dirtyInt, st.LocalHLC, delInt, now)
	return err
}

// BackfillSyncFieldHLCs atomically persists baseline field_hlcs only while the row still matches
// the observed clean base_hash/base_hlc (preventing races with concurrent local writes).
func (s *Store) BackfillSyncFieldHLCs(st SyncState) {
	raw, err := json.Marshal(st.FieldHLCs)
	if err != nil {
		return
	}
	_, _ = s.db.Exec(`UPDATE sync_state SET field_hlcs=? WHERE module=? AND entity_type=? AND entity_id=? AND base_hash=? AND base_hlc=? AND local_dirty=0`,
		string(raw), st.Module, st.EntityType, st.EntityID, st.BaseHash, st.BaseHLC)
}

// FindSyncConflictOrigin looks up the original entity_id for a materialized conflict copy_id.
func (s *Store) FindSyncConflictOrigin(module, entityType, copyID string) (string, error) {
	var orig string
	err := s.db.QueryRow(`SELECT entity_id FROM sync_conflicts WHERE module=? AND entity_type=? AND copy_id=? LIMIT 1`, module, entityType, copyID).Scan(&orig)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return orig, err
}

func (s *Store) GetWorkbenchLayout() (WorkbenchLayout, error) {
	raw, ok, err := s.GetSetting("workbench_layout")
	if err != nil || !ok || raw == "" {
		return WorkbenchLayout{Order: []string{}, Hidden: []string{}}, err
	}
	var l WorkbenchLayout
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		return WorkbenchLayout{Order: []string{}, Hidden: []string{}}, nil
	}
	if l.Order == nil {
		l.Order = []string{}
	}
	if l.Hidden == nil {
		l.Hidden = []string{}
	}
	return l, nil
}

func (s *Store) SaveWorkbenchLayout(l WorkbenchLayout) error {
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return s.PutSetting("workbench_layout", string(raw), true)
}

func (s *Store) AppendActivity(evType, source, severity, summary, detail, linkJSON string) error {
	if severity == "" {
		severity = "info"
	}
	_, err := s.db.Exec(`
		INSERT INTO activity_events(type, source, severity, summary, detail, link_json, is_read, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 0, ?)
	`, evType, source, severity, summary, detail, linkJSON, time.Now().UTC())
	if err != nil {
		return err
	}
	// Cap retention at 5000 entries.
	_, _ = s.db.Exec(`
		DELETE FROM activity_events WHERE id NOT IN (
			SELECT id FROM activity_events ORDER BY id DESC LIMIT 5000
		)
	`)
	return nil
}

func (s *Store) ListActivity(limit int) ([]ActivityItem, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var unread int
	_ = s.db.QueryRow(`SELECT COUNT(1) FROM activity_events WHERE is_read = 0`).Scan(&unread)

	rows, err := s.db.Query(`
		SELECT id, type, source, severity, summary, detail, link_json, is_read, created_at
		FROM activity_events ORDER BY id DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []ActivityItem{}
	for rows.Next() {
		var it ActivityItem
		var isRead int
		if err := rows.Scan(&it.ID, &it.Type, &it.Source, &it.Severity, &it.Summary, &it.Detail, &it.LinkJSON, &isRead, &it.CreatedAt); err != nil {
			return nil, 0, err
		}
		it.Read = isRead != 0
		out = append(out, it)
	}
	return out, unread, rows.Err()
}

func (s *Store) MarkAllActivityRead() error {
	_, err := s.db.Exec(`UPDATE activity_events SET is_read = 1 WHERE is_read = 0`)
	return err
}
