package store

import (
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
