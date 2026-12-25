package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/module"
)

func TestSplitSchemaMigrationAndNamespaceGuard(t *testing.T) {
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := Open(filepath.Join(dir, "test.db"), cip)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Valid module-prefixed table migration succeeds.
	err = st.MigrateModule("bookmarks", []module.Migration{
		{Version: 1, UpSQL: `CREATE TABLE bookmarks_items (id TEXT PRIMARY KEY, title TEXT NOT NULL);`},
	})
	if err != nil {
		t.Fatalf("expected valid module migration to succeed, got %v", err)
	}
	ver, _ := st.ModuleSchemaVersion("bookmarks")
	if ver != 1 {
		t.Fatalf("expected module version 1, got %d", ver)
	}

	// Downgrade guard: opening with lower max version returns ErrModuleSchemaTooNew.
	err = st.MigrateModule("bookmarks", []module.Migration{})
	if err != nil {
		t.Fatalf("empty slice is no-op: %v", err)
	}
	_, _ = st.DB().Exec(`UPDATE _module_schema_versions SET version = 5 WHERE module_id = 'bookmarks'`)
	err = st.MigrateModule("bookmarks", []module.Migration{
		{Version: 1, UpSQL: `SELECT 1;`},
	})
	if !errors.Is(err, ErrModuleSchemaTooNew) {
		t.Fatalf("expected ErrModuleSchemaTooNew, got %v", err)
	}

	// Namespace violation guard: creating unprefixed table fails.
	err = st.MigrateModule("rogue", []module.Migration{
		{Version: 1, UpSQL: `CREATE TABLE global_hijack (id TEXT PRIMARY KEY);`},
	})
	if !errors.Is(err, ErrNamespaceViolation) {
		t.Fatalf("expected ErrNamespaceViolation, got %v", err)
	}
}

func countOutbox(t *testing.T, st *Store) int {
	t.Helper()
	var n int
	_ = st.DB().QueryRow(`SELECT COUNT(1) FROM sync_outbox`).Scan(&n)
	return n
}

