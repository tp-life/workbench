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
	ModuleID     string            `json:"module_id"`
	Collection   string            `json:"collection"`
	RecordID     string            `json:"record_id"`
	Body         map[string]any    `json:"body"`
	Secrets      map[string]string `json:"secrets,omitempty"`
	ClearSecrets bool              `json:"clear_secrets,omitempty"`
	SecretsSet   []string          `json:"secrets_set,omitempty"`
	FieldHLCs    map[string]string `json:"field_hlcs,omitempty"`
	IdxStr1      string            `json:"idx_str_1,omitempty"`
	IdxStr2      string            `json:"idx_str_2,omitempty"`
	IdxNum1      float64           `json:"idx_num_1,omitempty"`
	SearchText   string            `json:"search_text,omitempty"`
	LocalOnly    bool              `json:"local_only,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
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

// ModuleRecordSyncID returns the canonical UUIDv5 sync EntityID identical to internal/store.ModuleRecordSyncID.
func ModuleRecordSyncID(moduleID, collection, recordID string) string {
	return SyncDeterministicUUID5("module-record", moduleID, collection, recordID)
}

func canonicalRecordEntityID(moduleID, collection, recordID string) string {
	return ModuleRecordSyncID(moduleID, collection, recordID)
}

func compareHLC(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return -1
	}
	if b == "" {
		return 1
	}
	pa := strings.SplitN(a, "-", 3)
	pb := strings.SplitN(b, "-", 3)
	if len(pa) >= 2 && len(pb) >= 2 {
		if len(pa[0]) != len(pb[0]) {
			if len(pa[0]) < len(pb[0]) {
				return -1
			}
			return 1
		}
		if pa[0] != pb[0] {
			if pa[0] < pb[0] {
				return -1
			}
			return 1
		}
		if len(pa[1]) != len(pb[1]) {
			if len(pa[1]) < len(pb[1]) {
				return -1
			}
			return 1
		}
		if pa[1] != pb[1] {
			if pa[1] < pb[1] {
				return -1
			}
			return 1
		}
	}
	if a < b {
		return -1
	}
	return 1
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
	q := fmt.Sprintf(`
		SELECT COALESCE(SUM(LENGTH(%s) + COALESCE(LENGTH(sealed_secret), 0)), 0)
		FROM module_records
		WHERE module_id = ? AND local_only = ? AND NOT (collection = ? AND %s = ?)
	`, s.recBodyCol, s.recIDCol)
	_ = s.db.QueryRow(q, moduleID, localInt, collection, recordID).Scan(&used)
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
		q := fmt.Sprintf(`INSERT INTO module_records_fts(module_id, collection, record_id, %s) VALUES (?, ?, ?, ?)`, s.ftsBodyCol)
		_, _ = s.db.Exec(q, moduleID, collection, recordID, searchText)
	}
}

func canonicalValueEqual(a, b any) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(ja) == string(jb)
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

	clearSecrets := rec.ClearSecrets || (rec.Secrets != nil && len(rec.Secrets) == 0)
	sealed := ""
	if !clearSecrets && len(rec.Secrets) > 0 && s.cipher != nil {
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
		hlcNow = s.NextSyncHLC(time.Now())
	}
	for k, nv := range rec.Body {
		delete(fieldHLCs, "del:"+k)
		if existing != nil {
			if ov, existed := existing.Body[k]; existed && canonicalValueEqual(ov, nv) && fieldHLCs[k] != "" {
				continue
			}
		}
		fieldHLCs[k] = hlcNow
	}
	if existing != nil {
		for oldK := range existing.Body {
			if _, stillPresent := rec.Body[oldK]; !stillPresent {
				delete(fieldHLCs, oldK)
				fieldHLCs["del:"+oldK] = hlcNow
			}
		}
	}
	fhlcRaw, _ := json.Marshal(fieldHLCs)

	searchText := deriveSearchText(rec.SearchText, rec.Body)
	now := time.Now().UTC()
	localInt := 0
	if rec.LocalOnly {
		localInt = 1
	}
	clearSecInt := 0
	if clearSecrets {
		clearSecInt = 1
	}

	upsertSQL := fmt.Sprintf(`
		INSERT INTO module_records(
			module_id, collection, %[1]s, %[2]s, sealed_secret, %[3]s,
			idx_str_1, idx_str_2, idx_num_1, search_text, local_only, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(module_id, collection, %[1]s) DO UPDATE SET
			%[2]s = excluded.%[2]s,
			sealed_secret = CASE WHEN ? != 0 THEN '' WHEN excluded.sealed_secret != '' THEN excluded.sealed_secret ELSE module_records.sealed_secret END,
			%[3]s = excluded.%[3]s,
			idx_str_1 = excluded.idx_str_1,
			idx_str_2 = excluded.idx_str_2,
			idx_num_1 = excluded.idx_num_1,
			search_text = excluded.search_text,
			local_only = excluded.local_only,
			updated_at = excluded.updated_at
	`, s.recIDCol, s.recBodyCol, s.recHLCCol)
	_, err = s.db.Exec(upsertSQL, rec.ModuleID, rec.Collection, rec.RecordID, bodyStr, sealed, string(fhlcRaw),
		rec.IdxStr1, rec.IdxStr2, rec.IdxNum1, searchText, localInt, now, now, clearSecInt)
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
	if existing != nil && existing.LocalOnly {
		return nil
	}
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
		lDelHLC := mergedHLCs["del:"+k]
		if (lHLC == "" || compareHLC(rHLC, lHLC) >= 0) && (lDelHLC == "" || compareHLC(rHLC, lDelHLC) >= 0) {
			mergedBody[k] = rv
			delete(mergedHLCs, "del:"+k)
			if rHLC != "" {
				mergedHLCs[k] = rHLC
			}
		}
	}
	for fk, delHLC := range remote.FieldHLCs {
		if !strings.HasPrefix(fk, "del:") || delHLC == "" {
			continue
		}
		fieldKey := strings.TrimPrefix(fk, "del:")
		lHLC := mergedHLCs[fieldKey]
		if lHLC == "" || compareHLC(delHLC, lHLC) > 0 {
			delete(mergedBody, fieldKey)
			delete(mergedHLCs, fieldKey)
			if prevDel := mergedHLCs[fk]; prevDel == "" || compareHLC(delHLC, prevDel) > 0 {
				mergedHLCs[fk] = delHLC
			}
		}
	}

	bodyStr, err := normalizeJSONMap(mergedBody)
	if err != nil {
		return err
	}
	fhlcRaw, _ := json.Marshal(mergedHLCs)

	clearSecInt := 0
	sealed := ""
	if includeCredentials {
		if len(remote.Secrets) == 0 && (remote.ClearSecrets || remote.Secrets != nil) {
			clearSecInt = 1
		} else if len(remote.Secrets) > 0 && s.cipher != nil {
			secRaw, _ := json.Marshal(remote.Secrets)
			sealed, _ = s.cipher.Encrypt(string(secRaw))
		}
	}

	searchText := deriveSearchText(remote.SearchText, mergedBody)
	now := time.Now().UTC()
	createdAt := now
	if !remote.CreatedAt.IsZero() {
		createdAt = remote.CreatedAt.UTC()
	}
	applySQL := fmt.Sprintf(`
		INSERT INTO module_records(
			module_id, collection, %[1]s, %[2]s, sealed_secret, %[3]s,
			idx_str_1, idx_str_2, idx_num_1, search_text, local_only, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
		ON CONFLICT(module_id, collection, %[1]s) DO UPDATE SET
			%[2]s = excluded.%[2]s,
			sealed_secret = CASE WHEN ? != 0 THEN '' WHEN excluded.sealed_secret != '' THEN excluded.sealed_secret ELSE module_records.sealed_secret END,
			%[3]s = excluded.%[3]s,
			idx_str_1 = excluded.idx_str_1,
			idx_str_2 = excluded.idx_str_2,
			idx_num_1 = excluded.idx_num_1,
			search_text = excluded.search_text,
			updated_at = excluded.updated_at
	`, s.recIDCol, s.recBodyCol, s.recHLCCol)
	_, err = s.db.Exec(applySQL, remote.ModuleID, remote.Collection, remote.RecordID, bodyStr, sealed, string(fhlcRaw),
		remote.IdxStr1, remote.IdxStr2, remote.IdxNum1, searchText, createdAt, now, clearSecInt)
	if err == nil {
		s.syncFTSRow(remote.ModuleID, remote.Collection, remote.RecordID, searchText)
	}
	return err
}

func (s *Store) GetModuleRecord(moduleID, collection, recordID string) (*ModuleRecord, error) {
	var rec ModuleRecord
	var bodyStr, fhlcStr string
	var sealedBytes []byte
	var localInt int
	q := fmt.Sprintf(`
		SELECT module_id, collection, %s, %s, COALESCE(sealed_secret, ''), %s,
		       idx_str_1, idx_str_2, idx_num_1, search_text, local_only, created_at, updated_at
		FROM module_records
		WHERE module_id = ? AND collection = ? AND %s = ?
	`, s.recIDCol, s.recBodyCol, s.recHLCCol, s.recIDCol)
	err := s.db.QueryRow(q, moduleID, collection, recordID).Scan(
		&rec.ModuleID, &rec.Collection, &rec.RecordID, &bodyStr, &sealedBytes, &fhlcStr,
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
	sealed := string(sealedBytes)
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
	q := fmt.Sprintf(`DELETE FROM module_records WHERE module_id = ? AND collection = ? AND %s = ?`, s.recIDCol)
	_, err = s.db.Exec(q, moduleID, collection, recordID)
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
	query := fmt.Sprintf(`
		SELECT r.module_id, r.collection, r.%s, r.%s, r.%s,
		       r.idx_str_1, r.idx_str_2, r.idx_num_1, r.search_text, r.local_only, r.created_at, r.updated_at
		FROM module_records r
	`, s.recIDCol, s.recBodyCol, s.recHLCCol)
	args := []any{}
	where := []string{"r.module_id = ?", "r.collection = ?"}
	args = append(args, moduleID, collection)

	search := strings.TrimSpace(q.Search)
	if search != "" {
		ftsExpr := buildFTSPrefixQuery(search)
		if s.hasFTS5 && ftsExpr != "" {
			query += fmt.Sprintf(` JOIN module_records_fts f ON f.module_id = r.module_id AND f.collection = r.collection AND f.record_id = r.%s`, s.recIDCol)
			where = append(where, fmt.Sprintf(`f.%s MATCH ?`, s.ftsBodyCol))
			args = append(args, ftsExpr)
		} else {
			like := "%" + search + "%"
			where = append(where, fmt.Sprintf(`(r.search_text LIKE ? OR r.%s LIKE ?)`, s.recBodyCol))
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
		orderClause = fmt.Sprintf("r.%s ASC", s.recIDCol)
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
	q := fmt.Sprintf(`
		SELECT module_id, collection, COUNT(1),
		       COALESCE(SUM(CASE WHEN local_only = 0 THEN LENGTH(%[1]s) + COALESCE(LENGTH(sealed_secret), 0) ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN local_only != 0 THEN LENGTH(%[1]s) + COALESCE(LENGTH(sealed_secret), 0) ELSE 0 END), 0),
		       MAX(updated_at)
		FROM module_records
	`, s.recBodyCol)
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
	q := fmt.Sprintf(`
		INSERT INTO module_blobs(sha256, module_id, %s, %s, synced, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(sha256) DO UPDATE SET
			synced = CASE WHEN excluded.synced != 0 THEN 1 ELSE module_blobs.synced END
	`, s.blobSizeCol, s.blobMimeCol)
	_, err := s.db.Exec(q, b.SHA256, b.ModuleID, b.SizeBytes, b.MimeType, syncedInt, now)
	return err
}

func (s *Store) GetModuleBlob(sha string) (*ModuleBlob, error) {
	var b ModuleBlob
	var syncedInt int
	q := fmt.Sprintf(`
		SELECT sha256, module_id, %s, %s, synced, created_at
		FROM module_blobs WHERE sha256 = ?
	`, s.blobSizeCol, s.blobMimeCol)
	err := s.db.QueryRow(q, sha).Scan(&b.SHA256, &b.ModuleID, &b.SizeBytes, &b.MimeType, &syncedInt, &b.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	b.Synced = syncedInt != 0
	return &b, nil
}

// ListSyncedModuleRecords returns every record that takes part in sync (local_only = 0), across all
// modules, with secrets revealed (the sync adapter decides whether they travel).
func (s *Store) ListSyncedModuleRecords() ([]ModuleRecord, error) {
	rows, err := s.db.Query(fmt.Sprintf(`SELECT module_id, collection, %s FROM module_records WHERE local_only = 0 ORDER BY module_id, collection, %s`, s.recIDCol, s.recIDCol))
	if err != nil {
		return nil, err
	}
	type key struct{ mod, col, id string }
	var keys []key
	for rows.Next() {
		var k key
		if err := rows.Scan(&k.mod, &k.col, &k.id); err != nil {
			rows.Close()
			return nil, err
		}
		keys = append(keys, k)
	}
	err = rows.Err()
	rows.Close() // the kernel store may run on a single connection: finish the scan before reading rows
	if err != nil {
		return nil, err
	}
	out := make([]ModuleRecord, 0, len(keys))
	for _, k := range keys {
		rec, err := s.GetModuleRecord(k.mod, k.col, k.id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, *rec)
	}
	return out, nil
}

// FindModuleRecordBySyncID returns the synced record whose ModuleRecordSyncID is entityID.
func (s *Store) FindModuleRecordBySyncID(entityID string) (*ModuleRecord, error) {
	list, err := s.ListSyncedModuleRecords()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if ModuleRecordSyncID(list[i].ModuleID, list[i].Collection, list[i].RecordID) == entityID {
			return &list[i], nil
		}
	}
	return nil, ErrNotFound
}

// SyncDeleteModuleRecord removes a record on behalf of the sync engine WITHOUT recording an outbox
// change (no re-emit). Local-only records are kept.
func (s *Store) SyncDeleteModuleRecord(moduleID, collection, recordID string) error {
	q := fmt.Sprintf(`DELETE FROM module_records WHERE module_id = ? AND collection = ? AND %s = ? AND local_only = 0`, s.recIDCol)
	if _, err := s.db.Exec(q, moduleID, collection, recordID); err != nil {
		return err
	}
	s.syncFTSRow(moduleID, collection, recordID, "")
	return nil
}
