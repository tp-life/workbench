package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/store"
)

func openSyncTestStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "workbench.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, dir
}

// kvAdapter is a tiny test Adapter used to exercise Engine Pull/Merge/Push/Restore/Backup independently.
type kvAdapter struct {
	mu   sync.Mutex
	mod  string
	data map[string]string
}

func newKVAdapter(mod string) *kvAdapter {
	return &kvAdapter{mod: mod, data: map[string]string{}}
}

func (a *kvAdapter) Module() string { return a.mod }

func (a *kvAdapter) Set(k, v string) {
	a.mu.Lock()
	a.data[k] = v
	a.mu.Unlock()
}

func (a *kvAdapter) Get(k string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	v, ok := a.data[k]
	return v, ok
}

func (a *kvAdapter) ExportAll(_ context.Context, _ ExportOpts) ([]ChangeRecord, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []ChangeRecord
	for k, v := range a.data {
		raw, _ := json.Marshal(map[string]string{"v": v})
		h, _ := CanonicalHash(map[string]string{"v": v})
		out = append(out, ChangeRecord{EntityType: "kv", EntityID: k, Hash: h, Payload: raw})
	}
	return out, nil
}

func (a *kvAdapter) ExportEntity(_ context.Context, _, id string, _ ExportOpts) (*ChangeRecord, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	v, ok := a.data[id]
	if !ok {
		return nil, nil
	}
	raw, _ := json.Marshal(map[string]string{"v": v})
	h, _ := CanonicalHash(map[string]string{"v": v})
	return &ChangeRecord{EntityType: "kv", EntityID: id, Hash: h, Payload: raw}, nil
}

func (a *kvAdapter) ApplyRemote(_ context.Context, rec ChangeRecord, base *store.SyncState, _ ApplyOpts) (ApplyResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if base != nil && CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
		return ApplyResult{Applied: false}, nil
	}
	if rec.Deleted {
		delete(a.data, rec.EntityID)
		return ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC}, nil
	}
	var body struct{ V string }
	_ = json.Unmarshal(rec.Payload, &body)
	a.data[rec.EntityID] = body.V
	return ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
}

func (a *kvAdapter) RestoreSnapshot(_ context.Context, records []ChangeRecord, _ ApplyOpts) (RestoreResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.data = map[string]string{}
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		var body struct{ V string }
		_ = json.Unmarshal(rec.Payload, &body)
		a.data[rec.EntityID] = body.V
	}
	return RestoreResult{Restored: len(a.data)}, nil
}

