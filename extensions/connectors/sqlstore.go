package connectors

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"
)

/*
 * Dynamic external connectors.
 *
 * dynamic_connectors is the portable registration ("which tools I use and how to reach them"); it
 * takes part in the "connectors" sync module. dynamic_connector_local is this device's state
 * (enabled, trust confirmation, local address, service binding, cached manifest …) and is NEVER
 * synced: it is bound to this machine and its network.
 */

// SyncModule is the sync module connector registrations belong to.
const SyncModule = "connectors"

// DefaultManifestPath is where a connector serves its manifest (connector protocol v1; kept
// byte-identical so connectors written for earlier hosts keep working).
const DefaultManifestPath = "/.well-known/dashbord-connector.json"

// ErrNotFound is returned (or matched via errors.Is) when a connector does not exist.
var ErrNotFound = errors.New("not found")

// ChangeRecorder records a local change in the sync outbox.
type ChangeRecorder func(module, entityType, entityID string, deleted bool)

// SQLStore keeps connector registrations (synced) and this device's connector state (never
// synced). Local writes are recorded through Record; the Sync* methods never record.
type SQLStore struct {
	db     *sql.DB
	cipher *crypto.Cipher
	Record ChangeRecorder
	// NotFound, when set, is matched by errors.Is in addition to ErrNotFound.
	NotFound error
}

// NewSQLStore returns a store on db; cipher seals connector secrets.
func NewSQLStore(db *sql.DB, cipher *crypto.Cipher, record ChangeRecorder) *SQLStore {
	return &SQLStore{db: db, cipher: cipher, Record: record}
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

const encPrefix = "enc:v1:"

func (s *SQLStore) marshalEncryptedJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	enc, err := s.cipher.Encrypt(string(raw))
	if err != nil {
		return "", err
	}
	return encPrefix + enc, nil
}

func (s *SQLStore) unmarshalProtectedJSON(stored string, dest any) {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return
	}
	if strings.HasPrefix(stored, encPrefix) {
		plain, err := s.cipher.Decrypt(strings.TrimPrefix(stored, encPrefix))
		if err != nil || plain == "" {
			return
		}
		_ = json.Unmarshal([]byte(plain), dest)
		return
	}
	_ = json.Unmarshal([]byte(stored), dest)
}

