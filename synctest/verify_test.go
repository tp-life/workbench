package synctest_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
	"github.com/tp-life/workbench/synctest"
)

type kernelRecordAdapter struct {
	st *store.Store
}

func (a *kernelRecordAdapter) Module() string { return "module_data" }

func (a *kernelRecordAdapter) PendingOutboxCount(mod string) (int, error) {
	var cnt int
	err := a.st.DB().QueryRow(`SELECT COUNT(1) FROM sync_outbox WHERE module = ?`, mod).Scan(&cnt)
	return cnt, err
}

func (a *kernelRecordAdapter) ExportAll(_ context.Context, includeCreds bool) ([]synctest.Record, error) {
	recs, _, err := a.st.QueryModuleRecords(store.ModuleRecordQuery{ModuleID: "demo-mod", Collection: "items", Limit: 100})
	if err != nil {
		return nil, err
	}
	out := make([]synctest.Record, 0, len(recs))
	for _, r := range recs {
		if r.LocalOnly {
			continue
		}
		full, err := a.st.GetModuleRecord(r.ModuleID, r.Collection, r.ID, true)
		if err != nil {
			return nil, err
		}
		if !includeCreds {
			full.Secrets = nil
		}
		raw, _ := json.Marshal(full)
		h, _ := synctest.CanonicalHash(full)
		out = append(out, synctest.Record{
			EntityType: "record",
			EntityID:   store.ModuleRecordSyncID(r.ModuleID, r.Collection, r.ID),
			Hash:       h,
			Payload:    raw,
			FieldHLCs:  full.FieldHLCs,
		})
	}
	return out, nil
}

func (a *kernelRecordAdapter) ExportEntity(ctx context.Context, entityType, entityID string, includeCreds bool) (*synctest.Record, error) {
	all, err := a.ExportAll(ctx, includeCreds)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].EntityType == entityType && all[i].EntityID == entityID {
			return &all[i], nil
		}
	}
	return nil, nil
}

func (a *kernelRecordAdapter) ApplyRemote(ctx context.Context, rec synctest.Record, includeCreds bool) (synctest.ApplyOutcome, error) {
	if rec.Deleted {
		_, _ = a.st.DB().Exec(`DELETE FROM module_records WHERE module_id='demo-mod' AND collection='items'`)
		return synctest.ApplyOutcome{Applied: true, NewHash: "deleted", NewHLC: rec.HLC}, nil
	}
	cur, _ := a.ExportEntity(ctx, rec.EntityType, rec.EntityID, includeCreds)
	if cur != nil && cur.Hash == rec.Hash {
		return synctest.ApplyOutcome{Applied: true, NeedsPush: false, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
	}
	var mr store.ModuleRecord
	if err := json.Unmarshal(rec.Payload, &mr); err != nil {
		return synctest.ApplyOutcome{}, err
	}
	if err := a.st.SyncUpsertModuleRecord(mr, includeCreds); err != nil {
		return synctest.ApplyOutcome{}, err
	}
	return synctest.ApplyOutcome{Applied: true, NeedsPush: false, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
}

func (a *kernelRecordAdapter) RestoreSnapshot(_ context.Context, records []synctest.Record, includeCreds bool) (int, error) {
	n := 0
	for _, r := range records {
		if r.Deleted {
			continue
		}
		var mr store.ModuleRecord
		if json.Unmarshal(r.Payload, &mr) == nil {
			if a.st.SyncUpsertModuleRecord(mr, includeCreds) == nil {
				n++
			}
		}
	}
	return n, nil
}

func openKernelStore(t *testing.T, name string) *store.Store {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, name+".key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, name+".db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestKernelVerifyAdapter(t *testing.T) {
	stA := openKernelStore(t, "a")
	stB := openKernelStore(t, "b")
	adA := &kernelRecordAdapter{st: stA}
	adB := &kernelRecordAdapter{st: stB}

	synctest.VerifyAdapter(t, synctest.Harness{
		DeviceA:       adA,
		DeviceB:       adB,
		DeviceBOutbox: adB,
		SeedDeviceA: func(t *testing.T) (string, string) {
			if _, err := stA.PutModuleRecord(store.ModuleRecordInput{
				ModuleID: "demo-mod", Collection: "items", ID: "r1",
				Data: json.RawMessage(`{"title":"Alpha","step":1}`),
			}, false); err != nil {
				t.Fatal(err)
			}
			return "record", store.ModuleRecordSyncID("demo-mod", "items", "r1")
		},
		MutateDeviceA: func(t *testing.T) {
			if _, err := stA.PatchModuleRecord(store.ModuleRecordPatch{
				ModuleID: "demo-mod", Collection: "items", ID: "r1", Patch: map[string]any{"step": 2},
			}, false); err != nil {
				t.Fatal(err)
			}
		},
		DeleteDeviceA: func(t *testing.T) {
			if _, err := stA.DeleteModuleRecord("demo-mod", "items", "r1"); err != nil {
				t.Fatal(err)
			}
		},
	})
}

// The kernel's own module_records adapter passes the exported compliance suite (natural-key
// UUIDv5, 0-byte second sync, update, delete, snapshot restore).
func TestRecordsAdapterCompliance(t *testing.T) {
	stA := openKernelStore(t, "ra")
	stB := openKernelStore(t, "rb")
	synctest.VerifySyncAdapter(t, synctest.SyncHarness{
		DeviceA:       syncer.NewRecordsAdapter(stA),
		DeviceB:       syncer.NewRecordsAdapter(stB),
		DeviceBOutbox: stB.SyncTables,
		SeedDeviceA: func(t *testing.T) (string, string) {
			if _, err := stA.PutModuleRecord(store.ModuleRecordInput{
				ModuleID: "reading-tracker", Collection: "books", ID: "ddia-2026",
				Data:    json.RawMessage(`{"title":"Designing Data-Intensive Applications","chapter":3,"rating":5}`),
				Secrets: map[string]string{"api_note": "secret-token"},
				IdxStr1: "reading", IdxNum1: 3, SearchText: "DDIA Kleppmann distributed systems",
			}, true); err != nil {
				t.Fatalf("PutModuleRecord seed: %v", err)
			}
			return "record", store.ModuleRecordSyncID("reading-tracker", "books", "ddia-2026")
		},
		MutateDeviceA: func(t *testing.T) {
			if _, err := stA.PatchModuleRecord(store.ModuleRecordPatch{
				ModuleID: "reading-tracker", Collection: "books", ID: "ddia-2026", Patch: map[string]any{"chapter": 7},
			}, false); err != nil {
				t.Fatalf("PatchModuleRecord: %v", err)
			}
		},
		DeleteDeviceA: func(t *testing.T) {
			if _, err := stA.DeleteModuleRecord("reading-tracker", "books", "ddia-2026"); err != nil {
				t.Fatalf("DeleteModuleRecord: %v", err)
			}
		},
	})
}