func TestModuleRecordsWritesHLCsAndNoReEmit(t *testing.T) {
	dir := t.TempDir()
	cip, _ := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	st, err := Open(filepath.Join(dir, "sync.db"), cip)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	rec, err := st.PutModuleRecord(ModuleRecordInput{
		ModuleID: "cover-studio", Collection: "projects", ID: "p1",
		Data:    json.RawMessage(`{"title":"Local Title","width":1200}`),
		Secrets: map[string]string{"token": "sec-123"},
		IdxStr1: "draft",
	}, true)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if rec.Secrets["token"] != "sec-123" || len(rec.SecretsSet) != 1 || rec.FieldHLCs["title"] == "" || rec.FieldHLCs["__secrets"] == "" {
		t.Fatalf("unexpected record after put: %+v", rec)
	}
	if n := countOutbox(t, st); n != 1 {
		t.Fatalf("expected 1 outbox entry for a synced record, got %d", n)
	}
	titleHLC := rec.FieldHLCs["title"]

	// A patch advances only the changed field's HLC; nil deletes a top-level key.
	patched, err := st.PatchModuleRecord(ModuleRecordPatch{
		ModuleID: "cover-studio", Collection: "projects", ID: "p1",
		Patch: map[string]any{"width": nil, "height": 630},
	}, false)
	if err != nil {
		t.Fatalf("patch: %v", err)
	}
	var doc map[string]any
	_ = json.Unmarshal(patched.Data, &doc)
	if doc["title"] != "Local Title" || doc["height"] != float64(630) || doc["width"] != nil {
		t.Fatalf("unexpected patched document: %v", doc)
	}
	if patched.FieldHLCs["title"] != titleHLC || patched.FieldHLCs["height"] == "" {
		t.Fatalf("patch must keep unchanged field HLCs: %v", patched.FieldHLCs)
	}
	if patched.Secrets != nil || len(patched.SecretsSet) != 1 {
		t.Fatalf("reveal=false must hide secrets but list their keys: %+v", patched)
	}

	// Sync-engine writes never re-emit to the outbox.
	_, _ = st.DB().Exec(`DELETE FROM sync_outbox`)
	if err := st.SyncUpsertModuleRecord(ModuleRecord{
		ModuleID: "cover-studio", Collection: "projects", ID: "p2",
		Data: json.RawMessage(`{"title":"Remote"}`), CreatedAt: time.Now(),
	}, false); err != nil {
		t.Fatalf("sync upsert: %v", err)
	}
	if err := st.SyncDeleteModuleRecord("cover-studio", "projects", "p2"); err != nil {
		t.Fatalf("sync delete: %v", err)
	}
	if n := countOutbox(t, st); n != 0 {
		t.Fatalf("sync writes must not re-emit, got %d outbox entries", n)
	}

	// Search (FTS5 over string fields), index filters, total and stats.
	items, total, err := st.QueryModuleRecords(ModuleRecordQuery{ModuleID: "cover-studio", Collection: "projects", Search: "Local"})
	if err != nil || total != 1 || len(items) != 1 || items[0].ID != "p1" {
		t.Fatalf("search: items=%+v total=%d err=%v", items, total, err)
	}
	if items, total, _ := st.QueryModuleRecords(ModuleRecordQuery{ModuleID: "cover-studio", IdxStr1: "draft"}); total != 1 || items[0].ID != "p1" {
		t.Fatalf("idx_str_1 filter: %+v", items)
	}
	stats, err := st.ModuleRecordsStats()
	if err != nil || len(stats) != 1 || stats[0].TotalRecords != 1 || stats[0].SyncedBytes <= 0 {
		t.Fatalf("stats: %+v err=%v", stats, err)
	}

	// Switching a synced record to local_only tombstones it remotely; local-only writes stay off the outbox.
	_, _ = st.DB().Exec(`DELETE FROM sync_outbox`)
	if _, err := st.PutModuleRecord(ModuleRecordInput{ModuleID: "cover-studio", Collection: "projects", ID: "p1", Data: json.RawMessage(`{}`), LocalOnly: true}, false); err != nil {
		t.Fatalf("put local_only: %v", err)
	}
	var deleted int
	_ = st.DB().QueryRow(`SELECT COUNT(1) FROM sync_outbox WHERE deleted = 1`).Scan(&deleted)
	if countOutbox(t, st) != 1 || deleted != 1 {
		t.Fatalf("expected a single tombstone when a record turns local_only")
	}
	if list, _ := st.ListSyncedModuleRecords(); len(list) != 0 {
		t.Fatalf("local_only records must not be listed for sync: %+v", list)
	}

	// Purge removes every record of the module.
	if err := st.PurgeModuleRecords("cover-studio"); err != nil {
		t.Fatalf("purge: %v", err)
	}
	if _, total, _ := st.QueryModuleRecords(ModuleRecordQuery{ModuleID: "cover-studio"}); total != 0 {
		t.Fatalf("purge left %d records", total)
	}
}

