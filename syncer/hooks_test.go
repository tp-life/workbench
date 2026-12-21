package syncer

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/store"
)

type describedKV struct {
	*kvAdapter
	meta ModuleMeta
}

func (d *describedKV) SyncMeta() ModuleMeta { return d.meta }

func TestModuleMetaOrderingPriorityAndDefaults(t *testing.T) {
	st, dir := openSyncTestStore(t)
	eng := New(st.SyncTables, st, dir)
	eng.Register(&describedKV{kvAdapter: newKVAdapter("b"), meta: ModuleMeta{Title: "B", Order: 2, DefaultEnabled: true}})
	eng.Register(&describedKV{kvAdapter: newKVAdapter("creds"), meta: ModuleMeta{Order: 3, Priority: -10}})
	eng.Register(newKVAdapter("a"))
	// Declared without an adapter (host catalog) and overriding an adapter's own metadata.
	eng.SetModuleMeta(ModuleMeta{ID: "declared", Title: "Declared", Order: 0})
	eng.SetModuleMeta(ModuleMeta{ID: "a", Title: "A", Order: 1})

	var ids []string
	for _, m := range eng.Modules() {
		ids = append(ids, m.ID)
	}
	if want := []string{"declared", "a", "b", "creds"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("Modules order = %v, want %v", ids, want)
	}
	if got := eng.ModuleMeta("creds").Title; got != "creds" {
		t.Fatalf("title fallback = %q", got)
	}
	if got := eng.ModuleMeta("b").Title; got != "B" {
		t.Fatalf("describer title = %q", got)
	}
	if got := eng.prioritize([]string{"a", "b", "creds", "declared"}); !reflect.DeepEqual(got, []string{"creds", "a", "b", "declared"}) {
		t.Fatalf("prioritize = %v", got)
	}
	if got := eng.DefaultModules(); !reflect.DeepEqual(got, map[string]bool{"b": true}) {
		t.Fatalf("DefaultModules = %v", got)
	}
}

// pendingKV stages every remote record for preview and records conflicts with a materialized copy.
type pendingKV struct {
	*kvAdapter
	mu        sync.Mutex
	modes     []string
	discarded []string
}

func (p *pendingKV) ApplyRemote(ctx context.Context, rec ChangeRecord, base *store.SyncState, opts ApplyOpts) (ApplyResult, error) {
	p.mu.Lock()
	p.modes = append(p.modes, opts.ApplyMode)
	p.mu.Unlock()
	return ApplyResult{PendingEvent: "demo.pending"}, nil
}

func (p *pendingKV) ApplyConflictPayload(context.Context, string, string, json.RawMessage, bool, ApplyOpts) error {
	return nil
}

func (p *pendingKV) DiscardConflictCopy(_ context.Context, copyID, _ string) error {
	p.mu.Lock()
	p.discarded = append(p.discarded, copyID)
	p.mu.Unlock()
	return nil
}

func TestNoticesApplyModeAndConflictCopyDiscard(t *testing.T) {
	be := NewMemoryBackend()
	ctx := context.Background()
	stA, dirA := openSyncTestStore(t)
	stB, dirB := openSyncTestStore(t)
	configure := func(st *store.Store, name string, applyMode string) {
		cfg, _ := st.GetSyncSettings()
		cfg.DeviceName = name
		cfg.Endpoint, cfg.Bucket, cfg.AccessKey, cfg.SecretKey = "https://mock.r2.example", "priv", "ak", "sk"
		cfg.Passphrase = "secret-pass-123"
		cfg.Modules = map[string]bool{"kv": true, "cfg": true}
		cfg.ApplyModes = map[string]string{"cfg": applyMode}
		if _, err := st.SaveSyncSettings(cfg); err != nil {
			t.Fatal(err)
		}
	}
	configure(stA, "A", "preview")
	configure(stB, "B", "auto")

	engA := New(stA.SyncTables, stA, dirA)
	engA.BackendOverride, engA.KDFMinIters = be, 1000
	kvA, cfgA := newKVAdapter("kv"), newKVAdapter("cfg")
	engA.Register(kvA)
	engA.Register(cfgA)
	kvA.Set("k", "v")
	cfgA.Set("c", "x")
	if _, err := engA.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	engB := New(stB.SyncTables, stB, dirB)
	engB.BackendOverride, engB.KDFMinIters = be, 1000
	kvB := newKVAdapter("kv")
	pend := &pendingKV{kvAdapter: newKVAdapter("cfg")}
	engB.Register(kvB)
	engB.Register(pend)
	var mu sync.Mutex
	var notices []Notice
	engB.Notify = func(n Notice) {
		mu.Lock()
		notices = append(notices, n)
		mu.Unlock()
	}
	if _, err := engB.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(pend.modes, []string{"auto"}) {
		t.Fatalf("ApplyMode passed to adapter = %v", pend.modes)
	}
	kinds := map[NoticeKind][]string{}
	mu.Lock()
	for _, n := range notices {
		kinds[n.Kind] = append(kinds[n.Kind], n.Module+"|"+n.Event+"|"+n.Severity)
	}
	mu.Unlock()
	if !reflect.DeepEqual(kinds[NoticePending], []string{"cfg|demo.pending|info"}) ||
		!reflect.DeepEqual(kinds[NoticeStatus], []string{"|" + "|ok"}) {
		t.Fatalf("notices = %v", kinds)
	}
	// kvAdapter reports Applied without NotifyChange, so no module_changed notice is due.
	if len(kinds[NoticeModuleChanged]) != 0 {
		t.Fatalf("unexpected module_changed: %v", kinds[NoticeModuleChanged])
	}

	if err := stB.AddSyncConflict(store.SyncConflict{ID: "c1", Module: "cfg", EntityType: "kv", EntityID: "c", CopyID: "c-copy", LocalPayload: `{"v":"x"}`}); err != nil {
		t.Fatal(err)
	}
	if _, err := engB.ResolveConflict(ctx, "c1", "keep_local", true); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(pend.discarded, []string{"c-copy"}) {
		t.Fatalf("discarded = %v", pend.discarded)
	}
	mu.Lock()
	last := notices[len(notices)-1]
	mu.Unlock()
	if last.Kind != NoticeModuleChanged || last.Module != "cfg" {
		t.Fatalf("resolve must report module_changed, got %+v", last)
	}
}
