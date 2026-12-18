package synctest_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/synctest"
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
	recs, err := a.st.QueryModuleRecords("demo-mod", "items", store.RecordQuery{Limit: 100})
	if err != nil {
		return nil, err
	}
	out := make([]synctest.Record, 0, len(recs))
	for _, r := range recs {
		if r.LocalOnly {
			continue
		}
		full, err := a.st.GetModuleRecord(r.ModuleID, r.Collection, r.RecordID)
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
			EntityID:   store.SyncDeterministicUUID5("module-record:" + r.ModuleID + ":" + r.Collection + ":" + r.RecordID),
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
	if err := a.st.SyncApplyModuleRecord(mr, includeCreds); err != nil {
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
			if a.st.SyncApplyModuleRecord(mr, includeCreds) == nil {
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
			err := stA.UpsertModuleRecord(store.ModuleRecord{
				ModuleID:   "demo-mod",
				Collection: "items",
				RecordID:   "r1",
				Body:       map[string]any{"title": "Alpha", "step": 1},
			}, "0001760000001-0000-dev-a")
			if err != nil {
				t.Fatal(err)
			}
			return "record", store.SyncDeterministicUUID5("module-record:demo-mod:items:r1")
		},
		MutateDeviceA: func(t *testing.T) {
			err := stA.UpsertModuleRecord(store.ModuleRecord{
				ModuleID:   "demo-mod",
				Collection: "items",
				RecordID:   "r1",
				Body:       map[string]any{"title": "Alpha", "step": 2},
			}, "0001760000002-0000-dev-a")
			if err != nil {
				t.Fatal(err)
			}
		},
		DeleteDeviceA: func(t *testing.T) {
			if err := stA.DeleteModuleRecord("demo-mod", "items", "r1"); err != nil {
				t.Fatal(err)
			}
		},
	})
}
