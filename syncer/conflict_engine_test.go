package syncer

import (
	"context"
	"testing"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/store"
)

func setupTestKVEngine(t *testing.T, be Backend, name string) (*Engine, *kvAdapter, *store.Store) {
	t.Helper()
	st, dir := openSyncTestStore(t)
	cfg, _ := st.GetSyncSettings()
	cfg.DeviceName = name
	cfg.Endpoint = "https://mock.r2.example"
	cfg.Bucket = "priv"
	cfg.AccessKey = "ak"
	cfg.SecretKey = "sk"
	cfg.Passphrase = "secret-pass-123"
	cfg.Modules = map[string]bool{"notes": true}
	_, _ = st.SaveSyncSettings(cfg)

	eng := New(st.SyncTables, st, dir)
	eng.BackendOverride = be
	eng.KDFMinIters = 1000
	kv := newKVAdapter("notes")
	eng.Register(kv)
	return eng, kv, st
}

func TestSeqMonotonicAfterGC(t *testing.T) {
	ctx := context.Background()
	be := NewMemoryBackend()
	engA, kvA, _ := setupTestKVEngine(t, be, "Mac-A")
	engB, kvB, _ := setupTestKVEngine(t, be, "Mac-B")

	// 1. A pushes seq 1 (also writes initial snapshot covering seq 1) -> B pulls seq 1.
	kvA.Set("k1", "v1")
	if _, err := engA.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := engB.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if v, _ := kvB.Get("k1"); v != "v1" {
		t.Fatalf("expected v1 on B, got %q", v)
	}

	// 2. Aggressive GC deletes ALL covered logs (including A's 00000001.enc!).
	cfgA, _ := engA.settings.GetSyncSettings()
	key, _, _, err := engA.loadOrVerifyKey(ctx, be, cfgA, false)
	if err != nil {
		t.Fatal(err)
	}
	gcRep, err := RunGC(ctx, be, key, cfgA, time.Now().UTC().Add(30*24*time.Hour), true)
	if err != nil {
		t.Fatal(err)
	}
	if gcRep.DeletedLogs == 0 {
		t.Fatalf("expected GC to delete covered logs, got %+v", gcRep)
	}

	// 3. A pushes a new change: nextSeq MUST be 2 (monotonic from self cursor), NOT 1!
	kvA.Set("k2", "v2-after-gc")
	if _, err := engA.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	// B MUST pull k2 (previously B skipped seq 1 because cursor.LastSeq == 1!).
	if _, err := engB.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if v, _ := kvB.Get("k2"); v != "v2-after-gc" {
		t.Fatalf("B missed post-GC update (seq reset bug!): got %q", v)
	}
}

func TestLogGapRecoveryFromSnapshot(t *testing.T) {
	ctx := context.Background()
	be := NewMemoryBackend()
	engA, kvA, _ := setupTestKVEngine(t, be, "Mac-A")
	engC, kvC, _ := setupTestKVEngine(t, be, "Mac-C")

	// 1. Initial sync: A creates k1, C syncs (C cursor for A = 1).
	kvA.Set("k1", "v1")
	if _, err := engA.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := engC.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// 2. C goes offline. A pushes seq 2 (k2) and seq 3 (k3), then writes a fresh snapshot covering seq 3.
	kvA.Set("k2", "v2-in-gap")
	if _, err := engA.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	kvA.Set("k3", "v3-in-gap")
	if _, err := engA.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	cfgA, _ := engA.settings.GetSyncSettings()
	key, _, _, _ := engA.loadOrVerifyKey(ctx, be, cfgA, false)
	if _, err := engA.writeModuleSnapshot(ctx, be, key, cfgA, kvA); err != nil {
		t.Fatal(err)
	}
	// Aggressive GC removes seq 1, 2, 3 (all covered by snapshot).
	if _, err := RunGC(ctx, be, key, cfgA, time.Now().UTC().Add(30*24*time.Hour), true); err != nil {
		t.Fatal(err)
	}
	// A pushes seq 4 (k4). Now cloud only has snapshot(1..3) + log seq 4!
	kvA.Set("k4", "v4-after-gap")
	if _, err := engA.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// 3. Offline C comes back online (cursor for A is still 1, min available log is 4 -> Log Gap!).
	// C must recover k2, k3 from snapshot AND k4 from log!
	if _, err := engC.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"k1": "v1", "k2": "v2-in-gap", "k3": "v3-in-gap", "k4": "v4-after-gap"} {
		if got, _ := kvC.Get(k); got != want {
			t.Fatalf("log gap recovery failed for %s: want %q, got %q", k, want, got)
		}
	}
}