func TestCryptoSealOpenAndAADTamper(t *testing.T) {
	meta, key, err := NewMetaFile("my-strong-passphrase", 1, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyMeta(meta, "wrong-passphrase"); !errors.Is(err, ErrInvalidPassphrase) {
		t.Fatalf("expected ErrInvalidPassphrase, got %v", err)
	}
	key2, err := VerifyMeta(meta, "my-strong-passphrase")
	if err != nil || string(key2) != string(key) {
		t.Fatalf("verify meta mismatch: err=%v", err)
	}

	plain := []byte(`{"hello":"world","nested":{"b":2,"a":1}}`)
	sealed, err := Seal(key, "sync/notes/logs/devA/00000001.enc", plain)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := Open(key, "sync/notes/logs/devA/00000001.enc", sealed)
	if err != nil || string(opened) != string(plain) {
		t.Fatalf("open failed: %v %q", err, string(opened))
	}
	// Moving the ciphertext to another object key MUST fail AAD authentication.
	if _, err := Open(key, "sync/notes/logs/devA/00000002.enc", sealed); err == nil {
		t.Fatal("expected AAD failure when objectKey differs")
	}
}

func TestHLCOrderingAndObserve(t *testing.T) {
	cA := NewClock("devA")
	cB := NewClock("devB")
	t1 := cA.Next()
	t2 := cA.Next()
	if CompareHLC(t1, t2) >= 0 {
		t.Fatalf("expected t1 < t2: %s vs %s", t1, t2)
	}
	// Simulate B clock behind A by 1 hour.
	cB.SetNowFunc(func() time.Time { return time.Now().Add(-time.Hour) })
	cB.Observe(t2)
	t3 := cB.Next()
	if CompareHLC(t2, t3) >= 0 {
		t.Fatalf("expected t3 > t2 even with skewed wall clock: %s vs %s", t2, t3)
	}
}

func TestDualClientSyncZeroPingPongAndPassphraseGate(t *testing.T) {
	be := NewMemoryBackend()
	stA, dirA := openSyncTestStore(t)
	stB, dirB := openSyncTestStore(t)

	setupEngine := func(st *store.Store, dir, name, pass string) (*Engine, *kvAdapter) {
		cfg, _ := st.GetSyncSettings()
		cfg.DeviceName = name
		cfg.Endpoint = "https://mock.r2.example"
		cfg.Bucket = "priv"
		cfg.AccessKey = "ak"
		cfg.SecretKey = "sk"
		cfg.Passphrase = pass
		cfg.Modules = map[string]bool{"notes": true}
		_, _ = st.SaveSyncSettings(cfg)

		eng := New(st.SyncTables, st, dir)
		eng.BackendOverride = be
		eng.KDFMinIters = 1000
		kv := newKVAdapter("notes")
		eng.Register(kv)
		return eng, kv
	}

	engA, kvA := setupEngine(stA, dirA, "Mac-A", "secret-pass-123")
	engB, kvB := setupEngine(stB, dirB, "Mac-B", "secret-pass-123")
	ctx := context.Background()

	// Device A writes data and syncs.
	kvA.Set("k1", "hello from A")
	repA, err := engA.RunSync(ctx, nil)
	if err != nil || repA.Modules["notes"].Pushed != 1 {
		t.Fatalf("A sync 1: err=%v rep=%+v", err, repA)
	}

	// Wrong passphrase on a third client must be rejected before touching bucket data.
	stC, dirC := openSyncTestStore(t)
	engC, _ := setupEngine(stC, dirC, "Mac-C", "wrong-pass-999")
	if _, err := engC.RunSync(ctx, nil); !errors.Is(err, ErrInvalidPassphrase) {
		t.Fatalf("expected wrong passphrase rejection, got %v", err)
	}

	// Device B cold-starts and pulls from A.
	repB, err := engB.RunSync(ctx, nil)
	if err != nil || repB.Modules["notes"].Pulled != 1 {
		t.Fatalf("B sync 1: err=%v rep=%+v", err, repB)
	}
	if v, ok := kvB.Get("k1"); !ok || v != "hello from A" {
		t.Fatalf("B did not receive k1: %q %v", v, ok)
	}

	// Zero-ping-pong check: second sync on B and A must upload 0 bytes!
	be.ResetStats()
	repB2, err := engB.RunSync(ctx, nil)
	if err != nil || repB2.Modules["notes"].Pushed != 0 || be.UploadedBytes != 0 {
		t.Fatalf("expected 0-byte second sync on B, got pushed=%d bytes=%d err=%v", repB2.Modules["notes"].Pushed, be.UploadedBytes, err)
	}
	repA2, err := engA.RunSync(ctx, nil)
	if err != nil || repA2.Modules["notes"].Pushed != 0 || be.UploadedBytes != 0 {
		t.Fatalf("expected 0-byte second sync on A, got pushed=%d bytes=%d err=%v", repA2.Modules["notes"].Pushed, be.UploadedBytes, err)
	}

}

func TestQuotaCircuitBreakerAndGFSGC(t *testing.T) {
	be := NewMemoryBackend()
	st, dir := openSyncTestStore(t)
	cfg, _ := st.GetSyncSettings()
	cfg.Endpoint = "https://mock.r2.example"
	cfg.Bucket = "priv"
	cfg.AccessKey = "ak"
	cfg.SecretKey = "sk"
	cfg.Passphrase = "quota-pass-123"
	cfg.QuotaMB = 128 // normalized min 128 MB
	cfg.SnapshotDailyKeep = 2
	cfg.SnapshotWeeklyKeep = 1
	cfg.MaxDeviceBackups = 2
	cfg.Modules = map[string]bool{"notes": true}
	cfg, _ = st.SaveSyncSettings(cfg)

	eng := New(st.SyncTables, st, dir)
	eng.BackendOverride = be
	eng.KDFMinIters = 1000
	kv := newKVAdapter("notes")
	eng.Register(kv)

	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	eng.NowFunc = func() time.Time { return now }

	// Seed meta.json + multiple snapshots across 10 days + 4 device backups.
	if _, err := eng.InitOrVerifyPassphrase(ctx, cfg.Passphrase, false); err != nil {
		t.Fatal(err)
	}
	for d := 0; d < 10; d++ {
		ts := now.AddDate(0, 0, -d)
		k := "sync/notes/snapshots/" + ts.Format("20060102T150405Z") + "_dev1.enc"
		be.PutAt(k, make([]byte, 1024), ts)
	}
	for i := 0; i < 4; i++ {
		ts := now.AddDate(0, 0, -i)
		k := "backups/dev1/" + ts.Format("20060102T150405Z") + "_full.enc"
		be.PutAt(k, make([]byte, 2048), ts)
	}

	gcRep, err := eng.ManualGC(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if gcRep.DeletedBackups != 2 {
		t.Fatalf("expected 2 old backups deleted (keep 2 of 4), got %d", gcRep.DeletedBackups)
	}
	if gcRep.DeletedSnapshots < 5 {
		t.Fatalf("expected GFS to prune old snapshots, deleted=%d", gcRep.DeletedSnapshots)
	}

	// Simulate an un-reclaimable object exceeding 128 MB quota -> RunSync must trip circuit breaker!
	be.PutAt("sync/notes/snapshots/20261210T120000Z_dev1.enc", make([]byte, 129*1024*1024), now)
	kv.Set("blocked", "data")
	_, err = eng.RunSync(ctx, nil)
	if err == nil {
		t.Fatal("expected quota circuit breaker error when bucket >= 100% after aggressive GC")
	}
}
