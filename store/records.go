package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Tier 2 structured synced collections (module_records) and the content-addressed blob index
// (module_blobs).
//
// Compiled modules, plugins (ctx.db.collection) and external connectors get a zero-DDL, multi-device
// encrypted JSON document store with:
//   - extracted B-tree index columns (idx_str_1, idx_str_2, idx_num_1) and FTS5 full-text search;
//   - a sealed secrets map (sealed_secret), synced only with the sync_credentials switch on;
//   - top-level field HLCs (field_hlcs_json) for lossless offline concurrent merges;
//   - quotas: 1 MiB per document, 50 MiB synced / 256 MiB local_only per module.
//
// Sync ownership (sync module "module_data", syncer.RecordsAdapter):
//   - module_records with local_only = 0 sync, EntityID = ModuleRecordSyncID(module, collection, id);
//   - module_records with local_only = 1 stay on the device (per-device cache / scratch);
//   - module_records_fts is a rebuildable index; module_blobs is a local cache index (blob bodies
//     travel through the sync engine's blobs/module_data/<sha256> channel).

const (
	ModuleRecordMaxDocBytes    = 1 << 20   // 1 MiB per JSON document
	ModuleRecordMaxSyncedQuota = 50 << 20  // 50 MiB synced records per module
	ModuleRecordMaxLocalQuota  = 256 << 20 // 256 MiB local_only records per module
)

var (
	ErrModuleRecordTooLarge = errors.New("单条结构化记录超过 1 MiB 上限")
	ErrModuleRecordQuota    = errors.New("模块结构化数据超过配额上限（同步集合 50 MB / 仅本机集合 256 MB）")
	ErrInvalidRecordKey     = errors.New("模块、集合或记录 ID 格式不合法")
)

var (
	modOwnerRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)
	collectionRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	recordIDRe   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:@-]{0,127}$`)
)

// ModuleRecord is one structured document stored in `module_records`.
type ModuleRecord struct {
	ModuleID   string            `json:"module_id"`
	Collection string            `json:"collection"`
	ID         string            `json:"id"`
	Data       json.RawMessage   `json:"data"`
	Secrets    map[string]string `json:"secrets,omitempty"`
	SecretsSet []string          `json:"secrets_set,omitempty"`
	IdxStr1    string            `json:"idx_str_1,omitempty"`
	IdxStr2    string            `json:"idx_str_2,omitempty"`
	IdxNum1    float64           `json:"idx_num_1,omitempty"`
	SearchText string            `json:"search_text,omitempty"`
	LocalOnly  bool              `json:"local_only,omitempty"`
	FieldHLCs  map[string]string `json:"field_hlcs,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

// ModuleRecordInput specifies parameters for PutModuleRecord.
type ModuleRecordInput struct {
	ModuleID   string            `json:"module_id"`
	Collection string            `json:"collection"`
	ID         string            `json:"id"`
	Data       json.RawMessage   `json:"data"`
	Secrets    map[string]string `json:"secrets,omitempty"`
	IdxStr1    string            `json:"idx_str_1,omitempty"`
	IdxStr2    string            `json:"idx_str_2,omitempty"`
	IdxNum1    float64           `json:"idx_num_1,omitempty"`
	SearchText string            `json:"search_text,omitempty"`
	LocalOnly  bool              `json:"local_only,omitempty"`
}

// ModuleRecordPatch specifies partial top-level fields to merge into an existing (or new) record.
type ModuleRecordPatch struct {
	ModuleID     string            `json:"module_id"`
	Collection   string            `json:"collection"`
	ID           string            `json:"id"`
	Patch        map[string]any    `json:"patch"`
	Secrets      map[string]string `json:"secrets,omitempty"`
	ClearSecrets []string          `json:"clear_secrets,omitempty"`
	IdxStr1      *string           `json:"idx_str_1,omitempty"`
	IdxStr2      *string           `json:"idx_str_2,omitempty"`
	IdxNum1      *float64          `json:"idx_num_1,omitempty"`
	SearchText   *string           `json:"search_text,omitempty"`
}

// ModuleRecordQuery filters records inside a (module_id, collection) namespace.
type ModuleRecordQuery struct {
	ModuleID   string
	Collection string
	IdxStr1    string
	IdxStr2    string
	Num1Min    *float64
	Num1Max    *float64
	Search     string
	OrderBy    string // "updated_desc" (default) | "updated_asc" | "created_desc" | "num1_desc" | "num1_asc" | "id_asc"
	Limit      int
	Offset     int
	Reveal     bool // decrypt Secrets map when true (trusted plugin/connector context)
}

