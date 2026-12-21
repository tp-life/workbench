package store

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/crypto"
)

func openTestStore(t *testing.T) (*Store, string, *crypto.Cipher) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	dbPath := filepath.Join(dir, "test.db")
	st, err := Open(dbPath, cip)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, dbPath, cip
}

// A kernel v1 database (deduplicated outbox, local_json/remote_json conflicts, no cursors) is
// upgraded in place, keeping its pending outbox and conflicts.
func TestSyncLedgerUpgradesKernelV1(t *testing.T) {
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "v1.db")
	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
CREATE TABLE sync_state (module TEXT NOT NULL, entity_type TEXT NOT NULL, entity_id TEXT NOT NULL,
    base_hlc TEXT NOT NULL DEFAULT '', base_hash TEXT NOT NULL DEFAULT '', field_hlcs TEXT NOT NULL DEFAULT '{}',
    local_dirty INTEGER NOT NULL DEFAULT 0, local_hlc TEXT NOT NULL DEFAULT '', deleted INTEGER NOT NULL DEFAULT 0,
    updated_at DATETIME NOT NULL, PRIMARY KEY (module, entity_type, entity_id));
CREATE TABLE sync_outbox (module TEXT NOT NULL, entity_type TEXT NOT NULL, entity_id TEXT NOT NULL,
    deleted INTEGER NOT NULL DEFAULT 0, queued_at DATETIME NOT NULL, PRIMARY KEY (module, entity_type, entity_id));
CREATE TABLE sync_conflicts (id TEXT PRIMARY KEY, module TEXT NOT NULL, entity_type TEXT NOT NULL, entity_id TEXT NOT NULL,
    copy_id TEXT NOT NULL DEFAULT '', local_json TEXT NOT NULL, remote_json TEXT NOT NULL, created_at DATETIME NOT NULL, resolved_at DATETIME);