func TestModuleRecordsLegacyKernelLayoutMigrates(t *testing.T) {
	dir := t.TempDir()
	cip, _ := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	dbPath := filepath.Join(dir, "legacy.db")

	// A database written by the v0.2 kernel: record_id / body_json / field_hlcs with del: stamps,
	// TEXT sealed_secret, size_bytes / mime_type blobs and an FTS table on search_text.
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := cip.Encrypt(`{"token":"t-1"}`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, q := range []string{
		`CREATE TABLE module_records (module_id TEXT NOT NULL, collection TEXT NOT NULL, record_id TEXT NOT NULL,
			body_json TEXT NOT NULL DEFAULT '{}', sealed_secret TEXT NOT NULL DEFAULT '', field_hlcs TEXT NOT NULL DEFAULT '{}',
			idx_str_1 TEXT NOT NULL DEFAULT '', idx_str_2 TEXT NOT NULL DEFAULT '', idx_num_1 REAL NOT NULL DEFAULT 0,
			search_text TEXT NOT NULL DEFAULT '', local_only INTEGER NOT NULL DEFAULT 0, created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL, PRIMARY KEY (module_id, collection, record_id))`,
		`CREATE INDEX idx_mod_rec_s1 ON module_records(module_id, collection, idx_str_1, idx_num_1 DESC)`,
		`CREATE TABLE module_blobs (sha256 TEXT PRIMARY KEY, module_id TEXT NOT NULL, size_bytes INTEGER NOT NULL,
			mime_type TEXT NOT NULL DEFAULT 'application/octet-stream', synced INTEGER NOT NULL DEFAULT 0, created_at DATETIME NOT NULL)`,
		`CREATE VIRTUAL TABLE module_records_fts USING fts5(module_id UNINDEXED, collection UNINDEXED, record_id UNINDEXED, search_text)`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatalf("seed legacy schema: %v", err)
		}
	}
	if _, err := raw.Exec(`INSERT INTO module_records VALUES ('pomodoro','sessions','s1','{"label":"Deep work","minutes":25}',?,
		'{"label":"0001-0-a","minutes":"0001-0-a","del:note":"0002-0-a"}','focus','',25,'',0,?,?)`, sealed, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO module_records VALUES ('pomodoro','sessions','s2','{"label":"Local"}','','{}','','',0,'',1,?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO module_blobs VALUES ('`+strings.Repeat("a", 64)+`','pomodoro',3,'text/plain',1,?)`, now); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	st, err := Open(dbPath, cip)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	cols := st.tableColumns("module_records")
	if !cols["id"] || !cols["data_json"] || !cols["field_hlcs_json"] || cols["record_id"] {
		t.Fatalf("module_records not migrated: %v", cols)
	}
	if b := st.tableColumns("module_blobs"); !b["size"] || !b["mime"] {
		t.Fatalf("module_blobs not migrated: %v", b)
	}
	rec, err := st.GetModuleRecord("pomodoro", "sessions", "s1", true)
	if err != nil {
		t.Fatalf("get migrated record: %v", err)
	}
	if string(rec.Data) != `{"label":"Deep work","minutes":25}` || rec.Secrets["token"] != "t-1" || rec.IdxStr1 != "focus" || rec.IdxNum1 != 25 {
		t.Fatalf("migrated record: %+v", rec)
	}
	if _, ok := rec.FieldHLCs["del:note"]; ok || rec.FieldHLCs["label"] != "0001-0-a" {
		t.Fatalf("migrated field HLCs: %v", rec.FieldHLCs)
	}
	local, err := st.GetModuleRecord("pomodoro", "sessions", "s2", true)
	if err != nil || !local.LocalOnly || len(local.SecretsSet) != 0 {
		t.Fatalf("migrated local_only record: %+v err=%v", local, err)
	}
	if items, total, _ := st.QueryModuleRecords(ModuleRecordQuery{ModuleID: "pomodoro", Search: "Deep"}); total != 1 || items[0].ID != "s1" {
		t.Fatalf("FTS not rebuilt: %+v", items)
	}
	if blob, err := st.GetModuleBlobMeta(strings.Repeat("a", 64)); err != nil || blob.Size != 3 || blob.MIME != "text/plain" || !blob.Synced {
		t.Fatalf("migrated blob: %+v err=%v", blob, err)
	}
	if v, _ := st.ModuleSchemaVersion(RecordsSchemaModule); v != RecordsSchemaVersion {
		t.Fatalf("records schema version = %d", v)
	}
	if _, err := st.PutModuleRecord(ModuleRecordInput{ModuleID: "pomodoro", Collection: "sessions", ID: "s3", Data: json.RawMessage(`{}`)}, false); err != nil {
		t.Fatalf("write after migration: %v", err)
	}
	_ = st.Close()

	// Reopening is a no-op.
	st2, err := Open(dbPath, cip)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st2.Close()
	if _, total, _ := st2.QueryModuleRecords(ModuleRecordQuery{ModuleID: "pomodoro"}); total != 3 {
		t.Fatalf("reopen lost records: total=%d", total)
	}
}

func TestWrapStoreCacheDBBeforeMigrateAndLegacySettings(t *testing.T) {
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	// Simulate a flagship Dashbord SQLite database with user_version=24 and encrypted app_settings(value_enc).
	rawDB, err := Open(filepath.Join(dir, "main.db"), cip)
	if err != nil {
		t.Fatalf("open base: %v", err)
	}
	defer rawDB.Close()
	cacheSt, err := Open(filepath.Join(dir, "cache.db"), cip)
	if err != nil {
		t.Fatalf("open cache: %v", err)
	}
	defer cacheSt.Close()

	_, err = rawDB.DB().Exec(`
		DROP TABLE app_settings;
		CREATE TABLE app_settings (key TEXT PRIMARY KEY, value_enc TEXT NOT NULL DEFAULT '', updated_at DATETIME NOT NULL);
		CREATE TABLE legacy_items (id TEXT PRIMARY KEY, title TEXT NOT NULL);
		INSERT INTO legacy_items(id, title) VALUES ('1', 'hello');
		PRAGMA user_version = 24;
	`)
	if err != nil {
		t.Fatalf("seed legacy db: %v", err)
	}

	var hookCalls []string
	wrapped, err := Wrap(rawDB.DB(), cip,
		WithCacheDB(cacheSt.DB()),
		WithSkipKernelUserVersion(),
		WithSyncHook(func(mod, entityType, entityID string, deleted bool) error {
			hookCalls = append(hookCalls, mod+"/"+entityType+"/"+entityID)
			return nil
		}),
		WithBeforeMigrate(func(moduleID string, db *sql.DB) error {
			if moduleID == "demo" {
				_, err := db.Exec(`ALTER TABLE legacy_items RENAME TO demo_items`)
				return err
			}
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("wrap: %v", err)
	}
	// Closing wrapped store must not close rawDB.
	if err := wrapped.Close(); err != nil {
		t.Fatalf("wrapped close: %v", err)
	}
	if err := rawDB.DB().Ping(); err != nil {
		t.Fatalf("rawDB closed unexpectedly: %v", err)
	}
	if wrapped.CacheDB() != cacheSt.DB() {
		t.Fatalf("expected CacheDB to return attached cache handle")
	}

	// BeforeMigrate renames legacy_items -> demo_items before namespace check.
	err = wrapped.MigrateModule("demo", []module.Migration{
		{Version: 1, UpSQL: `CREATE TABLE IF NOT EXISTS demo_items (id TEXT PRIMARY KEY, title TEXT NOT NULL);`},
	})
	if err != nil {
		t.Fatalf("MigrateModule with beforeMigrate failed: %v", err)
	}
	var title string
	if err := wrapped.DB().QueryRow(`SELECT title FROM demo_items WHERE id = '1'`).Scan(&title); err != nil || title != "hello" {
		t.Fatalf("expected migrated row 'hello', got %q (err=%v)", title, err)
	}

	// PutPrefSetting writes encrypted value_enc and invokes syncHook with ("preferences", "pref", key).
	if err := wrapped.PutPrefSetting("schedule_settings", `{"show_lunar":true}`, true); err != nil {
		t.Fatalf("PutPrefSetting: %v", err)
	}
	var rawEnc string
	if err := rawDB.DB().QueryRow(`SELECT value_enc FROM app_settings WHERE key = 'schedule_settings'`).Scan(&rawEnc); err != nil {
		t.Fatalf("scan value_enc: %v", err)
	}
	if rawEnc == `{"show_lunar":true}` {
		t.Fatalf("expected app_settings.value_enc to be encrypted, got plaintext")
	}
	got, ok, err := wrapped.GetSetting("schedule_settings")
	if err != nil || !ok || got != `{"show_lunar":true}` {
		t.Fatalf("GetSetting roundtrip failed: ok=%v got=%q err=%v", ok, got, err)
	}
	if len(hookCalls) != 1 || hookCalls[0] != "preferences/pref/schedule_settings" {
		t.Fatalf("unexpected syncHook calls: %v", hookCalls)
	}

	// Verify PRAGMA user_version was untouched by Wrap.
	var uv int
	_ = rawDB.DB().QueryRow(`PRAGMA user_version`).Scan(&uv)
	if uv != 24 {
		t.Fatalf("expected PRAGMA user_version to stay 24, got %d", uv)
	}
	if has, err := wrapped.HasSetting("schedule_settings"); err != nil || !has {
		t.Fatalf("expected HasSetting=true, got %v err=%v", has, err)
	}
	if has, err := wrapped.HasSetting("missing_key"); err != nil || has {
		t.Fatalf("expected HasSetting=false for missing_key, got %v err=%v", has, err)
	}
}

func TestSyncStateAndConflictOriginHelpers(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "sync.db"), nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	got, err := st.GetSyncState("demo", "item", "e1")
	if err != nil || got != nil {
		t.Fatalf("expected nil sync_state, got %+v err=%v", got, err)
	}
	if err := st.UpsertSyncState(SyncState{
		Module:     "demo",
		EntityType: "item",
		EntityID:   "e1",
		BaseHash:   "h1",
		BaseHLC:    "100-0-devA",
		FieldHLCs:  map[string]string{"title": "100-0-devA"},
		LocalDirty: false,
		LocalHLC:   "100-0-devA",
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	st.BackfillSyncFieldHLCs(SyncState{
		Module:     "demo",
		EntityType: "item",
		EntityID:   "e1",
		BaseHash:   "h1",
		BaseHLC:    "100-0-devA",
		FieldHLCs:  map[string]string{"title": "100-0-devA", "body": "100-0-devA"},
	})
	list, err := st.ListSyncStates("demo")
	if err != nil || len(list) != 1 || list[0].FieldHLCs["body"] != "100-0-devA" {
		t.Fatalf("ListSyncStates mismatch: %+v err=%v", list, err)
	}

	err = st.AddSyncConflict(SyncConflict{ID: "c1", Module: "demo", EntityType: "item", EntityID: "orig-1", CopyID: "copy-1"})
	if err != nil {
		t.Fatalf("insert conflict: %v", err)
	}
	orig, err := st.FindSyncConflictOrigin("demo", "item", "copy-1")
	if err != nil || orig != "orig-1" {
		t.Fatalf("FindSyncConflictOrigin: got %q err=%v", orig, err)
	}
}

func TestMigrateModuleCacheUpSQL(t *testing.T) {
	tableIn := func(t *testing.T, db *sql.DB, name string) bool {
		t.Helper()
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	migs := []module.Migration{
		{Version: 1, UpSQL: `CREATE TABLE IF NOT EXISTS demo_items (id TEXT PRIMARY KEY);`, CacheUpSQL: `CREATE TABLE IF NOT EXISTS demo_cache (k TEXT PRIMARY KEY);`},
		{Version: 2, CacheUpSQL: `CREATE INDEX IF NOT EXISTS idx_demo_cache_k ON demo_cache(k);`},
	}

	t.Run("separate cache database", func(t *testing.T) {
		main, err := Open(filepath.Join(dir, "a.db"), cip)
		if err != nil {
			t.Fatal(err)
		}
		defer main.Close()
		cache, err := Open(filepath.Join(dir, "a-cache.db"), cip)
		if err != nil {
			t.Fatal(err)
		}
		defer cache.Close()
		st, err := Wrap(main.DB(), cip, WithCacheDB(cache.DB()))
		if err != nil {
			t.Fatal(err)
		}
		if err := st.MigrateModule("demo", migs); err != nil {
			t.Fatalf("migrate: %v", err)
		}
		if !tableIn(t, main.DB(), "demo_items") || tableIn(t, main.DB(), "demo_cache") {
			t.Fatal("data tables belong in the main database, cache tables not")
		}
		if !tableIn(t, cache.DB(), "demo_cache") || tableIn(t, cache.DB(), "demo_items") {
			t.Fatal("cache tables belong in the cache database")
		}
		if v, _ := st.ModuleSchemaVersion("demo"); v != 2 {
			t.Fatalf("version = %d, want 2", v)
		}
		// The version is kept in the main database only.
		if tableIn(t, cache.DB(), "_module_schema_versions") {
			var n int
			_ = cache.DB().QueryRow(`SELECT COUNT(*) FROM _module_schema_versions WHERE module_id='demo'`).Scan(&n)
			if n != 0 {
				t.Fatal("cache database recorded a module version")
			}
		}
		// The namespace guard covers the cache database too.
		err = st.MigrateModule("rogue", []module.Migration{{Version: 1, CacheUpSQL: `CREATE TABLE global_cache (id TEXT);`}})
		if !errors.Is(err, ErrNamespaceViolation) {
			t.Fatalf("expected ErrNamespaceViolation, got %v", err)
		}
	})

	t.Run("no cache database", func(t *testing.T) {
		st, err := Open(filepath.Join(dir, "b.db"), cip)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if err := st.MigrateModule("demo", migs); err != nil {
			t.Fatalf("migrate: %v", err)
		}
		if !tableIn(t, st.DB(), "demo_items") || !tableIn(t, st.DB(), "demo_cache") {
			t.Fatal("without a cache database both live in the main database")
		}
	})
}
