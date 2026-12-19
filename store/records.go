package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	MaxRecordBytes      = 1 << 20   // 1 MiB per structured record
	MaxSyncedQuotaBytes = 50 << 20  // 50 MiB synced records per module
	MaxLocalQuotaBytes  = 256 << 20 // 256 MiB local_only records per module
)

var (
	ErrRecordQuotaExceeded = errors.New("module structured storage quota exceeded")
)

type ModuleRecord struct {
	ModuleID   string            `json:"module_id"`
	Collection string            `json:"collection"`
	RecordID   string            `json:"record_id"`
	Body       map[string]any    `json:"body"`
	Secrets    map[string]string `json:"secrets,omitempty"`
	SecretsSet []string          `json:"secrets_set,omitempty"`
	FieldHLCs  map[string]string `json:"field_hlcs,omitempty"`
	IdxStr1    string            `json:"idx_str_1,omitempty"`
	IdxStr2    string            `json:"idx_str_2,omitempty"`
	IdxNum1    float64           `json:"idx_num_1,omitempty"`
	SearchText string            `json:"search_text,omitempty"`
	LocalOnly  bool              `json:"local_only,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

type RecordQuery struct {
	IdxStr1 string
	IdxStr2 string
	Num1Min *float64
	Num1Max *float64
	Search  string
	OrderBy string // updated_desc (default) | updated_asc | num1_desc | num1_asc | id_asc
	Limit   int
	Offset  int
}

type ModuleCollectionStat struct {
	ModuleID    string    `json:"module_id"`
	Collection  string    `json:"collection"`
	RecordCount int       `json:"record_count"`
	SyncedBytes int64     `json:"synced_bytes"`
	LocalBytes  int64     `json:"local_bytes"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type ModuleBlob struct {
	SHA256    string    `json:"sha256"`
	ModuleID  string    `json:"module_id"`
	SizeBytes int64     `json:"size_bytes"`
	MimeType  string    `json:"mime_type"`
	Synced    bool      `json:"synced"`
	CreatedAt time.Time `json:"created_at"`
}

func canonicalRecordEntityID(moduleID, collection, recordID string) string {
	return SyncDeterministicUUID5("module-record:" + moduleID + ":" + collection + ":" + recordID)
}

func normalizeJSONMap(in map[string]any) (string, error) {
	if in == nil {
		return "{}", nil
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	ordered := make(map[string]any, len(in))
	for _, k := range keys {
		ordered[k] = in[k]
	}
	raw, err := json.Marshal(ordered)
	if err != nil {
		return "", err
	}
	if len(raw) > MaxRecordBytes {
		return "", fmt.Errorf("record exceeds %d bytes limit", MaxRecordBytes)
	}
	return string(raw), nil
}

func deriveSearchText(explicit string, body map[string]any) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if len(body) == 0 {
		return ""
	}
	var parts []string
	keys := make([]string, 0, len(body))
	for k := range body {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch v := body[k].(type) {
		case string:
			if t := strings.TrimSpace(v); t != "" {
				parts = append(parts, t)
			}
		}
	}
	out := strings.Join(parts, " ")
	if len(out) > 16384 {
		out = out[:16384]
	}
	return out
}

func (s *Store) checkModuleQuota(moduleID, collection, recordID string, localOnly bool, incomingBytes int) error {
	localInt := 0
	limit := int64(MaxSyncedQuotaBytes)
	if localOnly {
		localInt = 1
		limit = int64(MaxLocalQuotaBytes)
	}
	var used int64
	_ = s.db.QueryRow(`
		SELECT COALESCE(SUM(LENGTH(body_json) + LENGTH(sealed_secret)), 0)
		FROM module_records
		WHERE module_id = ? AND local_only = ? AND NOT (collection = ? AND record_id = ?)
	`, moduleID, localInt, collection, recordID).Scan(&used)
	if used+int64(incomingBytes) > limit {
		return ErrRecordQuotaExceeded
	}
	return nil
}

func (s *Store) syncFTSRow(moduleID, collection, recordID, searchText string) {
	if !s.hasFTS5 {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM module_records_fts WHERE module_id = ? AND collection = ? AND record_id = ?`, moduleID, collection, recordID)
	if strings.TrimSpace(searchText) != "" {
		_, _ = s.db.Exec(`INSERT INTO module_records_fts(module_id, collection, record_id, search_text) VALUES (?, ?, ?, ?)`, moduleID, collection, recordID, searchText)
	}
}

// UpsertModuleRecord writes a local record into module_records, enforces module storage quotas,
// updates FTS5 search index, and queues a sync outbox change unless LocalOnly is true.
func (s *Store) UpsertModuleRecord(rec ModuleRecord, hlcNow string) error {
	if rec.ModuleID == "" || rec.Collection == "" || rec.RecordID == "" {
		return errors.New("module_id, collection and record_id are required")
	}
	bodyStr, err := normalizeJSONMap(rec.Body)
	if err != nil {
		return err
	}

	sealed := ""
	if len(rec.Secrets) > 0 && s.cipher != nil {
		secRaw, err := json.Marshal(rec.Secrets)
		if err != nil {
			return err
		}
		sealed, err = s.cipher.Encrypt(string(secRaw))
		if err != nil {
			return err
		}
	}

	if err := s.checkModuleQuota(rec.ModuleID, rec.Collection, rec.RecordID, rec.LocalOnly, len(bodyStr)+len(sealed)); err != nil {
		return err
	}

	existing, _ := s.GetModuleRecord(rec.ModuleID, rec.Collection, rec.RecordID)
	fieldHLCs := map[string]string{}
	if existing != nil && existing.FieldHLCs != nil {
		for k, v := range existing.FieldHLCs {
			fieldHLCs[k] = v
		}
	}
	if hlcNow == "" {
		hlcNow = fmt.Sprintf("%016d-0000-local", time.Now().UTC().UnixMilli())
	}
	for k := range rec.Body {
		fieldHLCs[k] = hlcNow
	}
	fhlcRaw, _ := json.Marshal(fieldHLCs)

	searchText := deriveSearchText(rec.SearchText, rec.Body)
	now := time.Now().UTC()
	localInt := 0
	if rec.LocalOnly {
		localInt = 1
	}

	_, err = s.db.Exec(`
		INSERT INTO module_records(
			module_id, collection, record_id, body_json, sealed_secret, field_hlcs,
			idx_str_1, idx_str_2, idx_num_1, search_text, local_only, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(module_id, collection, record_id) DO UPDATE SET
			body_json = excluded.body_json,
			sealed_secret = CASE WHEN excluded.sealed_secret != '' THEN excluded.sealed_secret ELSE module_records.sealed_secret END,
			field_hlcs = excluded.field_hlcs,
			idx_str_1 = excluded.idx_str_1,
			idx_str_2 = excluded.idx_str_2,
			idx_num_1 = excluded.idx_num_1,
			search_text = excluded.search_text,
			local_only = excluded.local_only,
			updated_at = excluded.updated_at
	`, rec.ModuleID, rec.Collection, rec.RecordID, bodyStr, sealed, string(fhlcRaw),
		rec.IdxStr1, rec.IdxStr2, rec.IdxNum1, searchText, localInt, now, now)
	if err != nil {
		return err
	}
	s.syncFTSRow(rec.ModuleID, rec.Collection, rec.RecordID, searchText)

	entityID := canonicalRecordEntityID(rec.ModuleID, rec.Collection, rec.RecordID)
	if rec.LocalOnly {
		if existing != nil && !existing.LocalOnly {
			return s.RecordSyncChange("module_data", "record", entityID, true)
		}
		return nil
	}
	return s.RecordSyncChange("module_data", "record", entityID, false)
}

// SyncApplyModuleRecord applies a remote synced record using field-level HLC merge WITHOUT
// calling RecordSyncChange, guaranteeing 0-byte second-sync convergence.
func (s *Store) SyncApplyModuleRecord(remote ModuleRecord, includeCredentials bool) error {
	existing, _ := s.GetModuleRecord(remote.ModuleID, remote.Collection, remote.RecordID)
	mergedBody := map[string]any{}
	mergedHLCs := map[string]string{}

	if existing != nil {
		for k, v := range existing.Body {
			mergedBody[k] = v
		}
		for k, v := range existing.FieldHLCs {
			mergedHLCs[k] = v
		}
	}
	for k, rv := range remote.Body {
		rHLC := remote.FieldHLCs[k]
		lHLC := mergedHLCs[k]
		if lHLC == "" || rHLC >= lHLC {
			mergedBody[k] = rv
			if rHLC != "" {
				mergedHLCs[k] = rHLC
			}
		}
	}

	bodyStr, err := normalizeJSONMap(mergedBody)
	if err != nil {
		return err
	}
	fhlcRaw, _ := json.Marshal(mergedHLCs)

	sealed := ""
	if includeCredentials && len(remote.Secrets) > 0 && s.cipher != nil {
		secRaw, _ := json.Marshal(remote.Secrets)
		sealed, _ = s.cipher.Encrypt(string(secRaw))
	}

	searchText := deriveSearchText(remote.SearchText, mergedBody)
	now := time.Now().UTC()
	_, err = s.db.Exec(`
		INSERT INTO module_records(
			module_id, collection, record_id, body_json, sealed_secret, field_hlcs,
			idx_str_1, idx_str_2, idx_num_1, search_text, local_only, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
		ON CONFLICT(module_id, collection, record_id) DO UPDATE SET
			body_json = excluded.body_json,
			sealed_secret = CASE WHEN excluded.sealed_secret != '' THEN excluded.sealed_secret ELSE module_records.sealed_secret END,
			field_hlcs = excluded.field_hlcs,
			idx_str_1 = excluded.idx_str_1,
			idx_str_2 = excluded.idx_str_2,
			idx_num_1 = excluded.idx_num_1,
			search_text = excluded.search_text,
			updated_at = excluded.updated_at
	`, remote.ModuleID, remote.Collection, remote.RecordID, bodyStr, sealed, string(fhlcRaw),
		remote.IdxStr1, remote.IdxStr2, remote.IdxNum1, searchText, now, now)
	if err == nil {
		s.syncFTSRow(remote.ModuleID, remote.Collection, remote.RecordID, searchText)
	}
	return err
}

func (s *Store) GetModuleRecord(moduleID, collection, recordID string) (*ModuleRecord, error) {
	var rec ModuleRecord
	var bodyStr, sealed, fhlcStr string
	var localInt int
	err := s.db.QueryRow(`
		SELECT module_id, collection, record_id, body_json, sealed_secret, field_hlcs,
		       idx_str_1, idx_str_2, idx_num_1, search_text, local_only, created_at, updated_at
		FROM module_records
		WHERE module_id = ? AND collection = ? AND record_id = ?
	`, moduleID, collection, recordID).Scan(
		&rec.ModuleID, &rec.Collection, &rec.RecordID, &bodyStr, &sealed, &fhlcStr,
		&rec.IdxStr1, &rec.IdxStr2, &rec.IdxNum1, &rec.SearchText, &localInt, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.LocalOnly = localInt != 0
	_ = json.Unmarshal([]byte(bodyStr), &rec.Body)
	_ = json.Unmarshal([]byte(fhlcStr), &rec.FieldHLCs)
	if sealed != "" && s.cipher != nil {
		if plain, err := s.cipher.Decrypt(sealed); err == nil {
			_ = json.Unmarshal([]byte(plain), &rec.Secrets)
			for k := range rec.Secrets {
				rec.SecretsSet = append(rec.SecretsSet, k)
			}
			sort.Strings(rec.SecretsSet)
		}
	}
	return &rec, nil
}

func (s *Store) DeleteModuleRecord(moduleID, collection, recordID string) error {
	existing, err := s.GetModuleRecord(moduleID, collection, recordID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM module_records WHERE module_id = ? AND collection = ? AND record_id = ?`, moduleID, collection, recordID)
	if err != nil {
		return err
	}
	s.syncFTSRow(moduleID, collection, recordID, "")
	if !existing.LocalOnly {
		return s.RecordSyncChange("module_data", "record", canonicalRecordEntityID(moduleID, collection, recordID), true)
	}
	return nil
}

func buildFTSPrefixQuery(raw string) string {
	var tokens []string
	for _, tok := range strings.Fields(raw) {
		clean := strings.Map(func(r rune) rune {
			if r == '"' || r == '\'' || r == '*' || r == '(' || r == ')' || r == ':' {
				return -1
			}
			return r
		}, tok)
		if clean != "" {
			tokens = append(tokens, `"`+clean+`"*`)
		}
	}
	return strings.Join(tokens, " AND ")
}

func (s *Store) QueryModuleRecords(moduleID, collection string, q RecordQuery) ([]ModuleRecord, error) {
	limit := q.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	query := `
		SELECT r.module_id, r.collection, r.record_id, r.body_json, r.field_hlcs,
		       r.idx_str_1, r.idx_str_2, r.idx_num_1, r.search_text, r.local_only, r.created_at, r.updated_at
		FROM module_records r
	`
	args := []any{}
	where := []string{"r.module_id = ?", "r.collection = ?"}
	args = append(args, moduleID, collection)

	search := strings.TrimSpace(q.Search)
	if search != "" {
		ftsExpr := buildFTSPrefixQuery(search)
		if s.hasFTS5 && ftsExpr != "" {
			query += ` JOIN module_records_fts f ON f.module_id = r.module_id AND f.collection = r.collection AND f.record_id = r.record_id`
			where = append(where, `f.search_text MATCH ?`)
			args = append(args, ftsExpr)
		} else {
			like := "%" + search + "%"
			where = append(where, `(r.search_text LIKE ? OR r.body_json LIKE ?)`)
			args = append(args, like, like)
		}
	}

	if q.IdxStr1 != "" {
		where = append(where, `r.idx_str_1 = ?`)
		args = append(args, q.IdxStr1)
	}
	if q.IdxStr2 != "" {
		where = append(where, `r.idx_str_2 = ?`)
		args = append(args, q.IdxStr2)
	}
	if q.Num1Min != nil {
		where = append(where, `r.idx_num_1 >= ?`)
		args = append(args, *q.Num1Min)
	}
	if q.Num1Max != nil {
		where = append(where, `r.idx_num_1 <= ?`)
		args = append(args, *q.Num1Max)
	}

	orderClause := "r.updated_at DESC"
	switch q.OrderBy {
	case "updated_asc":
		orderClause = "r.updated_at ASC"
	case "num1_desc":
		orderClause = "r.idx_num_1 DESC, r.updated_at DESC"
	case "num1_asc":
		orderClause = "r.idx_num_1 ASC, r.updated_at DESC"
	case "id_asc":
		orderClause = "r.record_id ASC"
	}

	query += " WHERE " + strings.Join(where, " AND ") + " ORDER BY " + orderClause + " LIMIT ? OFFSET ?"
	args = append(args, limit, max(0, q.Offset))

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ModuleRecord{}
	for rows.Next() {
		var rec ModuleRecord
		var bodyStr, fhlcStr string
		var localInt int
		if err := rows.Scan(
			&rec.ModuleID, &rec.Collection, &rec.RecordID, &bodyStr, &fhlcStr,
			&rec.IdxStr1, &rec.IdxStr2, &rec.IdxNum1, &rec.SearchText, &localInt, &rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, err
		}
		rec.LocalOnly = localInt != 0
		_ = json.Unmarshal([]byte(bodyStr), &rec.Body)
		_ = json.Unmarshal([]byte(fhlcStr), &rec.FieldHLCs)
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ListModuleCollectionStats returns per-collection record counts and storage usage (optionally filtered by moduleID).
func (s *Store) ListModuleCollectionStats(moduleID string) ([]ModuleCollectionStat, error) {
	q := `
		SELECT module_id, collection, COUNT(1),
		       COALESCE(SUM(CASE WHEN local_only = 0 THEN LENGTH(body_json) + LENGTH(sealed_secret) ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN local_only != 0 THEN LENGTH(body_json) + LENGTH(sealed_secret) ELSE 0 END), 0),
		       MAX(updated_at)
		FROM module_records
	`
	var args []any
	if strings.TrimSpace(moduleID) != "" {
		q += ` WHERE module_id = ?`
		args = append(args, strings.TrimSpace(moduleID))
	}
	q += ` GROUP BY module_id, collection ORDER BY module_id ASC, collection ASC`

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModuleCollectionStat
	for rows.Next() {
		var st ModuleCollectionStat
		var rawTime string
		if err := rows.Scan(&st.ModuleID, &st.Collection, &st.RecordCount, &st.SyncedBytes, &st.LocalBytes, &rawTime); err != nil {
			return nil, err
		}
		if t, perr := time.Parse(time.RFC3339Nano, rawTime); perr == nil {
			st.UpdatedAt = t
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// UpsertModuleBlob records metadata for a content-addressed blob stored on disk.
func (s *Store) UpsertModuleBlob(b ModuleBlob) error {
	syncedInt := 0
	if b.Synced {
		syncedInt = 1
	}
	now := b.CreatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO module_blobs(sha256, module_id, size_bytes, mime_type, synced, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(sha256) DO UPDATE SET
			synced = CASE WHEN excluded.synced != 0 THEN 1 ELSE module_blobs.synced END
	`, b.SHA256, b.ModuleID, b.SizeBytes, b.MimeType, syncedInt, now)
	return err
}

func (s *Store) GetModuleBlob(sha string) (*ModuleBlob, error) {
	var b ModuleBlob
	var syncedInt int
	err := s.db.QueryRow(`
		SELECT sha256, module_id, size_bytes, mime_type, synced, created_at
		FROM module_blobs WHERE sha256 = ?
	`, sha).Scan(&b.SHA256, &b.ModuleID, &b.SizeBytes, &b.MimeType, &syncedInt, &b.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	b.Synced = syncedInt != 0
	return &b, nil
}
