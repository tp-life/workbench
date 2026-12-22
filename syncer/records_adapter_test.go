package syncer

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/store"
)

func openTestRecordsDevice(t *testing.T, name string, be Backend, includeCreds bool) (*store.Store, *Engine) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := New(st.SyncTables, st, dir)
	eng.BackendOverride = be
	eng.KDFMinIters = 1000
	eng.Register(NewRecordsAdapter(st))
	t.Cleanup(func() { _ = eng.Close() })

	cfg, err := st.GetSyncSettings()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Enabled = true
	cfg.DeviceName = name
	cfg.Endpoint = "https://mock.r2.example"
	cfg.Bucket = "bucket"
	cfg.AccessKey = "ak"
	cfg.SecretKey = "sk"
	cfg.Passphrase = "records-test-pass"
	cfg.SyncCredentials = includeCreds
	cfg.Modules = map[string]bool{RecordsModule: true}
	if _, err := st.SaveSyncSettings(cfg); err != nil {
		t.Fatal(err)
	}
	return st, eng
}

func putRecord(t *testing.T, st *store.Store, in store.ModuleRecordInput) {
	t.Helper()
	if _, err := st.PutModuleRecord(in, false); err != nil {
		t.Fatalf("PutModuleRecord %s/%s/%s: %v", in.ModuleID, in.Collection, in.ID, err)
	}
}

func patchRecord(t *testing.T, st *store.Store, mod, col, id string, patch map[string]any) {
	t.Helper()
	if _, err := st.PatchModuleRecord(store.ModuleRecordPatch{ModuleID: mod, Collection: col, ID: id, Patch: patch}, false); err != nil {
		t.Fatalf("PatchModuleRecord: %v", err)
	}
}

func getDoc(t *testing.T, st *store.Store, mod, col, id string) (map[string]any, *store.ModuleRecord) {
	t.Helper()
	rec, err := st.GetModuleRecord(mod, col, id, true)
	if err != nil {
		t.Fatalf("GetModuleRecord %s/%s/%s: %v", mod, col, id, err)
	}
	var doc map[string]any
	_ = json.Unmarshal(rec.Data, &doc)
	return doc, rec
}

func countConflicts(t *testing.T, st *store.Store) int {
	t.Helper()
	list, err := st.ListSyncConflictsFiltered(false, RecordsModule)
	if err != nil {
		t.Fatal(err)
	}
	return len(list)
}