// ModuleCollectionStat summarizes storage usage for one (module_id, collection).
type ModuleCollectionStat struct {
	ModuleID    string    `json:"module_id"`
	Collection  string    `json:"collection"`
	RecordCount int       `json:"record_count"`
	SyncedBytes int64     `json:"synced_bytes"`
	LocalBytes  int64     `json:"local_bytes"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ModuleDataSummary summarizes per-module quota usage across Tier 2 collections.
type ModuleDataSummary struct {
	ModuleID         string                 `json:"module_id"`
	TotalRecords     int                    `json:"total_records"`
	SyncedBytes      int64                  `json:"synced_bytes"`
	SyncedQuotaBytes int64                  `json:"synced_quota_bytes"`
	LocalBytes       int64                  `json:"local_bytes"`
	LocalQuotaBytes  int64                  `json:"local_quota_bytes"`
	Collections      []ModuleCollectionStat `json:"collections"`
}

// ModuleRecordSyncID returns the canonical UUIDv5 sync EntityID for (moduleID, collection, recordID).
func ModuleRecordSyncID(moduleID, collection, recordID string) string {
	return SyncDeterministicUUID5("module-record", moduleID, collection, recordID)
}

func validateRecordTriplet(moduleID, collection, id string) error {
	if !modOwnerRe.MatchString(moduleID) || !collectionRe.MatchString(collection) || !recordIDRe.MatchString(id) {
		return ErrInvalidRecordKey
	}
	return nil
}

// NormalizeJSONDocument validates that raw is a JSON object and returns canonical sorted-key JSON.
func NormalizeJSONDocument(raw json.RawMessage) (json.RawMessage, map[string]json.RawMessage, error) {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	if len(raw) > ModuleRecordMaxDocBytes {
		return nil, nil, ErrModuleRecordTooLarge
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return nil, nil, errors.New("结构化记录 data 必须是 JSON 对象")
	}
	// Re-marshal each top-level value canonically via `any` so whitespace/key order never causes spurious diffs.
	canonMap := make(map[string]any, len(top))
	canonRawFields := make(map[string]json.RawMessage, len(top))
	for k, v := range top {
		var parsed any
		if err := json.Unmarshal(v, &parsed); err != nil {
			return nil, nil, err
		}
		canonMap[k] = parsed
		b, _ := json.Marshal(parsed)
		canonRawFields[k] = b
	}
	out, err := json.Marshal(canonMap)
	if err != nil {
		return nil, nil, err
	}
	if len(out) > ModuleRecordMaxDocBytes {
		return nil, nil, ErrModuleRecordTooLarge
	}
	return out, canonRawFields, nil
}

func (s *Store) moduleRecordUsageExcluding(moduleID, collection, exceptID string, localOnly bool) (int64, error) {
	var n sql.NullInt64
	err := s.db.QueryRow(`
		SELECT SUM(LENGTH(data_json) + IFNULL(LENGTH(sealed_secret), 0) + LENGTH(search_text) + LENGTH(id))
		FROM module_records
		WHERE module_id=? AND local_only=? AND NOT (collection=? AND id=?)
	`, moduleID, boolToInt(localOnly), collection, exceptID).Scan(&n)
	return n.Int64, err
}

func (s *Store) sealSecretMap(secrets map[string]string) ([]byte, error) {
	if len(secrets) == 0 {
		return nil, nil
	}
	cleaned := map[string]string{}
	for k, v := range secrets {
		k = strings.TrimSpace(k)
		if k != "" && v != "" {
			cleaned[k] = v
		}
	}
	if len(cleaned) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(cleaned)
	if err != nil {
		return nil, err
	}
	if s.cipher == nil {
		return raw, nil
	}
	enc, err := s.cipher.Encrypt(string(raw))
	if err != nil {
		return nil, err
	}
	return []byte(enc), nil
}

func (s *Store) openSecretMap(sealed []byte) map[string]string {
	if len(sealed) == 0 {
		return nil
	}
	plain := string(sealed)
	if s.cipher != nil {
		if dec, err := s.cipher.Decrypt(string(sealed)); err == nil {
			plain = dec
		} else {
			return nil
		}
	}
	out := map[string]string{}
	if json.Unmarshal([]byte(plain), &out) != nil {
		return nil
	}
	return out
}

func sortedSecretKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if v != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

func (s *Store) syncFTSRow(moduleID, collection, id, searchText string, dataJSON json.RawMessage) {
	_, _ = s.db.Exec(`DELETE FROM module_records_fts WHERE module_id=? AND collection=? AND record_id=?`, moduleID, collection, id)
	body := strings.TrimSpace(searchText)
	if body == "" {
		// Extract string leaves from top-level JSON fields so FTS5 works out of the box.
		var m map[string]any
		if json.Unmarshal(dataJSON, &m) == nil {
			var parts []string
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if sv, ok := m[k].(string); ok && sv != "" && len(sv) <= 4096 {
					parts = append(parts, sv)
				}
			}
			body = strings.Join(parts, " ")
		}
	}
	if body != "" {
		_, _ = s.db.Exec(`INSERT INTO module_records_fts (module_id, collection, record_id, search_body) VALUES (?, ?, ?, ?)`,
			moduleID, collection, id, body)
	}
}

func (s *Store) nextRecordHLC() string {
	return s.NextSyncHLC(time.Now())
}

func equalSecretMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if b[k] != va {
			return false
		}
	}
	return true
}

func computeUpdatedFieldHLCs(oldFields map[string]json.RawMessage, oldHLCs map[string]string, newFields map[string]json.RawMessage, oldSecrets, newSecrets map[string]string, stamp string) map[string]string {
	out := make(map[string]string, len(newFields)+1)
	for k, nv := range newFields {
		if ov, existed := oldFields[k]; existed && string(ov) == string(nv) {
			if prev := oldHLCs[k]; prev != "" {
				out[k] = prev
				continue
			}
		}
		out[k] = stamp
	}
	if equalSecretMaps(oldSecrets, newSecrets) {
		if prev := oldHLCs["__secrets"]; prev != "" {
			out["__secrets"] = prev
		} else if len(newSecrets) > 0 {
			out["__secrets"] = stamp
		}
	} else {
		out["__secrets"] = stamp
	}
	return out
}

// PutModuleRecord creates or replaces a structured document and records a sync outbox entry when !in.LocalOnly.
func (s *Store) PutModuleRecord(in ModuleRecordInput, reveal bool) (*ModuleRecord, error) {
	in.ModuleID = strings.TrimSpace(in.ModuleID)
	in.Collection = strings.TrimSpace(in.Collection)
	in.ID = strings.TrimSpace(in.ID)
	if err := validateRecordTriplet(in.ModuleID, in.Collection, in.ID); err != nil {
		return nil, err
	}
	normData, newFields, err := NormalizeJSONDocument(in.Data)
	if err != nil {
		return nil, err
	}

	existing, err := s.GetModuleRecord(in.ModuleID, in.Collection, in.ID, true)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}

	// Merge secrets: if in.Secrets is nil and existing had secrets, preserve existing secrets; if provided, empty string keeps existing key.
	mergedSecrets := map[string]string{}
	if existing != nil {
		for k, v := range existing.Secrets {
			mergedSecrets[k] = v
		}
	}
	for k, v := range in.Secrets {
		if v != "" {
			mergedSecrets[k] = v
		}
	}
	sealed, err := s.sealSecretMap(mergedSecrets)
	if err != nil {
		return nil, err
	}

	used, err := s.moduleRecordUsageExcluding(in.ModuleID, in.Collection, in.ID, in.LocalOnly)
	if err != nil {
		return nil, err
	}
	added := int64(len(normData) + len(sealed) + len(in.SearchText) + len(in.ID))
	limit := int64(ModuleRecordMaxSyncedQuota)
	if in.LocalOnly {
		limit = ModuleRecordMaxLocalQuota
	}
	if used+added > limit {
		return nil, ErrModuleRecordQuota
	}

	var oldFields map[string]json.RawMessage
	var oldHLCs map[string]string
	var oldSecrets map[string]string
	createdAt := time.Now().UTC()
	if existing != nil {
		createdAt = existing.CreatedAt
		_, oldFields, _ = NormalizeJSONDocument(existing.Data)
		oldHLCs = existing.FieldHLCs
		oldSecrets = existing.Secrets
		// Switching a previously synced record to local_only emits a tombstone so remote peers remove the stale copy.
		if !existing.LocalOnly && in.LocalOnly {
			_ = s.RecordSyncChange(RecordsSyncModule, "record", ModuleRecordSyncID(in.ModuleID, in.Collection, in.ID), true)
		}
	}

	now := time.Now().UTC()
	stamp := s.nextRecordHLC()
	fieldHLCs := computeUpdatedFieldHLCs(oldFields, oldHLCs, newFields, oldSecrets, mergedSecrets, stamp)
	hlcJSON, _ := json.Marshal(fieldHLCs)

	_, err = s.db.Exec(`
		INSERT INTO module_records (
			module_id, collection, id, data_json, sealed_secret,
			idx_str_1, idx_str_2, idx_num_1, search_text, local_only,
			field_hlcs_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(module_id, collection, id) DO UPDATE SET
			data_json=excluded.data_json,
			sealed_secret=excluded.sealed_secret,
			idx_str_1=excluded.idx_str_1,
			idx_str_2=excluded.idx_str_2,
			idx_num_1=excluded.idx_num_1,
			search_text=excluded.search_text,
			local_only=excluded.local_only,
			field_hlcs_json=excluded.field_hlcs_json,
			updated_at=excluded.updated_at
	`, in.ModuleID, in.Collection, in.ID, string(normData), sealed,
		in.IdxStr1, in.IdxStr2, in.IdxNum1, in.SearchText, boolToInt(in.LocalOnly),
		string(hlcJSON), createdAt, now)
	if err != nil {
		return nil, err
	}
	s.syncFTSRow(in.ModuleID, in.Collection, in.ID, in.SearchText, normData)

	if !in.LocalOnly {
		_ = s.RecordSyncChange(RecordsSyncModule, "record", ModuleRecordSyncID(in.ModuleID, in.Collection, in.ID), false)
	}
	return s.GetModuleRecord(in.ModuleID, in.Collection, in.ID, reveal)
}

// PatchModuleRecord merges top-level fields in p.Patch into an existing record (or creates one if absent),
// advancing only the modified top-level keys' HLCs. Setting a key to nil deletes that top-level key.
func (s *Store) PatchModuleRecord(p ModuleRecordPatch, reveal bool) (*ModuleRecord, error) {
	p.ModuleID = strings.TrimSpace(p.ModuleID)
	p.Collection = strings.TrimSpace(p.Collection)
	p.ID = strings.TrimSpace(p.ID)
	if err := validateRecordTriplet(p.ModuleID, p.Collection, p.ID); err != nil {
		return nil, err
	}
	existing, err := s.GetModuleRecord(p.ModuleID, p.Collection, p.ID, true)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}

	doc := map[string]any{}
	var localOnly bool
	var s1, s2, stext string
	var n1 float64
	secrets := map[string]string{}
	if existing != nil {
		_ = json.Unmarshal(existing.Data, &doc)
		localOnly = existing.LocalOnly
		s1, s2, n1, stext = existing.IdxStr1, existing.IdxStr2, existing.IdxNum1, existing.SearchText
		for k, v := range existing.Secrets {
			secrets[k] = v
		}
	}
	for k, v := range p.Patch {
		if v == nil {
			delete(doc, k)
		} else {
			doc[k] = v
		}
	}
	for _, ck := range p.ClearSecrets {
		delete(secrets, ck)
	}
	for k, v := range p.Secrets {
		if v != "" {
			secrets[k] = v
		}
	}
	if p.IdxStr1 != nil {
		s1 = *p.IdxStr1
	}
	if p.IdxStr2 != nil {
		s2 = *p.IdxStr2
	}
	if p.IdxNum1 != nil {
		n1 = *p.IdxNum1
	}
	if p.SearchText != nil {
		stext = *p.SearchText
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}

	// Write directly so ClearSecrets also takes effect cleanly.
	normData, newFields, err := NormalizeJSONDocument(raw)
	if err != nil {
		return nil, err
	}
	sealed, err := s.sealSecretMap(secrets)
	if err != nil {
		return nil, err
	}
	used, err := s.moduleRecordUsageExcluding(p.ModuleID, p.Collection, p.ID, localOnly)
	if err != nil {
		return nil, err
	}
	limit := int64(ModuleRecordMaxSyncedQuota)
	if localOnly {
		limit = ModuleRecordMaxLocalQuota
	}
	if used+int64(len(normData)+len(sealed)+len(stext)+len(p.ID)) > limit {
		return nil, ErrModuleRecordQuota
	}

	var oldFields map[string]json.RawMessage
	var oldHLCs map[string]string
	var oldSecrets map[string]string
	createdAt := time.Now().UTC()
	if existing != nil {
		createdAt = existing.CreatedAt
		_, oldFields, _ = NormalizeJSONDocument(existing.Data)
		oldHLCs = existing.FieldHLCs
		oldSecrets = existing.Secrets
	}
	now := time.Now().UTC()
	stamp := s.nextRecordHLC()
	fieldHLCs := computeUpdatedFieldHLCs(oldFields, oldHLCs, newFields, oldSecrets, secrets, stamp)
	hlcJSON, _ := json.Marshal(fieldHLCs)

	_, err = s.db.Exec(`
		INSERT INTO module_records (
			module_id, collection, id, data_json, sealed_secret,
			idx_str_1, idx_str_2, idx_num_1, search_text, local_only,
			field_hlcs_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(module_id, collection, id) DO UPDATE SET
			data_json=excluded.data_json,
			sealed_secret=excluded.sealed_secret,
			idx_str_1=excluded.idx_str_1,
			idx_str_2=excluded.idx_str_2,
			idx_num_1=excluded.idx_num_1,
			search_text=excluded.search_text,
			field_hlcs_json=excluded.field_hlcs_json,
			updated_at=excluded.updated_at
	`, p.ModuleID, p.Collection, p.ID, string(normData), sealed,
		s1, s2, n1, stext, boolToInt(localOnly), string(hlcJSON), createdAt, now)
	if err != nil {
		return nil, err
	}
	s.syncFTSRow(p.ModuleID, p.Collection, p.ID, stext, normData)
	if !localOnly {
		_ = s.RecordSyncChange(RecordsSyncModule, "record", ModuleRecordSyncID(p.ModuleID, p.Collection, p.ID), false)
	}
	return s.GetModuleRecord(p.ModuleID, p.Collection, p.ID, reveal)
}

func (s *Store) scanModuleRecord(sc scanner, reveal bool) (*ModuleRecord, error) {
	var rec ModuleRecord
	var dataStr, hlcStr string
	var sealed []byte
	var localInt int
	if err := sc.Scan(
		&rec.ModuleID, &rec.Collection, &rec.ID, &dataStr, &sealed,
		&rec.IdxStr1, &rec.IdxStr2, &rec.IdxNum1, &rec.SearchText, &localInt,
		&hlcStr, &rec.CreatedAt, &rec.UpdatedAt,
	); err != nil {
		return nil, err
	}
	rec.LocalOnly = localInt != 0
	if dataStr == "" {
		rec.Data = json.RawMessage(`{}`)
	} else {
		rec.Data = json.RawMessage(dataStr)
	}
	rec.FieldHLCs = map[string]string{}
	if hlcStr != "" {
		_ = json.Unmarshal([]byte(hlcStr), &rec.FieldHLCs)
	}
	secMap := s.openSecretMap(sealed)
	rec.SecretsSet = sortedSecretKeys(secMap)
	if reveal && len(secMap) > 0 {
		rec.Secrets = secMap
	}
	return &rec, nil
}

const moduleRecordCols = `module_id, collection, id, data_json, sealed_secret,
	idx_str_1, idx_str_2, idx_num_1, search_text, local_only,
	field_hlcs_json, created_at, updated_at`

// GetModuleRecord returns one structured document or ErrNotFound.
func (s *Store) GetModuleRecord(moduleID, collection, id string, reveal bool) (*ModuleRecord, error) {
	row := s.db.QueryRow(`SELECT `+moduleRecordCols+` FROM module_records WHERE module_id=? AND collection=? AND id=?`,
		moduleID, collection, id)
	rec, err := s.scanModuleRecord(row, reveal)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return rec, err
}

// DeleteModuleRecord deletes a record locally and records a sync tombstone when it was synced.
func (s *Store) DeleteModuleRecord(moduleID, collection, id string) (bool, error) {
	cur, err := s.GetModuleRecord(moduleID, collection, id, false)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := s.db.Exec(`DELETE FROM module_records WHERE module_id=? AND collection=? AND id=?`, moduleID, collection, id); err != nil {
		return false, err
	}
	_, _ = s.db.Exec(`DELETE FROM module_records_fts WHERE module_id=? AND collection=? AND record_id=?`, moduleID, collection, id)
	if !cur.LocalOnly {
		_ = s.RecordSyncChange(RecordsSyncModule, "record", ModuleRecordSyncID(moduleID, collection, id), true)
	}
	return true, nil
}

func buildModuleRecordsFTSQuery(raw string) string {
	var tokens []string
	for _, tok := range strings.Fields(raw) {
		clean := strings.Map(func(r rune) rune {
			switch r {
			case '"', '\'', '*', '(', ')', ':', '^', '+', '-':
				return ' '
			default:
				return r
			}
		}, tok)
		for _, sub := range strings.Fields(clean) {
			tokens = append(tokens, `"`+sub+`"*`)
		}
	}
	return strings.Join(tokens, " AND ")
}

func hasNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

// QueryModuleRecords executes a filtered B-tree / FTS5 query inside (q.ModuleID, q.Collection).
// If q.Collection == "", returns records across all collections of q.ModuleID (or all modules if q.ModuleID == "").
func (s *Store) QueryModuleRecords(q ModuleRecordQuery) ([]ModuleRecord, int, error) {
	baseConds := make([]string, 0, 6)
	baseArgs := make([]any, 0, 6)
	if q.ModuleID != "" {
		baseConds = append(baseConds, "r.module_id = ?")
		baseArgs = append(baseArgs, q.ModuleID)
	}
	if q.Collection != "" {
		baseConds = append(baseConds, "r.collection = ?")
		baseArgs = append(baseArgs, q.Collection)
	}
	if q.IdxStr1 != "" {
		baseConds = append(baseConds, "r.idx_str_1 = ?")
		baseArgs = append(baseArgs, q.IdxStr1)
	}
	if q.IdxStr2 != "" {
		baseConds = append(baseConds, "r.idx_str_2 = ?")
		baseArgs = append(baseArgs, q.IdxStr2)
	}
	if q.Num1Min != nil {
		baseConds = append(baseConds, "r.idx_num_1 >= ?")
		baseArgs = append(baseArgs, *q.Num1Min)
	}
	if q.Num1Max != nil {
		baseConds = append(baseConds, "r.idx_num_1 <= ?")
		baseArgs = append(baseArgs, *q.Num1Max)
	}

	search := strings.TrimSpace(q.Search)
	conds := append([]string{}, baseConds...)
	args := append([]any{}, baseArgs...)
	usedFTS := false

	if search != "" {
		if ftsExpr := buildModuleRecordsFTSQuery(search); ftsExpr != "" {
			usedFTS = true
			conds = append(conds, "((r.module_id, r.collection, r.id) IN (SELECT f.module_id, f.collection, f.record_id FROM module_records_fts f WHERE f.search_body MATCH ?) OR r.id LIKE ?)")
			args = append(args, ftsExpr, "%"+search+"%")
		} else {
			like := "%" + search + "%"
			conds = append(conds, "(r.id LIKE ? OR r.search_text LIKE ? OR r.data_json LIKE ?)")
			args = append(args, like, like, like)
		}
	}

	buildWhere := func(cs []string) string {
		if len(cs) == 0 {
			return ""
		}
		return " WHERE " + strings.Join(cs, " AND ")
	}
	where := buildWhere(conds)

	var total int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM module_records r`+where, args...).Scan(&total)
	if usedFTS && (err != nil || (total == 0 && hasNonASCII(search))) {
		// Fallback to substring LIKE if FTS5 failed or non-ASCII (CJK) mid-token substring was queried.
		like := "%" + search + "%"
		conds = append(append([]string{}, baseConds...), "(r.id LIKE ? OR r.search_text LIKE ? OR r.data_json LIKE ?)")
		args = append(append([]any{}, baseArgs...), like, like, like)
		where = buildWhere(conds)
		if err = s.db.QueryRow(`SELECT COUNT(*) FROM module_records r`+where, args...).Scan(&total); err != nil {
			return nil, 0, err
		}
	} else if err != nil {
		return nil, 0, err
	}

	orderClause := " ORDER BY r.updated_at DESC, r.id ASC"
	switch q.OrderBy {
	case "updated_asc":
		orderClause = " ORDER BY r.updated_at ASC, r.id ASC"
	case "created_desc":
		orderClause = " ORDER BY r.created_at DESC, r.id ASC"
	case "num1_desc":
		orderClause = " ORDER BY r.idx_num_1 DESC, r.id ASC"
	case "num1_asc":
		orderClause = " ORDER BY r.idx_num_1 ASC, r.id ASC"
	case "id_asc":
		orderClause = " ORDER BY r.id ASC"
	}

	limit := q.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}

	querySQL := `SELECT r.module_id, r.collection, r.id, r.data_json, r.sealed_secret,
		r.idx_str_1, r.idx_str_2, r.idx_num_1, r.search_text, r.local_only,
		r.field_hlcs_json, r.created_at, r.updated_at
		FROM module_records r` + where + orderClause + ` LIMIT ? OFFSET ?`
	qArgs := append(append([]any{}, args...), limit, offset)

	rows, err := s.db.Query(querySQL, qArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]ModuleRecord, 0)
	for rows.Next() {
		rec, err := s.scanModuleRecord(rows, q.Reveal)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *rec)
	}
	return out, total, rows.Err()
}

