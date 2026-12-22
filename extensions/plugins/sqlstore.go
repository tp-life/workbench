package plugins

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"
)

/*
 * Frontend JS plugins: storage of installed plugins, their KV and the calendar items they project.
 *
 * Sync ownership (AGENTS.md §1.1):
 *   - plugins rows of source github/local      → sync module "plugins" (entity "plugin")
 *   - plugins rows of source dev and dev_path  → excluded: bound to a directory on this machine
 *   - allow_local_network                      → excluded: per-machine exception, never exported
 *   - plugin_kv with local_only = 0            → sync module "plugins" (entity "kv", one per key)
 *   - plugin_kv with local_only = 1            → excluded: machine-local cache / runtime state
 *   - external items (calendar projection)     → excluded: runtime projection each device rebuilds
 *   - <data dir>/plugins/ files                → excluded: re-downloadable install artifacts
 */

// Plugin sources.
const (
	PluginSourceGitHub = "github"
	PluginSourceLocal  = "local"
	PluginSourceDev    = "dev"
)

// Plugin KV limits. Synced keys travel through the outbox to every device and the object store,
// so they stay small; local_only keys (machine-local caches, history, offline data) are counted
// separately with a much larger budget.
const (
	PluginKVMaxValueBytes      = 256 << 10 // synced key
	PluginKVMaxTotalBytes      = 10 << 20  // synced keys of one plugin
	PluginKVMaxLocalValueBytes = 4 << 20   // local_only key
	PluginKVMaxLocalTotalBytes = 64 << 20  // local_only keys of one plugin
)

var (
	ErrPluginKVTooLarge = errors.New("单个键的值超过上限（同步键 256 KB / 仅本机键 4 MB）")
	ErrPluginKVQuota    = errors.New("插件存储总量超过上限（同步键共 10 MB / 仅本机键共 64 MB）")
)

// SyncModule is the sync module the plugin rows and synced KV keys belong to.
const SyncModule = "plugins"

// DefaultItemsTable is the table of plugin calendar items in a kernel database.
const DefaultItemsTable = "plugin_external_items"

// ErrNotFound is returned (or matched via errors.Is) when a plugin, key or item does not exist.
var ErrNotFound = errors.New("not found")

// ChangeRecorder records a local change in the sync outbox.
type ChangeRecorder func(module, entityType, entityID string, deleted bool)

// SQLStore keeps plugins, their KV and calendar items in SQLite. Local writes are recorded through
// Record; the Sync* methods never record (no re-emit).
type SQLStore struct {
	db     *sql.DB
	cipher *crypto.Cipher
	// Record emits outbox entries for local writes (nil: no sync).
	Record ChangeRecorder
	// ItemsTable names the calendar items table (default DefaultItemsTable).
	ItemsTable string
	// NotFound, when set, is matched by errors.Is in addition to ErrNotFound (hosts keep their own
	// sentinel working for existing callers).
	NotFound error
}

// NewSQLStore returns a store on db; cipher seals secret KV values.
func NewSQLStore(db *sql.DB, cipher *crypto.Cipher, record ChangeRecorder) *SQLStore {
	return &SQLStore{db: db, cipher: cipher, Record: record}
}

func (s *SQLStore) items() string {
	if s.ItemsTable != "" {
		return s.ItemsTable
	}
	return DefaultItemsTable
}

func (s *SQLStore) record(module, entityType, entityID string, deleted bool) {
	if s.Record != nil {
		s.Record(module, entityType, entityID, deleted)
	}
}

type notFoundErr struct{ host error }

func (e notFoundErr) Error() string        { return e.host.Error() }
func (e notFoundErr) Is(target error) bool { return target == ErrNotFound || target == e.host }

func (s *SQLStore) notFound() error {
	if s.NotFound != nil {
		return notFoundErr{s.NotFound}
	}
	return ErrNotFound
}

type scanner interface{ Scan(dest ...any) error }

