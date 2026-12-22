package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	// RecordsSyncModule is the sync module that carries module_records (syncer.RecordsAdapter).
	RecordsSyncModule = "module_data"
	// RecordsSchemaModule / RecordsSchemaVersion are the _module_schema_versions entry of the
	// records tables. Version 2 is the unified layout (id / data_json / field_hlcs_json, size / mime).
	RecordsSchemaModule  = "kernel.module_records"
	RecordsSchemaVersion = 2
)

const recordsDDL = `
CREATE TABLE IF NOT EXISTS module_records (
	module_id       TEXT NOT NULL,
	collection      TEXT NOT NULL,
	id              TEXT NOT NULL,
	data_json       TEXT NOT NULL DEFAULT '{}',
	sealed_secret   BLOB,
	idx_str_1       TEXT NOT NULL DEFAULT '',
	idx_str_2       TEXT NOT NULL DEFAULT '',
	idx_num_1       REAL NOT NULL DEFAULT 0,
	search_text     TEXT NOT NULL DEFAULT '',
	local_only      INTEGER NOT NULL DEFAULT 0,
	field_hlcs_json TEXT NOT NULL DEFAULT '{}',
	created_at      DATETIME NOT NULL,
	updated_at      DATETIME NOT NULL,
	PRIMARY KEY (module_id, collection, id)
);
CREATE INDEX IF NOT EXISTS idx_module_records_s1 ON module_records(module_id, collection, idx_str_1);
CREATE INDEX IF NOT EXISTS idx_module_records_s2 ON module_records(module_id, collection, idx_str_2);
CREATE INDEX IF NOT EXISTS idx_module_records_n1 ON module_records(module_id, collection, idx_num_1);
CREATE INDEX IF NOT EXISTS idx_module_records_updated ON module_records(module_id, collection, updated_at DESC);

CREATE TABLE IF NOT EXISTS module_blobs (
	sha256      TEXT PRIMARY KEY,
	module_id   TEXT NOT NULL,
	size        INTEGER NOT NULL,
	mime        TEXT NOT NULL DEFAULT 'application/octet-stream',
	synced      INTEGER NOT NULL DEFAULT 0,
	created_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_module_blobs_mod ON module_blobs(module_id);
`

const recordsFTSDDL = `CREATE VIRTUAL TABLE IF NOT EXISTS module_records_fts USING fts5(
	module_id UNINDEXED,
	collection UNINDEXED,
	record_id UNINDEXED,
	search_body
)`

type scanner interface {
	Scan(dest ...any) error
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// migrateRecordsLayout rewrites tables left in the v0.1/v0.2 kernel layout (record_id / body_json /
// field_hlcs, size_bytes / mime_type, FTS column search_text) into the unified layout. It runs once;
// on an up-to-date or empty database it changes nothing. It reports whether the FTS index must be
// rebuilt after recordsFTSDDL has run.
func (s *Store) migrateRecordsLayout() (rebuildFTS bool, err error) {
	rec := s.tableColumns("module_records")
	blobs := s.tableColumns("module_blobs")
	fts := s.tableColumns("module_records_fts")
	migrateRec := rec["record_id"] && !rec["id"]
	migrateBlobs := blobs["size_bytes"] && !blobs["size"]
	dropFTS := len(fts) > 0 && !fts["search_body"]
	if !migrateRec && !migrateBlobs && !dropFTS {
		return false, nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if migrateRec {
		if _, err = tx.Exec(`ALTER TABLE module_records RENAME TO module_records_legacy_v1`); err != nil {
			return false, err
		}
		rows, qerr := tx.Query(`SELECT module_id, collection, record_id, body_json, COALESCE(sealed_secret, ''),
			field_hlcs, idx_str_1, idx_str_2, idx_num_1, search_text, local_only, created_at, updated_at
			FROM module_records_legacy_v1`)
		if qerr != nil {
			return false, qerr
		}
		type legacyRow struct {
			mod, col, id, body, sealed, hlcs, s1, s2, stext string
			n1                                              float64
			local                                           int
			created, updated                                time.Time
		}
		var list []legacyRow
		for rows.Next() {
			var r legacyRow
			if err = rows.Scan(&r.mod, &r.col, &r.id, &r.body, &r.sealed, &r.hlcs, &r.s1, &r.s2, &r.n1, &r.stext, &r.local, &r.created, &r.updated); err != nil {
				rows.Close()
				return false, err
			}
			list = append(list, r)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return false, err
		}
		if _, err = tx.Exec(recordsDDL); err != nil {
			return false, err
		}
		for _, r := range list {
			// The unified merge tracks removals by field hashes, not "del:<key>" stamps.
			hlcs := map[string]string{}
			_ = json.Unmarshal([]byte(r.hlcs), &hlcs)
			for k := range hlcs {
				if strings.HasPrefix(k, "del:") {
					delete(hlcs, k)
				}
			}
			hlcJSON, _ := json.Marshal(hlcs)
			var sealed any
			if r.sealed != "" {
				sealed = []byte(r.sealed)
			}
			body := r.body
			if strings.TrimSpace(body) == "" {
				body = "{}"
			}
			if _, err = tx.Exec(`INSERT INTO module_records (module_id, collection, id, data_json, sealed_secret,
				idx_str_1, idx_str_2, idx_num_1, search_text, local_only, field_hlcs_json, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				r.mod, r.col, r.id, body, sealed, r.s1, r.s2, r.n1, r.stext, r.local, string(hlcJSON), r.created, r.updated); err != nil {
				return false, err
			}
		}
		if _, err = tx.Exec(`DROP TABLE module_records_legacy_v1`); err != nil {
			return false, err
		}
		rebuildFTS = true
	}

	if migrateBlobs {
		if _, err = tx.Exec(`ALTER TABLE module_blobs RENAME TO module_blobs_legacy_v1`); err != nil {
			return false, err
		}
		if _, err = tx.Exec(recordsDDL); err != nil {
			return false, err
		}
		if _, err = tx.Exec(`INSERT INTO module_blobs (sha256, module_id, size, mime, synced, created_at)
			SELECT sha256, module_id, size_bytes, mime_type, synced, created_at FROM module_blobs_legacy_v1`); err != nil {
			return false, err
		}
		if _, err = tx.Exec(`DROP TABLE module_blobs_legacy_v1`); err != nil {
			return false, err
		}
	}

	if dropFTS || migrateRec {
		// FTS5 columns cannot be renamed; the index is rebuilt from module_records afterwards.
		if _, err = tx.Exec(`DROP TABLE IF EXISTS module_records_fts`); err != nil {
			return false, err
		}
		rebuildFTS = true
	}
	if err = tx.Commit(); err != nil {
		return false, fmt.Errorf("commit: %w", err)
	}
	return rebuildFTS, nil
}

// rebuildRecordsFTS repopulates module_records_fts from every record.
func (s *Store) rebuildRecordsFTS() {
	rows, err := s.db.Query(`SELECT module_id, collection, id, search_text, data_json FROM module_records`)
	if err != nil {
		return
	}
	type row struct{ mod, col, id, stext, data string }
	var list []row
	for rows.Next() {
		var r row
		if rows.Scan(&r.mod, &r.col, &r.id, &r.stext, &r.data) == nil {
			list = append(list, r)
		}
	}
	rows.Close() // the store may run on a single connection: finish the scan before writing
	for _, r := range list {
		s.syncFTSRow(r.mod, r.col, r.id, r.stext, json.RawMessage(r.data))
	}
}