// ListSyncedModuleRecords returns all non-local_only records in deterministic key order for sync export.
func (s *Store) ListSyncedModuleRecords() ([]ModuleRecord, error) {
	rows, err := s.db.Query(`SELECT ` + moduleRecordCols + ` FROM module_records WHERE local_only=0 ORDER BY module_id, collection, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModuleRecord
	for rows.Next() {
		rec, err := s.scanModuleRecord(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, *rec)
	}
	return out, rows.Err()
}

// FindModuleRecordBySyncID resolves a sync EntityID back to its local (module_id, collection, id) triplet.
func (s *Store) FindModuleRecordBySyncID(entityID string, reveal bool) (*ModuleRecord, error) {
	rows, err := s.db.Query(`SELECT module_id, collection, id FROM module_records WHERE local_only=0`)
	if err != nil {
		return nil, err
	}
	var hitMod, hitCol, hitID string
	found := false
	for rows.Next() {
		var mod, col, id string
		if err := rows.Scan(&mod, &col, &id); err == nil {
			if ModuleRecordSyncID(mod, col, id) == entityID {
				hitMod, hitCol, hitID = mod, col, id
				found = true
				break
			}
		}
	}
	rows.Close()
	if !found {
		return nil, ErrNotFound
	}
	return s.GetModuleRecord(hitMod, hitCol, hitID, reveal)
}

// SyncUpsertModuleRecord writes a synced/merged record WITHOUT emitting to sync_outbox (strict anti-loop, AGENTS.md #2).
func (s *Store) SyncUpsertModuleRecord(rec ModuleRecord, includeCredentials bool) error {
	if err := validateRecordTriplet(rec.ModuleID, rec.Collection, rec.ID); err != nil {
		return err
	}
	normData, _, err := NormalizeJSONDocument(rec.Data)
	if err != nil {
		return err
	}

	existing, err := s.GetModuleRecord(rec.ModuleID, rec.Collection, rec.ID, true)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	// Never overwrite a local_only record with remote sync state.
	if existing != nil && existing.LocalOnly {
		return nil
	}

	mergedSecrets := map[string]string{}
	if existing != nil {
		for k, v := range existing.Secrets {
			mergedSecrets[k] = v
		}
	}
	if includeCredentials {
		mergedSecrets = rec.Secrets
	}
	sealed, err := s.sealSecretMap(mergedSecrets)
	if err != nil {
		return err
	}

	createdAt := rec.CreatedAt
	if createdAt.IsZero() {
		if existing != nil && !existing.CreatedAt.IsZero() {
			createdAt = existing.CreatedAt
		} else {
			createdAt = time.Now().UTC()
		}
	}
	updatedAt := rec.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	if rec.FieldHLCs == nil {
		rec.FieldHLCs = map[string]string{}
	}
	hlcJSON, _ := json.Marshal(rec.FieldHLCs)

	_, err = s.db.Exec(`
		INSERT INTO module_records (
			module_id, collection, id, data_json, sealed_secret,
			idx_str_1, idx_str_2, idx_num_1, search_text, local_only,
			field_hlcs_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)
		ON CONFLICT(module_id, collection, id) DO UPDATE SET
			data_json=excluded.data_json,
			sealed_secret=excluded.sealed_secret,
			idx_str_1=excluded.idx_str_1,
			idx_str_2=excluded.idx_str_2,
			idx_num_1=excluded.idx_num_1,
			search_text=excluded.search_text,
			field_hlcs_json=excluded.field_hlcs_json,
			updated_at=excluded.updated_at
	`, rec.ModuleID, rec.Collection, rec.ID, string(normData), sealed,
		rec.IdxStr1, rec.IdxStr2, rec.IdxNum1, rec.SearchText,
		string(hlcJSON), createdAt.UTC(), updatedAt.UTC())
	if err != nil {
		return err
	}
	s.syncFTSRow(rec.ModuleID, rec.Collection, rec.ID, rec.SearchText, normData)
	return nil
}

// SyncDeleteModuleRecord removes a synced record WITHOUT emitting to sync_outbox (strict anti-loop).
func (s *Store) SyncDeleteModuleRecord(moduleID, collection, id string) error {
	existing, err := s.GetModuleRecord(moduleID, collection, id, false)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if existing.LocalOnly {
		return nil
	}
	_, err = s.db.Exec(`DELETE FROM module_records WHERE module_id=? AND collection=? AND id=?`, moduleID, collection, id)
	_, _ = s.db.Exec(`DELETE FROM module_records_fts WHERE module_id=? AND collection=? AND record_id=?`, moduleID, collection, id)
	return err
}

// PurgeModuleRecords removes all records belonging to moduleID (called when uninstalling a plugin with purge_data=true).
func (s *Store) PurgeModuleRecords(moduleID string) error {
	rows, err := s.db.Query(`SELECT collection, id, local_only FROM module_records WHERE module_id=?`, moduleID)
	if err != nil {
		return err
	}
	type item struct {
		col   string
		id    string
		local bool
	}
	var list []item
	for rows.Next() {
		var col, id string
		var loc int
		if rows.Scan(&col, &id, &loc) == nil {
			list = append(list, item{col: col, id: id, local: loc != 0})
		}
	}
	rows.Close()
	if _, err := s.db.Exec(`DELETE FROM module_records WHERE module_id=?`, moduleID); err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM module_records_fts WHERE module_id=?`, moduleID)
	for _, it := range list {
		if !it.local {
			_ = s.RecordSyncChange(RecordsSyncModule, "record", ModuleRecordSyncID(moduleID, it.col, it.id), true)
		}
	}
	return nil
}