// Plugin is one installed frontend plugin.
type Plugin struct {
	ID                string          `json:"id"`
	Name              string          `json:"name"`
	Version           string          `json:"version"`
	Description       string          `json:"description"`
	Author            string          `json:"author"`
	Source            string          `json:"source"` // github | local | dev
	Repo              string          `json:"repo,omitempty"`
	Ref               string          `json:"ref,omitempty"`
	ReleaseTag        string          `json:"release_tag,omitempty"`
	DevPath           string          `json:"dev_path,omitempty"`
	Enabled           bool            `json:"enabled"`
	Manifest          json.RawMessage `json:"manifest"`
	GrantedPerms      []string        `json:"granted_perms"`
	GrantedHosts      []string        `json:"granted_hosts"`
	AllowLocalNetwork bool            `json:"allow_local_network"`
	InstalledAt       time.Time       `json:"installed_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

// Synced reports whether the plugin row takes part in multi-device sync.
func (p Plugin) Synced() bool { return p.Source != PluginSourceDev }

// HasPerm reports whether perm was granted.
func (p Plugin) HasPerm(perm string) bool {
	for _, g := range p.GrantedPerms {
		if g == perm {
			return true
		}
	}
	return false
}

// PluginKV is one key of a plugin's isolated storage.
type PluginKV struct {
	PluginID  string          `json:"plugin_id"`
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	Secret    bool            `json:"secret"`
	LocalOnly bool            `json:"local_only"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// ExternalItem is a calendar item a plugin projects onto the host calendar.
type ExternalItem struct {
	ID         string     `json:"id"`
	PluginID   string     `json:"plugin_id"`
	ExternalID string     `json:"external_id"`
	Title      string     `json:"title"`
	StartAt    time.Time  `json:"start_at"`
	EndAt      time.Time  `json:"end_at"`
	AllDay     bool       `json:"all_day"`
	RemindMin  int        `json:"remind_min"` // < 0: no reminder
	RemindedAt *time.Time `json:"reminded_at,omitempty"`
	Done       bool       `json:"done"`
	LinkTab    string     `json:"link_tab"`
	LinkRef    string     `json:"link_ref"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// ExternalItemID is the canonical calendar ID of a plugin item.
func ExternalItemID(pluginID, externalID string) string {
	return "plugin:" + pluginID + ":" + externalID
}

// PluginMetaSyncID is the sync entity ID of a plugin row.
func PluginMetaSyncID(pluginID string) string {
	return wbstore.SyncDeterministicUUID5("plugin-meta", pluginID)
}

// PluginKVSyncID is the sync entity ID of one plugin KV key.
func PluginKVSyncID(pluginID, key string) string {
	return wbstore.SyncDeterministicUUID5("plugin-kv", pluginID, key)
}

// Migrate creates the tables (idempotent) and upgrades the v0.1.0 kernel layout in place.
func (s *SQLStore) Migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS plugins (
	id                  TEXT PRIMARY KEY,
	name                TEXT NOT NULL,
	version             TEXT NOT NULL,
	description         TEXT NOT NULL DEFAULT '',
	author              TEXT NOT NULL DEFAULT '',
	source              TEXT NOT NULL,
	repo                TEXT NOT NULL DEFAULT '',
	ref                 TEXT NOT NULL DEFAULT '',
	release_tag         TEXT NOT NULL DEFAULT '',
	dev_path            TEXT NOT NULL DEFAULT '',
	enabled             INTEGER NOT NULL DEFAULT 1,
	manifest_json       TEXT NOT NULL,
	granted_perms       TEXT NOT NULL DEFAULT '[]',
	granted_hosts       TEXT NOT NULL DEFAULT '[]',
	allow_local_network INTEGER NOT NULL DEFAULT 0,
	installed_at        DATETIME NOT NULL,
	updated_at          DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS plugin_kv (
	plugin_id   TEXT NOT NULL,
	key         TEXT NOT NULL,
	value_json  TEXT NOT NULL DEFAULT '',
	sealed      BLOB,
	secret      INTEGER NOT NULL DEFAULT 0,
	local_only  INTEGER NOT NULL DEFAULT 0,
	updated_at  DATETIME NOT NULL,
	PRIMARY KEY (plugin_id, key)
);
CREATE TABLE IF NOT EXISTS ` + s.items() + ` (
	id          TEXT PRIMARY KEY,
	plugin_id   TEXT NOT NULL,
	external_id TEXT NOT NULL,
	title       TEXT NOT NULL,
	start_at    DATETIME NOT NULL,
	end_at      DATETIME NOT NULL,
	all_day     INTEGER NOT NULL DEFAULT 0,
	remind_min  INTEGER NOT NULL DEFAULT 0,
	reminded_at DATETIME,
	done        INTEGER NOT NULL DEFAULT 0,
	link_tab    TEXT NOT NULL DEFAULT '',
	link_ref    TEXT NOT NULL DEFAULT '',
	updated_at  DATETIME NOT NULL,
	UNIQUE (plugin_id, external_id)
);
CREATE INDEX IF NOT EXISTS idx_` + s.items() + `_range ON ` + s.items() + `(start_at, end_at);
`)
	if err != nil {
		return err
	}
	// v0.1.0 kernel plugin_kv declared sealed TEXT NOT NULL; rebuild it so plain keys store NULL.
	if s.columnNotNull("plugin_kv", "sealed") {
		if _, err := s.db.Exec(`
CREATE TABLE plugin_kv_v2 (
	plugin_id   TEXT NOT NULL,
	key         TEXT NOT NULL,
	value_json  TEXT NOT NULL DEFAULT '',
	sealed      BLOB,
	secret      INTEGER NOT NULL DEFAULT 0,
	local_only  INTEGER NOT NULL DEFAULT 0,
	updated_at  DATETIME NOT NULL,
	PRIMARY KEY (plugin_id, key)
);
INSERT INTO plugin_kv_v2 (plugin_id, key, value_json, sealed, secret, local_only, updated_at)
	SELECT plugin_id, key, value_json, CASE WHEN sealed = '' THEN NULL ELSE sealed END, secret, local_only, updated_at FROM plugin_kv;
DROP TABLE plugin_kv;
ALTER TABLE plugin_kv_v2 RENAME TO plugin_kv;`); err != nil {
			return err
		}
	}
	// v0.1.0 kernel plugins table had no release_tag column.
	if !s.hasColumn("plugins", "release_tag") {
		if _, err := s.db.Exec(`ALTER TABLE plugins ADD COLUMN release_tag TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLStore) columnNotNull(table, col string) bool {
	rows, err := s.db.Query(`SELECT name, "notnull" FROM pragma_table_info(?)`, table)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		var nn int
		if rows.Scan(&n, &nn) == nil && n == col {
			return nn != 0
		}
	}
	return false
}

func (s *SQLStore) hasColumn(table, col string) bool {
	rows, err := s.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil && n == col {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- plugins

const pluginCols = `id, name, version, description, author, source, repo, ref, release_tag, dev_path, enabled,
	manifest_json, granted_perms, granted_hosts, allow_local_network, installed_at, updated_at`

func scanPlugin(sc scanner) (*Plugin, error) {
	var p Plugin
	var enabled, allowLocal int
	var manifest, perms, hosts string
	if err := sc.Scan(&p.ID, &p.Name, &p.Version, &p.Description, &p.Author, &p.Source, &p.Repo, &p.Ref, &p.ReleaseTag,
		&p.DevPath, &enabled, &manifest, &perms, &hosts, &allowLocal, &p.InstalledAt, &p.UpdatedAt); err != nil {
		return nil, err
	}
	p.Enabled = enabled != 0
	p.AllowLocalNetwork = allowLocal != 0
	p.Manifest = json.RawMessage(manifest)
	_ = json.Unmarshal([]byte(perms), &p.GrantedPerms)
	_ = json.Unmarshal([]byte(hosts), &p.GrantedHosts)
	if p.GrantedPerms == nil {
		p.GrantedPerms = []string{}
	}
	if p.GrantedHosts == nil {
		p.GrantedHosts = []string{}
	}
	return &p, nil
}

// ListPlugins returns every installed plugin ordered by name.
func (s *SQLStore) ListPlugins() ([]Plugin, error) {
	rows, err := s.db.Query(`SELECT ` + pluginCols + ` FROM plugins ORDER BY name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Plugin{}
	for rows.Next() {
		p, err := scanPlugin(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// GetPlugin returns one plugin or ErrNotFound.
func (s *SQLStore) GetPlugin(id string) (*Plugin, error) {
	p, err := scanPlugin(s.db.QueryRow(`SELECT `+pluginCols+` FROM plugins WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, s.notFound()
	}
	return p, err
}

func normList(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func (s *SQLStore) writePlugin(p Plugin) error {
	now := time.Now().UTC()
	if p.InstalledAt.IsZero() {
		p.InstalledAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}
	if len(p.Manifest) == 0 {
		p.Manifest = json.RawMessage(`{}`)
	}
	perms, _ := json.Marshal(normList(p.GrantedPerms))
	hosts, _ := json.Marshal(normList(p.GrantedHosts))
	_, err := s.db.Exec(`
		INSERT INTO plugins (`+pluginCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, version=excluded.version, description=excluded.description, author=excluded.author,
			source=excluded.source, repo=excluded.repo, ref=excluded.ref, release_tag=excluded.release_tag,
			dev_path=excluded.dev_path, enabled=excluded.enabled, manifest_json=excluded.manifest_json,
			granted_perms=excluded.granted_perms, granted_hosts=excluded.granted_hosts,
			allow_local_network=excluded.allow_local_network, updated_at=excluded.updated_at`,
		p.ID, p.Name, p.Version, p.Description, p.Author, p.Source, p.Repo, p.Ref, p.ReleaseTag, p.DevPath,
		boolToInt(p.Enabled), string(p.Manifest), string(perms), string(hosts), boolToInt(p.AllowLocalNetwork),
		p.InstalledAt.UTC(), p.UpdatedAt.UTC())
	return err
}

func (s *SQLStore) recordPlugin(p Plugin, deleted bool) {
	if p.Synced() {
		s.record(SyncModule, "plugin", PluginMetaSyncID(p.ID), deleted)
	}
}

// SavePlugin installs or replaces a plugin (user action: install, upgrade, dev link, reload).
// installed_at of an existing row is kept.
func (s *SQLStore) SavePlugin(p Plugin) error {
	if cur, err := s.GetPlugin(p.ID); err == nil {
		p.InstalledAt = cur.InstalledAt
	}
	p.UpdatedAt = time.Now().UTC()
	if err := s.writePlugin(p); err != nil {
		return err
	}
	s.recordPlugin(p, false)
	return nil
}

// SetPluginEnabled turns a plugin on or off.
func (s *SQLStore) SetPluginEnabled(id string, enabled bool) (*Plugin, error) {
	p, err := s.GetPlugin(id)
	if err != nil {
		return nil, err
	}
	if p.Enabled == enabled {
		return p, nil
	}
	p.Enabled = enabled
	p.UpdatedAt = time.Now().UTC()
	if err := s.writePlugin(*p); err != nil {
		return nil, err
	}
	s.recordPlugin(*p, false)
	return p, nil
}

// SetPluginGrants updates granted permissions / hosts (nil keeps) and the local network exception
// (nil keeps). allow_local_network is machine-local and never enters the outbox on its own.
func (s *SQLStore) SetPluginGrants(id string, perms, hosts []string, allowLocal *bool) (*Plugin, error) {
	p, err := s.GetPlugin(id)
	if err != nil {
		return nil, err
	}
	synced := false
	if perms != nil {
		if n := normList(perms); strings.Join(n, ",") != strings.Join(normList(p.GrantedPerms), ",") {
			p.GrantedPerms, synced = n, true
		}
	}
	if hosts != nil {
		if n := normList(hosts); strings.Join(n, ",") != strings.Join(normList(p.GrantedHosts), ",") {
			p.GrantedHosts, synced = n, true
		}
	}
	if allowLocal != nil {
		p.AllowLocalNetwork = *allowLocal
	}
	p.UpdatedAt = time.Now().UTC()
	if err := s.writePlugin(*p); err != nil {
		return nil, err
	}
	if synced {
		s.recordPlugin(*p, false)
	}
	return p, nil
}

// DeletePlugin uninstalls a plugin: its calendar items always go, its KV only when purgeData.
func (s *SQLStore) DeletePlugin(id string, purgeData bool) error {
	p, err := s.GetPlugin(id)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM plugins WHERE id=?`, id); err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM `+s.items()+` WHERE plugin_id=?`, id)
	s.recordPlugin(*p, true)
	if purgeData {
		kvs, _ := s.listPluginKVRows(id)
		_, _ = s.db.Exec(`DELETE FROM plugin_kv WHERE plugin_id=?`, id)
		if p.Synced() {
			for _, kv := range kvs {
				if !kv.LocalOnly {
					s.record(SyncModule, "kv", PluginKVSyncID(id, kv.Key), true)
				}
			}
		}
	}
	return nil
}

// SyncUpsertPlugin applies a plugin row from sync/restore without emitting to the outbox. Local-only
// fields (dev_path, allow_local_network, installed_at) are kept; a local dev plugin with the same ID
// is never replaced. A remote enabled=true is kept even when the files are not downloaded yet.
func (s *SQLStore) SyncUpsertPlugin(p Plugin) error {
	if p.Source == PluginSourceDev {
		return nil
	}
	if cur, err := s.GetPlugin(p.ID); err == nil {
		if cur.Source == PluginSourceDev {
			return nil
		}
		p.AllowLocalNetwork = cur.AllowLocalNetwork
		p.InstalledAt = cur.InstalledAt
	} else if !errors.Is(err, ErrNotFound) {
		return err
	} else {
		p.AllowLocalNetwork = false
	}
	p.DevPath = ""
	return s.writePlugin(p)
}

// SyncDeletePlugin removes a plugin row from sync without emitting to the outbox (KV stays; KV
// tombstones arrive separately when the other device purged data). Local dev plugins are kept.
func (s *SQLStore) SyncDeletePlugin(id string) error {
	cur, err := s.GetPlugin(id)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if cur.Source == PluginSourceDev {
		return nil
	}
	if _, err := s.db.Exec(`DELETE FROM plugins WHERE id=?`, id); err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM `+s.items()+` WHERE plugin_id=?`, id)
	return nil
}

// ---------------------------------------------------------------- plugin KV

type kvRow struct {
	Key       string
	Value     string
	Sealed    []byte
	Secret    bool
	LocalOnly bool
	UpdatedAt time.Time
}

func (s *SQLStore) listPluginKVRows(pluginID string) ([]kvRow, error) {
	rows, err := s.db.Query(`SELECT key, value_json, sealed, secret, local_only, updated_at FROM plugin_kv WHERE plugin_id=? ORDER BY key`, pluginID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []kvRow
	for rows.Next() {
		var r kvRow
		var secret, local int
		if err := rows.Scan(&r.Key, &r.Value, &r.Sealed, &secret, &local, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Secret, r.LocalOnly = secret != 0, local != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SQLStore) openKV(pluginID string, r kvRow) PluginKV {
	kv := PluginKV{PluginID: pluginID, Key: r.Key, Secret: r.Secret, LocalOnly: r.LocalOnly, UpdatedAt: r.UpdatedAt}
	if r.Secret {
		if plain, err := s.cipher.Decrypt(string(r.Sealed)); err == nil {
			kv.Value = json.RawMessage(plain)
		}
	} else if r.Value != "" {
		kv.Value = json.RawMessage(r.Value)
	}
	if len(kv.Value) == 0 {
		kv.Value = json.RawMessage(`null`)
	}
	return kv
}

// ListPluginKV returns every key of a plugin with decrypted values.
func (s *SQLStore) ListPluginKV(pluginID string) ([]PluginKV, error) {
	rows, err := s.listPluginKVRows(pluginID)
	if err != nil {
		return nil, err
	}
	out := make([]PluginKV, 0, len(rows))
	for _, r := range rows {
		out = append(out, s.openKV(pluginID, r))
	}
	return out, nil
}

// GetPluginKV returns one key or ErrNotFound.
func (s *SQLStore) GetPluginKV(pluginID, key string) (*PluginKV, error) {
	var r kvRow
	var secret, local int
	err := s.db.QueryRow(`SELECT key, value_json, sealed, secret, local_only, updated_at FROM plugin_kv WHERE plugin_id=? AND key=?`, pluginID, key).
		Scan(&r.Key, &r.Value, &r.Sealed, &secret, &local, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, s.notFound()
	}
	if err != nil {
		return nil, err
	}
	r.Secret, r.LocalOnly = secret != 0, local != 0
	kv := s.openKV(pluginID, r)
	return &kv, nil
}

// pluginKVUsage returns the stored bytes of a plugin's synced (localOnly=false) or local_only KV,
// excluding one key.
func (s *SQLStore) pluginKVUsage(pluginID, exceptKey string, localOnly bool) (int64, error) {
	var n sql.NullInt64
	err := s.db.QueryRow(`SELECT SUM(LENGTH(value_json) + IFNULL(LENGTH(sealed), 0) + LENGTH(key)) FROM plugin_kv
		WHERE plugin_id=? AND key<>? AND local_only=?`, pluginID, exceptKey, boolToInt(localOnly)).Scan(&n)
	return n.Int64, err
}

// PluginKVUsage returns the stored bytes of a plugin's synced and local_only KV.
func (s *SQLStore) PluginKVUsage(pluginID string) (synced, local int64, err error) {
	if synced, err = s.pluginKVUsage(pluginID, "\x00", false); err != nil {
		return 0, 0, err
	}
	local, err = s.pluginKVUsage(pluginID, "\x00", true)
	return synced, local, err
}

func (s *SQLStore) writeKV(pluginID, key string, value json.RawMessage, secret, localOnly bool, at time.Time) error {
	plain, sealed := string(value), []byte(nil)
	if secret {
		enc, err := s.cipher.Encrypt(string(value))
		if err != nil {
			return err
		}
		plain, sealed = "", []byte(enc)
	}
	_, err := s.db.Exec(`
		INSERT INTO plugin_kv (plugin_id, key, value_json, sealed, secret, local_only, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(plugin_id, key) DO UPDATE SET value_json=excluded.value_json, sealed=excluded.sealed,
			secret=excluded.secret, local_only=excluded.local_only, updated_at=excluded.updated_at`,
		pluginID, key, plain, sealed, boolToInt(secret), boolToInt(localOnly), at.UTC())
	return err
}

// SetPluginKV writes one key (user/plugin action). Values are JSON; secret values are sealed with
// the master key; local_only keys never enter the outbox, and turning a synced key local emits a
// tombstone so other devices converge.
func (s *SQLStore) SetPluginKV(pluginID, key string, value json.RawMessage, secret, localOnly bool) error {
	if len(value) == 0 {
		value = json.RawMessage(`null`)
	}
	if !json.Valid(value) {
		return errors.New("值必须是合法 JSON")
	}
	maxValue, maxTotal := int64(PluginKVMaxValueBytes), int64(PluginKVMaxTotalBytes)
	if localOnly {
		maxValue, maxTotal = PluginKVMaxLocalValueBytes, PluginKVMaxLocalTotalBytes
	}
	if int64(len(value)) > maxValue {
		return ErrPluginKVTooLarge
	}
	used, err := s.pluginKVUsage(pluginID, key, localOnly)
	if err != nil {
		return err
	}
	if used+int64(len(value)+len(key)) > maxTotal {
		return ErrPluginKVQuota
	}
	prev, _ := s.GetPluginKV(pluginID, key)
	if err := s.writeKV(pluginID, key, value, secret, localOnly, time.Now()); err != nil {
		return err
	}
	if !s.pluginSynced(pluginID) {
		return nil
	}
	switch {
	case !localOnly:
		s.record(SyncModule, "kv", PluginKVSyncID(pluginID, key), false)
	case prev != nil && !prev.LocalOnly:
		s.record(SyncModule, "kv", PluginKVSyncID(pluginID, key), true)
	}
	return nil
}

// DeletePluginKV removes one key; synced keys leave a tombstone.
func (s *SQLStore) DeletePluginKV(pluginID, key string) error {
	prev, err := s.GetPluginKV(pluginID, key)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM plugin_kv WHERE plugin_id=? AND key=?`, pluginID, key); err != nil {
		return err
	}
	if !prev.LocalOnly && s.pluginSynced(pluginID) {
		s.record(SyncModule, "kv", PluginKVSyncID(pluginID, key), true)
	}
	return nil
}

// pluginSynced reports whether KV of the plugin is synced: dev plugins are machine-bound, so their
// data stays local too. Unknown plugins (data kept after uninstall) count as synced.
func (s *SQLStore) pluginSynced(pluginID string) bool {
	p, err := s.GetPlugin(pluginID)
	if err != nil {
		return true
	}
	return p.Synced()
}

// ListSyncedPluginKV returns every synced KV row (local_only = 0, not of dev plugins) for export.
func (s *SQLStore) ListSyncedPluginKV() ([]PluginKV, error) {
	rows, err := s.db.Query(`SELECT k.plugin_id, k.key, k.value_json, k.sealed, k.secret, k.local_only, k.updated_at
		FROM plugin_kv k LEFT JOIN plugins p ON p.id = k.plugin_id
		WHERE k.local_only = 0 AND IFNULL(p.source, '') <> 'dev' ORDER BY k.plugin_id, k.key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PluginKV
	for rows.Next() {
		var pid string
		var r kvRow
		var secret, local int
		if err := rows.Scan(&pid, &r.Key, &r.Value, &r.Sealed, &secret, &local, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Secret, r.LocalOnly = secret != 0, local != 0
		out = append(out, s.openKV(pid, r))
	}
	return out, rows.Err()
}

// ListAllPluginKVKeys returns (plugin_id, key) of every KV row, local ones included.
func (s *SQLStore) ListAllPluginKVKeys() ([][2]string, error) {
	rows, err := s.db.Query(`SELECT plugin_id, key FROM plugin_kv`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			return nil, err
		}
		out = append(out, [2]string{a, b})
	}
	return out, rows.Err()
}

// SyncUpsertPluginKV applies a KV key from sync/restore without emitting to the outbox. A local
// local_only key of the same name wins; a remote secret is only written when includeSecrets.
func (s *SQLStore) SyncUpsertPluginKV(kv PluginKV, includeSecrets bool) error {
	cur, err := s.GetPluginKV(kv.PluginID, kv.Key)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if cur != nil && cur.LocalOnly {
		return nil
	}
	if kv.Secret && !includeSecrets {
		return nil
	}
	if len(kv.Value) == 0 {
		kv.Value = json.RawMessage(`null`)
	}
	if !json.Valid(kv.Value) {
		return fmt.Errorf("插件 %s 的键 %s 不是合法 JSON", kv.PluginID, kv.Key)
	}
	at := kv.UpdatedAt
	if at.IsZero() {
		at = time.Now()
	}
	return s.writeKV(kv.PluginID, kv.Key, kv.Value, kv.Secret, false, at)
}

// SyncDeletePluginKV removes a synced key from sync without emitting; local_only keys are kept.
func (s *SQLStore) SyncDeletePluginKV(pluginID, key string) error {
	_, err := s.db.Exec(`DELETE FROM plugin_kv WHERE plugin_id=? AND key=? AND local_only=0`, pluginID, key)
	return err
}

// ---------------------------------------------------------------- plugin calendar items

// UpsertExternalItem creates or replaces an item (never synced). A changed start re-arms the reminder.
func (s *SQLStore) UpsertExternalItem(it ExternalItem) (*ExternalItem, error) {
	it.ID = ExternalItemID(it.PluginID, it.ExternalID)
	it.UpdatedAt = time.Now().UTC()
	if !it.EndAt.After(it.StartAt) {
		it.EndAt = it.StartAt.Add(30 * time.Minute)
	}
	if cur, err := s.getExternalItem(it.ID); err == nil && cur.StartAt.Equal(it.StartAt) && cur.RemindMin == it.RemindMin {
		it.RemindedAt = cur.RemindedAt
	}
	_, err := s.db.Exec(`
		INSERT INTO `+s.items()+` (id, plugin_id, external_id, title, start_at, end_at, all_day, remind_min, reminded_at, done, link_tab, link_ref, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET title=excluded.title, start_at=excluded.start_at, end_at=excluded.end_at,
			all_day=excluded.all_day, remind_min=excluded.remind_min, reminded_at=excluded.reminded_at, done=excluded.done,
			link_tab=excluded.link_tab, link_ref=excluded.link_ref, updated_at=excluded.updated_at`,
		it.ID, it.PluginID, it.ExternalID, it.Title, it.StartAt.UTC(), it.EndAt.UTC(), boolToInt(it.AllDay), it.RemindMin,
		nullUTC(it.RemindedAt), boolToInt(it.Done), it.LinkTab, it.LinkRef, it.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &it, nil
}

const pluginItemCols = `i.id, i.plugin_id, i.external_id, i.title, i.start_at, i.end_at, i.all_day, i.remind_min, i.reminded_at, i.done, i.link_tab, i.link_ref, i.updated_at`

func scanPluginItem(sc scanner) (*ExternalItem, error) {
	var it ExternalItem
	var allDay, done int
	var reminded sql.NullTime
	if err := sc.Scan(&it.ID, &it.PluginID, &it.ExternalID, &it.Title, &it.StartAt, &it.EndAt, &allDay, &it.RemindMin, &reminded, &done, &it.LinkTab, &it.LinkRef, &it.UpdatedAt); err != nil {
		return nil, err
	}
	it.AllDay, it.Done = allDay != 0, done != 0
	if reminded.Valid {
		t := reminded.Time
		it.RemindedAt = &t
	}
	return &it, nil
}

func (s *SQLStore) getExternalItem(id string) (*ExternalItem, error) {
	it, err := scanPluginItem(s.db.QueryRow(`SELECT `+pluginItemCols+` FROM `+s.items()+` i WHERE i.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, s.notFound()
	}
	return it, err
}

// DeleteExternalItem removes one item.
func (s *SQLStore) DeleteExternalItem(pluginID, externalID string) error {
	_, err := s.db.Exec(`DELETE FROM `+s.items()+` WHERE id=?`, ExternalItemID(pluginID, externalID))
	return err
}

// DeleteExternalItems removes every item of a plugin.
func (s *SQLStore) DeleteExternalItems(pluginID string) error {
	_, err := s.db.Exec(`DELETE FROM `+s.items()+` WHERE plugin_id=?`, pluginID)
	return err
}

// ListExternalItems returns items overlapping [from, to) of enabled plugins only.
func (s *SQLStore) ListExternalItems(from, to time.Time) ([]ExternalItem, error) {
	rows, err := s.db.Query(`SELECT `+pluginItemCols+` FROM `+s.items()+` i JOIN plugins p ON p.id = i.plugin_id
		WHERE p.enabled = 1 AND i.start_at < ? AND i.end_at > ? ORDER BY i.start_at`, to.UTC(), from.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExternalItem
	for rows.Next() {
		it, err := scanPluginItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *it)
	}
	return out, rows.Err()
}

// SetExternalItemReminded records the delivered reminder occurrence.
func (s *SQLStore) SetExternalItemReminded(id string, occ time.Time) error {
	_, err := s.db.Exec(`UPDATE `+s.items()+` SET reminded_at=? WHERE id=?`, occ.UTC(), id)
	return err
}

func nullUTC(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
