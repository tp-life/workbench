package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

const MaxRecordBytes = 1 << 20 // 1 MiB per structured record

type ModuleRecord struct {
	ModuleID   string            `json:"module_id"`
	Collection string            `json:"collection"`
	RecordID   string            `json:"record_id"`
	Body       map[string]any    `json:"body"`
	Secrets    map[string]string `json:"secrets,omitempty"`
	FieldHLCs  map[string]string `json:"field_hlcs,omitempty"`
	IdxStr1    string            `json:"idx_str_1,omitempty"`
	IdxStr2    string            `json:"idx_str_2,omitempty"`
	IdxNum1    float64           `json:"idx_num_1,omitempty"`
	LocalOnly  bool              `json:"local_only,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

type RecordQuery struct {
	IdxStr1 string
	IdxStr2 string
	Limit   int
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

// UpsertModuleRecord writes a local record into module_records and queues a sync outbox change
// unless LocalOnly is true (AGENTS.md §1.2 #1 & #4).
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

	now := time.Now().UTC()
	localInt := 0
	if rec.LocalOnly {
		localInt = 1
	}

	_, err = s.db.Exec(`
		INSERT INTO module_records(
			module_id, collection, record_id, body_json, sealed_secret, field_hlcs,
			idx_str_1, idx_str_2, idx_num_1, local_only, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(module_id, collection, record_id) DO UPDATE SET
			body_json = excluded.body_json,
			sealed_secret = CASE WHEN excluded.sealed_secret != '' THEN excluded.sealed_secret ELSE module_records.sealed_secret END,
			field_hlcs = excluded.field_hlcs,
			idx_str_1 = excluded.idx_str_1,
			idx_str_2 = excluded.idx_str_2,
			idx_num_1 = excluded.idx_num_1,
			local_only = excluded.local_only,
			updated_at = excluded.updated_at
	`, rec.ModuleID, rec.Collection, rec.RecordID, bodyStr, sealed, string(fhlcRaw),
		rec.IdxStr1, rec.IdxStr2, rec.IdxNum1, localInt, now, now)
	if err != nil {
		return err
	}

	entityID := canonicalRecordEntityID(rec.ModuleID, rec.Collection, rec.RecordID)
	if rec.LocalOnly {
		// If previously synced and switched to local_only, emit tombstone once (AGENTS.md §7.1).
		if existing != nil && !existing.LocalOnly {
			return s.RecordSyncChange("module_data", "record", entityID, true)
		}
		return nil
	}
	return s.RecordSyncChange("module_data", "record", entityID, false)
}

// SyncApplyModuleRecord applies a remote synced record using field-level HLC merge WITHOUT
// calling RecordSyncChange, guaranteeing 0-byte second-sync convergence (AGENTS.md §1.2 #2 & #5).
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

	now := time.Now().UTC()
	_, err = s.db.Exec(`
		INSERT INTO module_records(
			module_id, collection, record_id, body_json, sealed_secret, field_hlcs,
			idx_str_1, idx_str_2, idx_num_1, local_only, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
		ON CONFLICT(module_id, collection, record_id) DO UPDATE SET
			body_json = excluded.body_json,
			sealed_secret = CASE WHEN excluded.sealed_secret != '' THEN excluded.sealed_secret ELSE module_records.sealed_secret END,
			field_hlcs = excluded.field_hlcs,
			idx_str_1 = excluded.idx_str_1,
			idx_str_2 = excluded.idx_str_2,
			idx_num_1 = excluded.idx_num_1,
			updated_at = excluded.updated_at
	`, remote.ModuleID, remote.Collection, remote.RecordID, bodyStr, sealed, string(fhlcRaw),
		remote.IdxStr1, remote.IdxStr2, remote.IdxNum1, now, now)
	return err
}

func (s *Store) GetModuleRecord(moduleID, collection, recordID string) (*ModuleRecord, error) {
	var rec ModuleRecord
	var bodyStr, sealed, fhlcStr string
	var localInt int
	err := s.db.QueryRow(`
		SELECT module_id, collection, record_id, body_json, sealed_secret, field_hlcs,
		       idx_str_1, idx_str_2, idx_num_1, local_only, created_at, updated_at
		FROM module_records
		WHERE module_id = ? AND collection = ? AND record_id = ?
	`, moduleID, collection, recordID).Scan(
		&rec.ModuleID, &rec.Collection, &rec.RecordID, &bodyStr, &sealed, &fhlcStr,
		&rec.IdxStr1, &rec.IdxStr2, &rec.IdxNum1, &localInt, &rec.CreatedAt, &rec.UpdatedAt,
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
	if !existing.LocalOnly {
		return s.RecordSyncChange("module_data", "record", canonicalRecordEntityID(moduleID, collection, recordID), true)
	}
	return nil
}

func (s *Store) QueryModuleRecords(moduleID, collection string, q RecordQuery) ([]ModuleRecord, error) {
	limit := q.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	query := `
		SELECT module_id, collection, record_id, body_json, field_hlcs,
		       idx_str_1, idx_str_2, idx_num_1, local_only, created_at, updated_at
		FROM module_records
		WHERE module_id = ? AND collection = ?
	`
	args := []any{moduleID, collection}
	if q.IdxStr1 != "" {
		query += ` AND idx_str_1 = ?`
		args = append(args, q.IdxStr1)
	}
	if q.IdxStr2 != "" {
		query += ` AND idx_str_2 = ?`
		args = append(args, q.IdxStr2)
	}
	query += ` ORDER BY updated_at DESC LIMIT ?`
	args = append(args, limit)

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
			&rec.IdxStr1, &rec.IdxStr2, &rec.IdxNum1, &localInt, &rec.CreatedAt, &rec.UpdatedAt,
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