INSERT INTO sync_outbox VALUES ('bookmarks', 'bookmark', 'b1', 0, '2026-01-01 00:00:00');
INSERT INTO sync_outbox VALUES ('bookmarks', 'bookmark', 'b2', 1, '2026-01-02 00:00:00');
INSERT INTO sync_conflicts VALUES ('c1', 'bookmarks', 'bookmark', 'b1', '', '{"a":1}', '{"a":2}', '2026-01-03 00:00:00', NULL);
PRAGMA user_version = 1;`)
	if err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	st, err := Open(dbPath, cip)
	if err != nil {
		t.Fatalf("open v1: %v", err)
	}
	defer st.Close()

	items, err := st.ListSyncOutbox("bookmarks")
	if err != nil || len(items) != 2 || items[0].EntityID != "b1" || !items[1].Deleted || items[0].ID == 0 {
		t.Fatalf("outbox after upgrade: %+v err=%v", items, err)
	}
	c, err := st.GetSyncConflict("c1")
	if err != nil || c.LocalPayload != `{"a":1}` || c.RemotePayload != `{"a":2}` || c.Kind != "edit_conflict" || c.Resolved {
		t.Fatalf("conflict after upgrade: %+v err=%v", c, err)
	}
	if err := st.UpsertSyncCursor(SyncCursor{Module: "bookmarks", RemoteDeviceID: "devB", LastSeq: 3}); err != nil {
		t.Fatalf("cursor table missing: %v", err)
	}
	var uv int
	_ = st.DB().QueryRow(`PRAGMA user_version`).Scan(&uv)
	if uv != KernelSchemaVersion {
		t.Fatalf("user_version = %d", uv)
	}

	// Reopening is a no-op.
	_ = st.Close()
	st2, err := Open(dbPath, cip)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st2.Close()
	if items, _ := st2.ListSyncOutbox(""); len(items) != 2 {
		t.Fatalf("reopen changed outbox: %+v", items)
	}
}

func TestSyncTablesLedgerRoundTrip(t *testing.T) {
	st, _, _ := openTestStore(t)

	var hooked []string
	st.SetSyncOutboxHook(func(m string) { hooked = append(hooked, m) })
	st.SetSyncHLCFunc(func() string { return "0000000000100-000001-devA" })

	if err := st.RecordSyncChange("bookmarks", "bookmark", "b1", false); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordSyncChange("bookmarks", "bookmark", "b1", true); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordSyncChange("notes2", "note", "n1", false); err != nil {
		t.Fatal(err)
	}
	if len(hooked) != 3 {
		t.Fatalf("outbox hook calls = %v", hooked)
	}
	items, _ := st.ListSyncOutbox("bookmarks")
	if len(items) != 2 || items[0].HLC != "0000000000100-000001-devA" || !items[1].Deleted {
		t.Fatalf("outbox = %+v", items)
	}
	counts, _ := st.CountSyncOutbox()
	if counts["bookmarks"] != 1 || counts["notes2"] != 1 {
		t.Fatalf("distinct counts = %v", counts)
	}
	base, _ := st.GetSyncState("bookmarks", "bookmark", "b1")
	if base == nil || !base.LocalDirty || !base.Deleted || base.LocalHLC == "" {
		t.Fatalf("state = %+v", base)
	}
	if got := st.MaxKnownSyncHLC(); got != "0000000000100-000001-devA" {
		t.Fatalf("MaxKnownSyncHLC = %q", got)
	}
	if err := st.ClearSyncOutboxUpTo("bookmarks", items[0].ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.PendingOutboxCount("bookmarks"); n != 1 {
		t.Fatalf("pending after ClearUpTo = %d", n)
	}
	if err := st.ClearSyncOutboxEntity("bookmarks", "bookmark", "b1"); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.PendingOutboxCount("bookmarks"); n != 0 {
		t.Fatalf("pending after ClearEntity = %d", n)
	}

	if err := st.UpsertSyncCursor(SyncCursor{Module: "bookmarks", RemoteDeviceID: "devB", LastSeq: 7, LastSnapshot: "snap"}); err != nil {
		t.Fatal(err)
	}
	cur, _ := st.GetSyncCursor("bookmarks", "devB")
	if cur.LastSeq != 7 || cur.LastSnapshot != "snap" {
		t.Fatalf("cursor = %+v", cur)
	}
	if zero, _ := st.GetSyncCursor("bookmarks", "devC"); zero.LastSeq != 0 || zero.RemoteDeviceID != "devC" {
		t.Fatalf("missing cursor = %+v", zero)
	}

	if err := st.AddSyncConflict(SyncConflict{ID: "k1", Module: "bookmarks", EntityType: "bookmark", EntityID: "b1",
		Summary: "s", LocalPayload: `{"secret":"x"}`, RemotePayload: `{"secret":"y"}`}); err != nil {
		t.Fatal(err)
	}
	var stored string
	_ = st.DB().QueryRow(`SELECT local_payload FROM sync_conflicts WHERE id='k1'`).Scan(&stored)
	if !strings.HasPrefix(stored, "enc:") {
		t.Fatalf("conflict payload not sealed at rest: %q", stored)
	}
	open, _ := st.ListSyncConflictsFiltered(true, "bookmarks")
	if len(open) != 1 || open[0].LocalPayload != `{"secret":"x"}` {
		t.Fatalf("open conflicts = %+v", open)
	}
	if err := st.ResolveSyncConflictWithAction("k1", "use_local"); err != nil {
		t.Fatal(err)
	}
	c, _ := st.GetSyncConflict("k1")
	if !c.Resolved || c.Resolution != "use_local" || c.ResolvedAt == nil {
		t.Fatalf("resolved conflict = %+v", c)
	}
	if err := st.ResolveSyncConflict("missing"); err != ErrNotFound {
		t.Fatalf("resolve missing = %v", err)
	}

	if err := st.ResetSyncStateForModule("bookmarks"); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.ListSyncStates("bookmarks"); len(list) != 0 {
		t.Fatalf("states after reset = %+v", list)
	}
	if list, _ := st.ListSyncCursors("bookmarks"); len(list) != 0 {
		t.Fatalf("cursors after reset = %+v", list)
	}
}

// Without an engine, the fallback HLC carries this device's sync ID.
func TestRecordSyncChangeFallbackHLCUsesDeviceID(t *testing.T) {
	st, _, _ := openTestStore(t)
	cfg, err := st.GetSyncSettings()
	if err != nil || cfg.DeviceID == "" {
		t.Fatalf("settings: %+v err=%v", cfg, err)
	}
	if err := st.RecordSyncChange("m", "e", "1", false); err != nil {
		t.Fatal(err)
	}
	items, _ := st.ListSyncOutbox("m")
	if len(items) != 1 || !strings.HasSuffix(items[0].HLC, "-"+cfg.DeviceID) {
		t.Fatalf("fallback hlc = %+v", items)
	}
}

func TestSyncSettingsRoundTrip(t *testing.T) {
	st, _, _ := openTestStore(t)
	st.SetSyncDefaults(func() SyncSettings {
		d := DefaultSyncSettings()
		d.Prefix = "starter-hub/"
		d.Modules = map[string]bool{"bookmarks": true}
		return d
	})

	first, err := st.GetSyncSettings()
	if err != nil {
		t.Fatal(err)
	}
	if first.DeviceID == "" || first.Prefix != "starter-hub" || !first.ModuleEnabled("bookmarks") {
		t.Fatalf("defaults = %+v", first)
	}
	again, _ := st.GetSyncSettings()
	if again.DeviceID != first.DeviceID {
		t.Fatalf("device id not stable: %s vs %s", again.DeviceID, first.DeviceID)
	}

	in := first.Clone()
	in.SecretKey, in.Passphrase = "sk", "pass"
	in.Modules = map[string]bool{"bookmarks": false, "pomodoro": true}
	in.ApplyModes = map[string]string{"pomodoro": "weird"}
	in.QuotaMB = 1
	saved, err := st.SaveSyncSettings(in)
	if err != nil {
		t.Fatal(err)
	}
	if saved.QuotaMB != 128 || saved.ApplyMode("pomodoro") != "preview" || !saved.HasSecret {
		t.Fatalf("normalized = %+v", saved)
	}

	// Blank secrets keep the stored ones; a saved module set replaces the defaults.
	blank := saved.Redacted()
	if blank.SecretKey != "" || blank.Passphrase != "" || !blank.HasPassphrase {
		t.Fatalf("redacted = %+v", blank)
	}
	if _, err := st.SaveSyncSettings(blank); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetSyncSettings()
	if got.SecretKey != "sk" || got.Passphrase != "pass" || got.ModuleEnabled("bookmarks") || !got.ModuleEnabled("pomodoro") {
		t.Fatalf("reloaded = %+v", got)
	}

	// Sealed at rest.
	var val string
	var sealed []byte
	_ = st.DB().QueryRow(`SELECT value, sealed FROM app_settings WHERE key=?`, SyncSettingsKey).Scan(&val, &sealed)
	if val != "" || len(sealed) == 0 || strings.Contains(string(sealed), "pass") {
		t.Fatalf("settings not sealed: value=%q", val)
	}
}

// Flagship Dashbord persists modules as a typed struct whose tags are the module IDs; the kernel's
// map reads the same JSON.
func TestSyncSettingsReadsFlagshipJSON(t *testing.T) {
	var s SyncSettings
	if err := json.Unmarshal([]byte(`{"device_id":"d","modules":{"notes":true,"proxyd":false,"collect":true},"proxyd_apply_mode":"auto"}`), &s); err != nil {
		t.Fatal(err)
	}
	if !s.ModuleEnabled("notes") || s.ModuleEnabled("proxyd") || !s.ModuleEnabled("collect") || s.ModuleEnabled("rss") {
		t.Fatalf("modules = %+v", s.Modules)
	}
}
