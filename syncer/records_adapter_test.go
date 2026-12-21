package syncer

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/store"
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

func TestRecordsAdapterTwoDeviceSyncAndFieldMerge(t *testing.T) {
	be := NewMemoryBackend()
	stA, engA := openTestRecordsDevice(t, "DevA", be, false)
	stB, engB := openTestRecordsDevice(t, "DevB", be, false)
	ctx := context.Background()

	// Local-only record must never sync; synced record with secret redacts secret when SyncCredentials=false.
	if err := stA.UpsertModuleRecord(store.ModuleRecord{
		ModuleID: "notes", Collection: "drafts", RecordID: "local-1",
		Body: map[string]any{"title": "Local only"}, LocalOnly: true,
	}, ""); err != nil {
		t.Fatal(err)
	}
	if err := stA.UpsertModuleRecord(store.ModuleRecord{
		ModuleID: "app", Collection: "items", RecordID: "r1",
		Body:    map[string]any{"title": "Alpha", "count": 1},
		Secrets: map[string]string{"token": "secret-A"},
	}, ""); err != nil {
		t.Fatal(err)
	}

	rep, err := engA.RunSync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Modules[RecordsModule].Pushed != 1 {
		t.Fatalf("expected 1 pushed record (excluding local_only), got %+v", rep.Modules[RecordsModule])
	}

	if _, err := engB.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := stB.GetModuleRecord("notes", "drafts", "local-1"); err == nil {
		t.Fatalf("local_only record should not sync to B")
	}
	gotB, err := stB.GetModuleRecord("app", "items", "r1")
	if err != nil {
		t.Fatal(err)
	}
	if gotB.Body["title"] != "Alpha" || len(gotB.Secrets) != 0 {
		t.Fatalf("unexpected synced record on B: %+v", gotB)
	}

	// Converged: second sync pushes nothing on both devices.
	if rep, err := engB.RunSync(ctx, nil); err != nil || rep.Modules[RecordsModule].Pushed != 0 {
		t.Fatalf("B second sync should push 0, got %+v err=%v", rep.Modules[RecordsModule], err)
	}
	if rep, err := engA.RunSync(ctx, nil); err != nil || rep.Modules[RecordsModule].Pushed != 0 {
		t.Fatalf("A second sync should push 0, got %+v err=%v", rep.Modules[RecordsModule], err)
	}

	// Device B sets its own local secret; Device A updates a body field (still without SyncCredentials).
	// Device B must keep its local secret when pulling A's body update.
	if err := stB.UpsertModuleRecord(store.ModuleRecord{
		ModuleID: "app", Collection: "items", RecordID: "r1",
		Body:    map[string]any{"title": "Alpha", "count": 1},
		Secrets: map[string]string{"token": "secret-B"},
	}, ""); err != nil {
		t.Fatal(err)
	}
	if err := stA.UpsertModuleRecord(store.ModuleRecord{
		ModuleID: "app", Collection: "items", RecordID: "r1",
		Body: map[string]any{"title": "Alpha-v2", "count": 1},
	}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := engA.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := engB.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	gotB, err = stB.GetModuleRecord("app", "items", "r1")
	if err != nil {
		t.Fatal(err)
	}
	if gotB.Body["title"] != "Alpha-v2" || gotB.Secrets["token"] != "secret-B" {
		t.Fatalf("B should merge title and preserve local secret, got %+v", gotB)
	}

	// Snapshot restore: create a snapshot, add r2 and delete r1, then restore snapshot.
	if _, err := engA.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	// Force a backup so we can verify RestoreSnapshot round-trip directly.
	adA := NewRecordsAdapter(stA)
	snap, err := adA.ExportAll(ctx, ExportOpts{IncludeCredentials: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := stA.UpsertModuleRecord(store.ModuleRecord{
		ModuleID: "app", Collection: "items", RecordID: "r2",
		Body: map[string]any{"title": "After snapshot"},
	}, ""); err != nil {
		t.Fatal(err)
	}
	if err := stA.DeleteModuleRecord("app", "items", "r1"); err != nil {
		t.Fatal(err)
	}

	res, err := adA.RestoreSnapshot(ctx, snap, ApplyOpts{IncludeCredentials: true})
	if err != nil || res.Restored != 1 {
		t.Fatalf("RestoreSnapshot = %+v err=%v", res, err)
	}
	if _, err := stA.GetModuleRecord("app", "items", "r1"); err != nil {
		t.Fatalf("r1 should be restored: %v", err)
	}
	if _, err := stA.GetModuleRecord("app", "items", "r2"); err == nil {
		t.Fatalf("r2 created after snapshot should be removed")
	}
	if _, err := stA.GetModuleRecord("notes", "drafts", "local-1"); err != nil {
		t.Fatalf("local_only record must survive RestoreSnapshot: %v", err)
	}
}

func TestRecordsAdapterCredentialsSyncWhenEnabled(t *testing.T) {
	be := NewMemoryBackend()
	stA, engA := openTestRecordsDevice(t, "DevA", be, true)
	stB, engB := openTestRecordsDevice(t, "DevB", be, true)
	ctx := context.Background()

	if err := stA.UpsertModuleRecord(store.ModuleRecord{
		ModuleID: "app", Collection: "creds", RecordID: "c1",
		Body:    map[string]any{"label": "API"},
		Secrets: map[string]string{"key": "top-secret"},
	}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := engA.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := engB.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	gotB, err := stB.GetModuleRecord("app", "creds", "c1")
	if err != nil {
		t.Fatal(err)
	}
	if gotB.Secrets["key"] != "top-secret" {
		t.Fatalf("expected secret to sync when IncludeCredentials=true, got %+v", gotB.Secrets)
	}
}