// ModuleRecordsStats returns per-module and per-collection storage usage across `module_records`.
func (s *Store) ModuleRecordsStats() ([]ModuleDataSummary, error) {
	rows, err := s.db.Query(`
		SELECT
			module_id,
			collection,
			COUNT(*),
			SUM(CASE WHEN local_only=0 THEN LENGTH(data_json) + IFNULL(LENGTH(sealed_secret), 0) + LENGTH(search_text) + LENGTH(id) ELSE 0 END),
			SUM(CASE WHEN local_only=1 THEN LENGTH(data_json) + IFNULL(LENGTH(sealed_secret), 0) + LENGTH(search_text) + LENGTH(id) ELSE 0 END),
			MAX(updated_at)
		FROM module_records
		GROUP BY module_id, collection
		ORDER BY module_id, collection
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byMod := map[string]*ModuleDataSummary{}
	var order []string
	for rows.Next() {
		var cs ModuleCollectionStat
		var synced, local sql.NullInt64
		var updStr any
		if err := rows.Scan(&cs.ModuleID, &cs.Collection, &cs.RecordCount, &synced, &local, &updStr); err != nil {
			return nil, err
		}
		cs.SyncedBytes = synced.Int64
		cs.LocalBytes = local.Int64
		switch v := updStr.(type) {
		case time.Time:
			cs.UpdatedAt = v
		case string:
			if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
				cs.UpdatedAt = t
			} else if t, err := time.Parse("2006-01-02 15:04:05.999999999-07:00", v); err == nil {
				cs.UpdatedAt = t
			}
		}
		sum, exists := byMod[cs.ModuleID]
		if !exists {
			sum = &ModuleDataSummary{
				ModuleID:         cs.ModuleID,
				SyncedQuotaBytes: ModuleRecordMaxSyncedQuota,
				LocalQuotaBytes:  ModuleRecordMaxLocalQuota,
				Collections:      []ModuleCollectionStat{},
			}
			byMod[cs.ModuleID] = sum
			order = append(order, cs.ModuleID)
		}
		sum.TotalRecords += cs.RecordCount
		sum.SyncedBytes += cs.SyncedBytes
		sum.LocalBytes += cs.LocalBytes
		sum.Collections = append(sum.Collections, cs)
	}
	out := make([]ModuleDataSummary, 0, len(order))
	for _, m := range order {
		out = append(out, *byMod[m])
	}
	return out, rows.Err()
}

// ModuleBlob records metadata for one content-addressed blob in `module_blobs`.
type ModuleBlob struct {
	SHA256    string    `json:"sha256"`
	ModuleID  string    `json:"module_id"`
	Size      int64     `json:"size"`
	MIME      string    `json:"mime"`
	Synced    bool      `json:"synced"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Store) UpsertModuleBlobMeta(b ModuleBlob) error {
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now().UTC()
	}
	if b.MIME == "" {
		b.MIME = "application/octet-stream"
	}
	_, err := s.db.Exec(`
		INSERT INTO module_blobs (sha256, module_id, size, mime, synced, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(sha256) DO UPDATE SET synced = MAX(module_blobs.synced, excluded.synced)
	`, b.SHA256, b.ModuleID, b.Size, b.MIME, boolToInt(b.Synced), b.CreatedAt)
	return err
}

func (s *Store) GetModuleBlobMeta(sha string) (*ModuleBlob, error) {
	var b ModuleBlob
	var synced int
	err := s.db.QueryRow(`SELECT sha256, module_id, size, mime, synced, created_at FROM module_blobs WHERE sha256=?`, sha).
		Scan(&b.SHA256, &b.ModuleID, &b.Size, &b.MIME, &synced, &b.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	b.Synced = synced != 0
	return &b, err
}

func (s *Store) DeleteModuleBlobMeta(sha string) error {
	_, err := s.db.Exec(`DELETE FROM module_blobs WHERE sha256=?`, sha)
	return err
}