// upgradeLegacy replaces the v0.1.0 kernel dynamic_connectors layout (sync_mode / sealed_auth
// columns), carrying over name, address, scope and granted permissions; auth must be re-entered.
func (s *SQLStore) upgradeLegacy() error {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('dynamic_connectors') WHERE name='sync_mode'`).Scan(&n); err != nil || n == 0 {
		return err
	}
	_, err := s.db.Exec(`ALTER TABLE dynamic_connectors RENAME TO dynamic_connectors_v1`)
	if err != nil {
		return err
	}
	if err := s.Migrate(); err != nil {
		return err
	}
	_, err = s.db.Exec(`
INSERT OR IGNORE INTO dynamic_connectors (id, name, scope, base_url, granted_perms_json, created_at, updated_at)
	SELECT id, name, CASE WHEN sync_mode = 'per_device' THEN 'per_device' ELSE 'shared' END, base_url, granted_perms, updated_at, updated_at
	FROM dynamic_connectors_v1;
INSERT OR IGNORE INTO dynamic_connector_local (connector_id, enabled, updated_at)
	SELECT id, enabled, updated_at FROM dynamic_connectors_v1;
DROP TABLE dynamic_connectors_v1;`)
	return err
}

// Dynamic connector scopes.
const (
	ConnectorScopeShared    = "shared"     // one instance reached by every device at base_url
	ConnectorScopePerDevice = "per_device" // every device runs its own copy at a local address
)

// DynamicConnector is the portable registration of one external connector.
type DynamicConnector struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name"`
	Scope              string            `json:"scope"`
	ExpectedManifestID string            `json:"expected_manifest_id"`
	BaseURL            string            `json:"base_url"`
	ManifestPath       string            `json:"manifest_path"`
	AuthType           string            `json:"auth_type"`
	AuthSettings       map[string]string `json:"auth_settings"`
	// Secrets (token / password / header_value) are sealed at rest and never returned by the API.
	Secrets      map[string]string `json:"-"`
	GrantedPerms []string          `json:"granted_perms"`
	GrantedHosts []string          `json:"granted_hosts"`
	InstallHints json.RawMessage   `json:"install_hints"`
	// Managed connectors (workbench-managed-v1; synced so other devices can offer to install the
	// same program): RuntimeMode is "managed" ("" = external), InstallSource github |
	// local_archive, SourceRepo the GitHub owner/name, InstalledVersion the last version installed
	// by any device. Binaries, ports / sockets, runtime tokens and PIDs never leave the device.
	RuntimeMode      string    `json:"runtime_mode"`
	InstallSource    string    `json:"install_source"`
	SourceRepo       string    `json:"source_repo"`
	InstalledVersion string    `json:"installed_version"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// Runtime modes and install sources of a registration.
const (
	RuntimeModeManaged        = "managed"
	InstallSourceGitHub       = "github"
	InstallSourceLocalArchive = "local_archive"
)

// ManagedLocal is this device's install of a managed connector (never synced).
type ManagedLocal struct {
	Version     string        `json:"version"`
	Dir         string        `json:"dir"` // installed package directory (<tools>/<id>/<version>)
	Bin         string        `json:"bin"` // executable, relative to Dir
	Source      string        `json:"source"`
	Repo        string        `json:"repo,omitempty"`
	Tag         string        `json:"tag,omitempty"`
	Asset       string        `json:"asset,omitempty"`
	SHA256      string        `json:"sha256,omitempty"`
	InstalledAt time.Time     `json:"installed_at"`
	Previous    *ManagedLocal `json:"previous,omitempty"` // kept for rollback
}

// DynamicConnectorLocal is this device's state for one connector (never synced).
type DynamicConnectorLocal struct {
	ConnectorID       string          `json:"connector_id"`
	Enabled           bool            `json:"enabled"`
	Trusted           bool            `json:"trusted"`
	TrustedURL        string          `json:"trusted_url"`
	OverrideBaseURL   string          `json:"override_base_url"`
	RuntimeMode       string          `json:"runtime_mode"` // external | service
	ServiceRef        json.RawMessage `json:"service_ref,omitempty"`
	ServiceSpec       json.RawMessage `json:"service_spec,omitempty"`
	DevMode           bool            `json:"dev_mode"`
	CachedManifest    json.RawMessage `json:"cached_manifest,omitempty"`
	ManifestETag      string          `json:"manifest_etag"`
	ManifestSig       string          `json:"manifest_sig"`
	UINonce           int64           `json:"ui_nonce"`
	PendingPerms      []string        `json:"pending_perms"`
	PendingHosts      []string        `json:"pending_hosts"`
	ManifestFetchedAt *time.Time      `json:"manifest_fetched_at,omitempty"`
	// Managed is the installed package when RuntimeMode is managed.
	Managed   *ManagedLocal `json:"managed,omitempty"`
	UpdatedAt time.Time     `json:"updated_at"`
}

// DynamicConnectorSyncID is the sync entity ID of a connector registration (natural key).
func DynamicConnectorSyncID(id string) string {
	return wbstore.SyncDeterministicUUID5("connector", id)
}

// Migrate creates the tables (idempotent) and upgrades the v0.1.0 kernel layout in place.
func (s *SQLStore) Migrate() error {
	if err := s.upgradeLegacy(); err != nil {
		return err
	}
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS dynamic_connectors (
	id                   TEXT PRIMARY KEY,
	name                 TEXT NOT NULL DEFAULT '',
	scope                TEXT NOT NULL DEFAULT 'shared',
	expected_manifest_id TEXT NOT NULL DEFAULT '',
	base_url             TEXT NOT NULL DEFAULT '',
	manifest_path        TEXT NOT NULL DEFAULT '` + DefaultManifestPath + `',
	auth_type            TEXT NOT NULL DEFAULT 'none',
	auth_settings_json   TEXT NOT NULL DEFAULT '{}',
	secrets_enc          TEXT NOT NULL DEFAULT '',
	granted_perms_json   TEXT NOT NULL DEFAULT '[]',
	granted_hosts_json   TEXT NOT NULL DEFAULT '[]',
	install_hints_json   TEXT NOT NULL DEFAULT '{}',
	runtime_mode         TEXT NOT NULL DEFAULT '',
	install_source       TEXT NOT NULL DEFAULT '',
	source_repo          TEXT NOT NULL DEFAULT '',
	installed_version    TEXT NOT NULL DEFAULT '',
	created_at           DATETIME NOT NULL,
	updated_at           DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS dynamic_connector_local (
	connector_id         TEXT PRIMARY KEY,
	enabled              INTEGER NOT NULL DEFAULT 0,
	trusted              INTEGER NOT NULL DEFAULT 0,
	trusted_url          TEXT NOT NULL DEFAULT '',
	override_base_url    TEXT NOT NULL DEFAULT '',
	runtime_mode         TEXT NOT NULL DEFAULT 'external',
	service_ref_json     TEXT NOT NULL DEFAULT '',
	service_spec_json    TEXT NOT NULL DEFAULT '',
	dev_mode             INTEGER NOT NULL DEFAULT 0,
	cached_manifest_json TEXT NOT NULL DEFAULT '',
	manifest_etag        TEXT NOT NULL DEFAULT '',
	manifest_sig         TEXT NOT NULL DEFAULT '',
	ui_nonce             INTEGER NOT NULL DEFAULT 1,
	pending_perms_json   TEXT NOT NULL DEFAULT '[]',
	pending_hosts_json   TEXT NOT NULL DEFAULT '[]',
	manifest_fetched_at  DATETIME,
	managed_json         TEXT NOT NULL DEFAULT '',
	updated_at           DATETIME NOT NULL
);`)
	if err != nil {
		return err
	}
	// v0.5: managed connector columns on tables created by earlier kernels.
	for _, c := range []struct{ table, col, def string }{
		{"dynamic_connectors", "runtime_mode", "TEXT NOT NULL DEFAULT ''"},
		{"dynamic_connectors", "install_source", "TEXT NOT NULL DEFAULT ''"},
		{"dynamic_connectors", "source_repo", "TEXT NOT NULL DEFAULT ''"},
		{"dynamic_connectors", "installed_version", "TEXT NOT NULL DEFAULT ''"},
		{"dynamic_connector_local", "managed_json", "TEXT NOT NULL DEFAULT ''"},
	} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('`+c.table+`') WHERE name=?`, c.col).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := s.db.Exec(`ALTER TABLE ` + c.table + ` ADD COLUMN ` + c.col + ` ` + c.def); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------- helpers

// NormStringSet trims, de-duplicates and sorts a string list (never nil).
func NormStringSet(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func jsonList(raw string) []string {
	var out []string
	_ = json.Unmarshal([]byte(raw), &out)
	return NormStringSet(out)
}

func jsonListString(in []string) string {
	b, _ := json.Marshal(NormStringSet(in))
	return string(b)
}

func jsonMap(raw string) map[string]string {
	out := map[string]string{}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func compactRaw(raw json.RawMessage, empty string) string {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil || v == nil {
		return empty
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func normalizeDynamicConnector(c *DynamicConnector) {
	c.ID = strings.TrimSpace(c.ID)
	c.Name = strings.TrimSpace(c.Name)
	if c.Scope != ConnectorScopePerDevice {
		c.Scope = ConnectorScopeShared
	}
	if c.ManifestPath == "" {
		c.ManifestPath = DefaultManifestPath
	}
	if c.AuthType == "" {
		c.AuthType = "none"
	}
	if c.AuthSettings == nil {
		c.AuthSettings = map[string]string{}
	}
	if c.Secrets == nil {
		c.Secrets = map[string]string{}
	}
	for k, v := range c.Secrets {
		if v == "" {
			delete(c.Secrets, k)
		}
	}
	c.GrantedPerms = NormStringSet(c.GrantedPerms)
	c.GrantedHosts = NormStringSet(c.GrantedHosts)
	c.InstallHints = json.RawMessage(compactRaw(c.InstallHints, "{}"))
	if c.RuntimeMode != RuntimeModeManaged {
		c.RuntimeMode, c.InstallSource, c.SourceRepo, c.InstalledVersion = "", "", "", ""
	} else {
		c.Scope = ConnectorScopePerDevice
		if c.InstallSource != InstallSourceGitHub {
			c.InstallSource = InstallSourceLocalArchive
		}
		if !repoRe.MatchString(c.SourceRepo) {
			c.SourceRepo = ""
		}
		c.InstalledVersion = strings.TrimSpace(c.InstalledVersion)
	}
}

const dynConnCols = `id, name, scope, expected_manifest_id, base_url, manifest_path, auth_type, auth_settings_json,
	secrets_enc, granted_perms_json, granted_hosts_json, install_hints_json, runtime_mode, install_source, source_repo,
	installed_version, created_at, updated_at`

func (s *SQLStore) scanDynamicConnector(sc scanner) (*DynamicConnector, error) {
	var c DynamicConnector
	var authJSON, secEnc, perms, hosts, hints string
	if err := sc.Scan(&c.ID, &c.Name, &c.Scope, &c.ExpectedManifestID, &c.BaseURL, &c.ManifestPath, &c.AuthType, &authJSON,
		&secEnc, &perms, &hosts, &hints, &c.RuntimeMode, &c.InstallSource, &c.SourceRepo, &c.InstalledVersion, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	c.AuthSettings = jsonMap(authJSON)
	c.Secrets = map[string]string{}
	s.unmarshalProtectedJSON(secEnc, &c.Secrets)
	if c.Secrets == nil {
		c.Secrets = map[string]string{}
	}
	c.GrantedPerms = jsonList(perms)
	c.GrantedHosts = jsonList(hosts)
	c.InstallHints = json.RawMessage(compactRaw(json.RawMessage(hints), "{}"))
	return &c, nil
}

// ListDynamicConnectors returns every registration ordered by name.
func (s *SQLStore) ListDynamicConnectors() ([]DynamicConnector, error) {
	rows, err := s.db.Query(`SELECT ` + dynConnCols + ` FROM dynamic_connectors ORDER BY name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DynamicConnector{}
	for rows.Next() {
		c, err := s.scanDynamicConnector(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// GetDynamicConnector returns one registration or ErrNotFound.
func (s *SQLStore) GetDynamicConnector(id string) (*DynamicConnector, error) {
	c, err := s.scanDynamicConnector(s.db.QueryRow(`SELECT `+dynConnCols+` FROM dynamic_connectors WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, s.notFound()
	}
	return c, err
}

func (s *SQLStore) writeDynamicConnector(c DynamicConnector) error {
	normalizeDynamicConnector(&c)
	if c.ID == "" {
		return errors.New("连接器 id 不能为空")
	}
	authJSON, _ := json.Marshal(c.AuthSettings)
	secEnc := ""
	if len(c.Secrets) > 0 {
		var err error
		if secEnc, err = s.marshalEncryptedJSON(c.Secrets); err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	_, err := s.db.Exec(`
		INSERT INTO dynamic_connectors (`+dynConnCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, scope=excluded.scope, expected_manifest_id=excluded.expected_manifest_id,
			base_url=excluded.base_url, manifest_path=excluded.manifest_path, auth_type=excluded.auth_type,
			auth_settings_json=excluded.auth_settings_json, secrets_enc=excluded.secrets_enc,
			granted_perms_json=excluded.granted_perms_json, granted_hosts_json=excluded.granted_hosts_json,
			install_hints_json=excluded.install_hints_json, runtime_mode=excluded.runtime_mode, install_source=excluded.install_source,
			source_repo=excluded.source_repo, installed_version=excluded.installed_version, updated_at=excluded.updated_at`,
		c.ID, c.Name, c.Scope, c.ExpectedManifestID, c.BaseURL, c.ManifestPath, c.AuthType, string(authJSON),
		secEnc, jsonListString(c.GrantedPerms), jsonListString(c.GrantedHosts), string(c.InstallHints),
		c.RuntimeMode, c.InstallSource, c.SourceRepo, c.InstalledVersion, c.CreatedAt, now)
	return err
}

func (s *SQLStore) recordDynamicConnector(id string, deleted bool) {
	s.record(SyncModule, "connector", DynamicConnectorSyncID(id), deleted)
}

// SaveDynamicConnector creates or replaces a registration (user action). c.Secrets is the complete
// secret set to store (callers merge "empty keeps the stored value" themselves).
func (s *SQLStore) SaveDynamicConnector(c DynamicConnector) (*DynamicConnector, error) {
	if cur, err := s.GetDynamicConnector(c.ID); err == nil {
		c.CreatedAt = cur.CreatedAt
	}
	if err := s.writeDynamicConnector(c); err != nil {
		return nil, err
	}
	s.recordDynamicConnector(c.ID, false)
	return s.GetDynamicConnector(c.ID)
}

// SetDynamicConnectorGrants replaces the approved permissions (user action; synced).
func (s *SQLStore) SetDynamicConnectorGrants(id string, perms, hosts []string) (*DynamicConnector, error) {
	c, err := s.GetDynamicConnector(id)
	if err != nil {
		return nil, err
	}
	perms, hosts = NormStringSet(perms), NormStringSet(hosts)
	if strings.Join(perms, ",") == strings.Join(c.GrantedPerms, ",") && strings.Join(hosts, ",") == strings.Join(c.GrantedHosts, ",") {
		return c, nil
	}
	c.GrantedPerms, c.GrantedHosts = perms, hosts
	return s.SaveDynamicConnector(*c)
}

// SetDynamicConnectorInstallHints updates the manifest install hints snapshot; it only writes (and
// records a sync change) when the normalized value actually changed, so a converged state stays quiet.
func (s *SQLStore) SetDynamicConnectorInstallHints(id string, hints json.RawMessage) error {
	c, err := s.GetDynamicConnector(id)
	if err != nil {
		return err
	}
	next := compactRaw(hints, "{}")
	if next == string(c.InstallHints) {
		return nil
	}
	c.InstallHints = json.RawMessage(next)
	_, err = s.SaveDynamicConnector(*c)
	return err
}

// DeleteDynamicConnector removes the registration and this device's state (user action; synced).
func (s *SQLStore) DeleteDynamicConnector(id string) error {
	if _, err := s.GetDynamicConnector(id); err != nil {
		return err
	}
	if err := s.SyncDeleteDynamicConnector(id); err != nil {
		return err
	}
	s.recordDynamicConnector(id, true)
	return nil
}

// SyncUpsertDynamicConnector writes a registration received from sync or a snapshot restore. It
// never records a sync change. keepLocalSecrets keeps this device's sealed credentials (the sender
// withheld them because credential sync is off).
func (s *SQLStore) SyncUpsertDynamicConnector(c DynamicConnector, keepLocalSecrets bool) error {
	if cur, err := s.GetDynamicConnector(c.ID); err == nil {
		c.CreatedAt = cur.CreatedAt
		if keepLocalSecrets {
			c.Secrets = cur.Secrets
		}
	} else if keepLocalSecrets {
		c.Secrets = nil
	}
	return s.writeDynamicConnector(c)
}

// SyncDeleteDynamicConnector removes a registration and its local row without recording a change.
// It never touches processes or generated service units.
func (s *SQLStore) SyncDeleteDynamicConnector(id string) error {
	if _, err := s.db.Exec(`DELETE FROM dynamic_connectors WHERE id=?`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM dynamic_connector_local WHERE connector_id=?`, id)
	return err
}

// ---------------------------------------------------------------- local state (never synced)

const dynLocalCols = `connector_id, enabled, trusted, trusted_url, override_base_url, runtime_mode, service_ref_json,
	service_spec_json, dev_mode, cached_manifest_json, manifest_etag, manifest_sig, ui_nonce, pending_perms_json,
	pending_hosts_json, manifest_fetched_at, managed_json, updated_at`

func scanDynamicConnectorLocal(sc scanner) (*DynamicConnectorLocal, error) {
	var l DynamicConnectorLocal
	var enabled, trusted, dev int
	var ref, spec, manifest, pperms, phosts, managed string
	var fetched sql.NullTime
	if err := sc.Scan(&l.ConnectorID, &enabled, &trusted, &l.TrustedURL, &l.OverrideBaseURL, &l.RuntimeMode, &ref,
		&spec, &dev, &manifest, &l.ManifestETag, &l.ManifestSig, &l.UINonce, &pperms, &phosts, &fetched, &managed, &l.UpdatedAt); err != nil {
		return nil, err
	}
	if managed != "" {
		var ml ManagedLocal
		if json.Unmarshal([]byte(managed), &ml) == nil && ml.Version != "" {
			l.Managed = &ml
		}
	}
	l.Enabled, l.Trusted, l.DevMode = enabled == 1, trusted == 1, dev == 1
	if ref != "" {
		l.ServiceRef = json.RawMessage(ref)
	}
	if spec != "" {
		l.ServiceSpec = json.RawMessage(spec)
	}
	if manifest != "" {
		l.CachedManifest = json.RawMessage(manifest)
	}
	l.PendingPerms, l.PendingHosts = jsonList(pperms), jsonList(phosts)
	if fetched.Valid {
		t := fetched.Time
		l.ManifestFetchedAt = &t
	}
	return &l, nil
}

// GetDynamicConnectorLocal returns this device's state for a connector, or ErrNotFound when the
// connector was never enabled here (e.g. it arrived through sync).
func (s *SQLStore) GetDynamicConnectorLocal(id string) (*DynamicConnectorLocal, error) {
	l, err := scanDynamicConnectorLocal(s.db.QueryRow(`SELECT `+dynLocalCols+` FROM dynamic_connector_local WHERE connector_id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, s.notFound()
	}
	return l, err
}

// ListDynamicConnectorLocals returns every local row keyed by connector ID.
func (s *SQLStore) ListDynamicConnectorLocals() (map[string]DynamicConnectorLocal, error) {
	rows, err := s.db.Query(`SELECT ` + dynLocalCols + ` FROM dynamic_connector_local`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]DynamicConnectorLocal{}
	for rows.Next() {
		l, err := scanDynamicConnectorLocal(rows)
		if err != nil {
			return nil, err
		}
		out[l.ConnectorID] = *l
	}
	return out, rows.Err()
}

// SaveDynamicConnectorLocal upserts this device's state. Local state is bound to this machine and
// never recorded for sync.
func (s *SQLStore) SaveDynamicConnectorLocal(l DynamicConnectorLocal) error {
	if l.ConnectorID == "" {
		return errors.New("连接器 id 不能为空")
	}
	if l.RuntimeMode != "service" && l.RuntimeMode != RuntimeModeManaged {
		l.RuntimeMode = "external"
	}
	managed := ""
	if l.Managed != nil {
		b, _ := json.Marshal(l.Managed)
		managed = string(b)
	}
	if l.UINonce <= 0 {
		l.UINonce = 1
	}
	var fetched any
	if l.ManifestFetchedAt != nil {
		fetched = l.ManifestFetchedAt.UTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO dynamic_connector_local (`+dynLocalCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(connector_id) DO UPDATE SET enabled=excluded.enabled, trusted=excluded.trusted, trusted_url=excluded.trusted_url,
			override_base_url=excluded.override_base_url, runtime_mode=excluded.runtime_mode, service_ref_json=excluded.service_ref_json,
			service_spec_json=excluded.service_spec_json, dev_mode=excluded.dev_mode, cached_manifest_json=excluded.cached_manifest_json,
			manifest_etag=excluded.manifest_etag, manifest_sig=excluded.manifest_sig, ui_nonce=excluded.ui_nonce,
			pending_perms_json=excluded.pending_perms_json, pending_hosts_json=excluded.pending_hosts_json,
			manifest_fetched_at=excluded.manifest_fetched_at, managed_json=excluded.managed_json, updated_at=excluded.updated_at`,
		l.ConnectorID, boolToInt(l.Enabled), boolToInt(l.Trusted), l.TrustedURL, l.OverrideBaseURL, l.RuntimeMode, compactRaw(l.ServiceRef, ""),
		compactRaw(l.ServiceSpec, ""), boolToInt(l.DevMode), compactRaw(l.CachedManifest, ""), l.ManifestETag, l.ManifestSig, l.UINonce,
		jsonListString(l.PendingPerms), jsonListString(l.PendingHosts), fetched, managed, time.Now().UTC())
	return err
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
