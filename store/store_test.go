package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/module"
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

func TestModuleRecordsSyncNoReEmitAndFieldMerge(t *testing.T) {
	dir := t.TempDir()
	cip, _ := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	st, err := Open(filepath.Join(dir, "sync.db"), cip)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	err = st.UpsertModuleRecord(ModuleRecord{
		ModuleID:   "cover-studio",
		Collection: "projects",
		RecordID:   "p1",
		Body:       map[string]any{"title": "Local Title", "width": float64(1200)},
		Secrets:    map[string]string{"token": "sec-123"},
	}, "000100-0000-devA")
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}

	var outboxCount int
	_ = st.DB().QueryRow(`SELECT COUNT(1) FROM sync_outbox`).Scan(&outboxCount)
	if outboxCount != 1 {
		t.Fatalf("expected 1 outbox entry for portable record, got %d", outboxCount)
	}
	_, _ = st.DB().Exec(`DELETE FROM sync_outbox`)

	// Remote replay updates "height" with newer HLC and tries stale "title" with older HLC;
	// must merge cleanly AND emit 0 new outbox entries!
	err = st.SyncApplyModuleRecord(ModuleRecord{
		ModuleID:   "cover-studio",
		Collection: "projects",
		RecordID:   "p1",
		Body:       map[string]any{"title": "Stale Remote", "height": float64(630)},
		FieldHLCs:  map[string]string{"title": "000050-0000-devB", "height": "000200-0000-devB"},
	}, false)
	if err != nil {
		t.Fatalf("sync apply: %v", err)
	}

	_ = st.DB().QueryRow(`SELECT COUNT(1) FROM sync_outbox`).Scan(&outboxCount)
	if outboxCount != 0 {
		t.Fatalf("SyncApplyModuleRecord must never re-emit to outbox, got %d", outboxCount)
	}

	got, err := st.GetModuleRecord("cover-studio", "projects", "p1")
	if err != nil {
		t.Fatalf("get merged: %v", err)
	}
	if got.Body["title"] != "Local Title" || got.Body["height"] != float64(630) || got.Body["width"] != float64(1200) {
		t.Fatalf("unexpected field-merged body: %#v", got.Body)
	}
	if got.Secrets["token"] != "sec-123" {
		t.Fatalf("expected local secret preserved when includeCredentials=false, got %#v", got.Secrets)
	}

	// Verify full-text search & collection quota statistics.
	hits, err := st.QueryModuleRecords("cover-studio", "projects", RecordQuery{Search: "Local"})
	if err != nil || len(hits) != 1 || hits[0].RecordID != "p1" {
		t.Fatalf("expected search hit for 'Local', got %+v (err=%v)", hits, err)
	}
	stats, err := st.ListModuleCollectionStats("cover-studio")
	if err != nil || len(stats) != 1 || stats[0].RecordCount != 1 || stats[0].SyncedBytes <= 0 {
		t.Fatalf("unexpected collection stats: %+v (err=%v)", stats, err)
	}

	// Verify unchanged field keeps its original HLC, deleted field records del:<key>, and ClearSecrets clears secrets.
	if err := st.UpsertModuleRecord(ModuleRecord{
		ModuleID:     "cover-studio",
		Collection:   "projects",
		RecordID:     "p1",
		Body:         map[string]any{"title": "Local Title", "height": float64(720)}, // "width" deleted, "title" unchanged
		ClearSecrets: true,
	}, "000300-0000-devA"); err != nil {
		t.Fatalf("upsert update: %v", err)
	}
	afterLocal, err := st.GetModuleRecord("cover-studio", "projects", "p1")
	if err != nil {
		t.Fatalf("get after local update: %v", err)
	}
	if afterLocal.FieldHLCs["title"] != "000100-0000-devA" {
		t.Fatalf("unchanged field 'title' HLC was overwritten: %v", afterLocal.FieldHLCs)
	}
	if afterLocal.FieldHLCs["del:width"] != "000300-0000-devA" {
		t.Fatalf("deleted field 'width' tombstone missing: %v", afterLocal.FieldHLCs)
	}
	if len(afterLocal.Secrets) != 0 {
		t.Fatalf("expected ClearSecrets to clear secrets, got %v", afterLocal.Secrets)
	}

	// Stale remote replay containing "width" with older HLC must NOT resurrect deleted "width".
	if err := st.SyncApplyModuleRecord(ModuleRecord{
		ModuleID:   "cover-studio",
		Collection: "projects",
		RecordID:   "p1",
		Body:       map[string]any{"title": "Local Title", "width": float64(1200)},
		FieldHLCs:  map[string]string{"title": "000100-0000-devA", "width": "000150-0000-devB"},
	}, true); err != nil {
		t.Fatalf("sync apply stale width: %v", err)
	}
	afterStale, _ := st.GetModuleRecord("cover-studio", "projects", "p1")
	if _, resurrected := afterStale.Body["width"]; resurrected {
		t.Fatalf("deleted field 'width' was resurrected by older remote HLC: %#v", afterStale.Body)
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

	_, err = st.DB().Exec(`INSERT INTO sync_conflicts(id, module, entity_type, entity_id, copy_id, local_json, remote_json, created_at)
		VALUES ('c1', 'demo', 'item', 'orig-1', 'copy-1', '{}', '{}', CURRENT_TIMESTAMP)`)
	if err != nil {
		t.Fatalf("insert conflict: %v", err)
	}
	orig, err := st.FindSyncConflictOrigin("demo", "item", "copy-1")
	if err != nil || orig != "orig-1" {
		t.Fatalf("FindSyncConflictOrigin: got %q err=%v", orig, err)
	}
}