func syncRounds(t *testing.T, engs ...*Engine) {
	t.Helper()
	for _, e := range engs {
		if _, err := e.RunSync(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
	}
}

func assertConverged(t *testing.T, be *MemoryBackend, engs ...*Engine) {
	t.Helper()
	be.ResetStats()
	syncRounds(t, engs...)
	syncRounds(t, engs...)
	if be.UploadedBytes != 0 {
		t.Fatalf("converged sync uploaded %d bytes", be.UploadedBytes)
	}
}

func TestRecordsAdapterTwoDeviceSyncAndFieldMerge(t *testing.T) {
	be := NewMemoryBackend()
	stA, engA := openTestRecordsDevice(t, "DevA", be, false)
	stB, engB := openTestRecordsDevice(t, "DevB", be, false)
	ctx := context.Background()

	// Local-only record must never sync; synced record with secret redacts secret when SyncCredentials=false.
	putRecord(t, stA, store.ModuleRecordInput{ModuleID: "notes", Collection: "drafts", ID: "local-1", Data: json.RawMessage(`{"title":"Local only"}`), LocalOnly: true})
	putRecord(t, stA, store.ModuleRecordInput{ModuleID: "app", Collection: "items", ID: "r1", Data: json.RawMessage(`{"title":"Alpha","count":1}`), Secrets: map[string]string{"token": "secret-A"}})

	rep, err := engA.RunSync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Modules[RecordsModule].Pushed != 1 {
		t.Fatalf("expected 1 pushed record (excluding local_only), got %+v", rep.Modules[RecordsModule])
	}
	syncRounds(t, engB)
	if _, err := stB.GetModuleRecord("notes", "drafts", "local-1", false); err == nil {
		t.Fatalf("local_only record should not sync to B")
	}
	doc, gotB := getDoc(t, stB, "app", "items", "r1")
	if doc["title"] != "Alpha" || len(gotB.Secrets) != 0 {
		t.Fatalf("unexpected synced record on B: %+v", gotB)
	}
	// A holds a secret, B none, credentials off: still converges (no redacted_secrets ping-pong).
	assertConverged(t, be, engA, engB)

	// B sets its own local secret; A updates a body field. B keeps its secret when pulling A's update.
	putRecord(t, stB, store.ModuleRecordInput{ModuleID: "app", Collection: "items", ID: "r1", Data: json.RawMessage(`{"title":"Alpha","count":1}`), Secrets: map[string]string{"token": "secret-B"}})
	patchRecord(t, stA, "app", "items", "r1", map[string]any{"title": "Alpha-v2"})
	syncRounds(t, engA, engB, engA)
	doc, gotB = getDoc(t, stB, "app", "items", "r1")
	if doc["title"] != "Alpha-v2" || gotB.Secrets["token"] != "secret-B" {
		t.Fatalf("B should take the new title and keep its local secret, got %v %+v", doc, gotB.Secrets)
	}
	if _, gotA := getDoc(t, stA, "app", "items", "r1"); gotA.Secrets["token"] != "secret-A" {
		t.Fatalf("A must keep its own secret, got %+v", gotA.Secrets)
	}
	assertConverged(t, be, engA, engB)

	// Offline edits to different fields merge on both devices without a conflict.
	patchRecord(t, stA, "app", "items", "r1", map[string]any{"count": 2})
	patchRecord(t, stB, "app", "items", "r1", map[string]any{"note": "from B"})
	syncRounds(t, engA, engB, engA, engB)
	for name, st := range map[string]*store.Store{"A": stA, "B": stB} {
		doc, _ := getDoc(t, st, "app", "items", "r1")
		if doc["title"] != "Alpha-v2" || doc["count"] != float64(2) || doc["note"] != "from B" {
			t.Fatalf("device %s merged document: %v", name, doc)
		}
	}
	if n := countConflicts(t, stA); n != 0 {
		t.Fatalf("disjoint field edits must not log conflicts on A, got %d", n)
	}
	assertConverged(t, be, engA, engB)

	// Delete propagates.
	if _, err := stA.DeleteModuleRecord("app", "items", "r1"); err != nil {
		t.Fatal(err)
	}
	syncRounds(t, engA, engB)
	if _, err := stB.GetModuleRecord("app", "items", "r1", false); err == nil {
		t.Fatalf("delete did not propagate to B")
	}
	assertConverged(t, be, engA, engB)
}

func TestRecordsAdapterSameFieldConflictConverges(t *testing.T) {
	be := NewMemoryBackend()
	stA, engA := openTestRecordsDevice(t, "DevA", be, false)
	stB, engB := openTestRecordsDevice(t, "DevB", be, false)

	putRecord(t, stA, store.ModuleRecordInput{ModuleID: "app", Collection: "items", ID: "r1", Data: json.RawMessage(`{"title":"base"}`)})
	syncRounds(t, engA, engB)
	patchRecord(t, stA, "app", "items", "r1", map[string]any{"title": "from A"})
	patchRecord(t, stB, "app", "items", "r1", map[string]any{"title": "from B"})
	syncRounds(t, engA, engB, engA, engB)

	docA, _ := getDoc(t, stA, "app", "items", "r1")
	docB, _ := getDoc(t, stB, "app", "items", "r1")
	if docA["title"] != docB["title"] || (docA["title"] != "from A" && docA["title"] != "from B") {
		t.Fatalf("same-field edits must converge to one side: A=%v B=%v", docA, docB)
	}
	nA, nB := countConflicts(t, stA), countConflicts(t, stB)
	if nA+nB == 0 {
		t.Fatalf("a same-field collision must be logged in the Conflict Center")
	}
	assertConverged(t, be, engA, engB)
}

func TestRecordsAdapterCredentialsSyncWhenEnabled(t *testing.T) {
	be := NewMemoryBackend()
	stA, engA := openTestRecordsDevice(t, "DevA", be, true)
	stB, engB := openTestRecordsDevice(t, "DevB", be, true)

	putRecord(t, stA, store.ModuleRecordInput{ModuleID: "app", Collection: "creds", ID: "c1", Data: json.RawMessage(`{"label":"API"}`), Secrets: map[string]string{"key": "top-secret"}})
	syncRounds(t, engA, engB)
	if _, gotB := getDoc(t, stB, "app", "creds", "c1"); gotB.Secrets["key"] != "top-secret" {
		t.Fatalf("expected secret to sync when IncludeCredentials=true, got %+v", gotB.Secrets)
	}
	assertConverged(t, be, engA, engB)

	// Clearing the secret on A clears it on B.
	if _, err := stA.PatchModuleRecord(store.ModuleRecordPatch{ModuleID: "app", Collection: "creds", ID: "c1", ClearSecrets: []string{"key"}}, false); err != nil {
		t.Fatal(err)
	}
	syncRounds(t, engA, engB)
	if _, gotB := getDoc(t, stB, "app", "creds", "c1"); len(gotB.Secrets) != 0 {
		t.Fatalf("cleared secret must clear on B, got %+v", gotB.Secrets)
	}
	assertConverged(t, be, engA, engB)
}

func TestRecordsAdapterRestoreSnapshotRoundTrip(t *testing.T) {
	be := NewMemoryBackend()
	stA, _ := openTestRecordsDevice(t, "DevA", be, true)
	ctx := context.Background()
	putRecord(t, stA, store.ModuleRecordInput{ModuleID: "app", Collection: "items", ID: "r1", Data: json.RawMessage(`{"title":"Kept"}`), Secrets: map[string]string{"k": "v"}, IdxStr1: "tag", IdxNum1: 3})
	putRecord(t, stA, store.ModuleRecordInput{ModuleID: "notes", Collection: "drafts", ID: "local-1", Data: json.RawMessage(`{}`), LocalOnly: true})

	ad := NewRecordsAdapter(stA)
	snap, err := ad.ExportAll(ctx, ExportOpts{IncludeCredentials: true})
	if err != nil {
		t.Fatal(err)
	}
	putRecord(t, stA, store.ModuleRecordInput{ModuleID: "app", Collection: "items", ID: "r2", Data: json.RawMessage(`{"title":"After snapshot"}`)})
	patchRecord(t, stA, "app", "items", "r1", map[string]any{"title": "Changed"})

	res, err := ad.RestoreSnapshot(ctx, snap, ApplyOpts{IncludeCredentials: true})
	if err != nil || res.Restored != 1 {
		t.Fatalf("RestoreSnapshot = %+v err=%v", res, err)
	}
	doc, rec := getDoc(t, stA, "app", "items", "r1")
	if doc["title"] != "Kept" || rec.Secrets["k"] != "v" || rec.IdxStr1 != "tag" || rec.IdxNum1 != 3 {
		t.Fatalf("r1 not restored: %v %+v", doc, rec)
	}
	if _, err := stA.GetModuleRecord("app", "items", "r2", false); err == nil {
		t.Fatalf("r2 created after snapshot should be removed")
	}
	if _, err := stA.GetModuleRecord("notes", "drafts", "local-1", false); err != nil {
		t.Fatalf("local_only record must survive RestoreSnapshot: %v", err)
	}
}
