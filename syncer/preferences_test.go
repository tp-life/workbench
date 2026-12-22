package syncer_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"testing"

	workbench "github.com/tp-life/workbench"
	"github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/core"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// vault is a toy collection preference (like managed SSH keys) referenced by a singleton.
type vault struct{ items map[string]vaultItem }

type vaultItem struct {
	Name   string `json:"name"`
	Secret string `json:"secret,omitempty"`
}

type prefDevice struct {
	st    *store.Store
	eng   *syncer.Engine
	ai    *ai.KernelSettings
	vault *vault
	prefs *syncer.PreferencesAdapter
}

func openPrefDevice(t *testing.T, name string, be syncer.Backend, includeCreds bool) *prefDevice {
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
	d := &prefDevice{st: st, ai: ai.NewKernelSettings(st), vault: &vault{items: map[string]vaultItem{}}}
	d.prefs = syncer.NewPreferencesAdapter(func(mod, et, id string, del bool) { _ = st.RecordSyncChange(mod, et, id, del) },
		syncer.KernelLayoutPrefSpec(st, 70),
		core.ModuleSettingsPrefSpec(st, 130),
		workbench.AIPrefSpec(40,
			func() bool { _, ok, _ := st.GetSealedSetting(ai.SettingsKey); return ok },
			d.ai.GetAISettings,
			func(in ai.Settings, inc bool) error {
				cur, _ := d.ai.GetAISettings()
				return d.ai.SyncSaveAISettings(ai.PrepareSync(cur, in, inc))
			}),
		syncer.PrefEntitySpec{
			EntityType: "vault_item", Order: 10,
			List: func(opts syncer.ExportOpts) ([]syncer.PrefEntity, error) {
				var out []syncer.PrefEntity
				for id, it := range d.vault.items {
					p := vaultItem{Name: it.Name}
					if opts.IncludeCredentials {
						p.Secret = it.Secret
					}
					out = append(out, syncer.PrefEntity{ID: id, Label: it.Name, Payload: p})
				}
				sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
				return out, nil
			},
			Upsert: func(id string, raw json.RawMessage, opts syncer.ApplyOpts) error {
				var p vaultItem
				if err := json.Unmarshal(raw, &p); err != nil {
					return err
				}
				if !opts.IncludeCredentials {
					p.Secret = d.vault.items[id].Secret
				}
				d.vault.items[id] = p
				return nil
			},
			Delete: func(id string) error { delete(d.vault.items, id); return nil },
		},
	)
	eng := syncer.New(st.SyncTables, st, dir)
	eng.BackendOverride = be
	eng.KDFMinIters = 1000
	eng.Register(d.prefs)
	t.Cleanup(func() { _ = eng.Close() })
	d.eng = eng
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
	cfg.Passphrase = "prefs-test-pass"
	cfg.SyncCredentials = includeCreds
	cfg.Modules = map[string]bool{syncer.PreferencesModule: true}
	if _, err := st.SaveSyncSettings(cfg); err != nil {
		t.Fatal(err)
	}
	return d
}

func (d *prefDevice) sync(t *testing.T) syncer.ModuleRun {
	t.Helper()
	rep, err := d.eng.RunSync(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return rep.Modules[syncer.PreferencesModule]
}

func TestPreferencesAdapterTwoDeviceKernelItems(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a := openPrefDevice(t, "DevA", be, false)
	b := openPrefDevice(t, "DevB", be, false)

	// Nothing configured: nothing exported.
	if recs, _ := a.prefs.ExportAll(context.Background(), syncer.ExportOpts{}); len(recs) != 0 {
		t.Fatalf("fresh device exports %d records", len(recs))
	}

	if _, err := a.ai.SaveAISettings(ai.Settings{Provider: "openai", BaseURL: "https://llm.example/v1", Model: "m1", APIKey: "sk-A"}, false); err != nil {
		t.Fatal(err)
	}
	if err := a.st.SaveWorkbenchLayout(store.WorkbenchLayout{Order: []string{"x", "y"}, Spans: map[string]int{"x": 6}}); err != nil {
		t.Fatal(err)
	}
	if err := a.st.SyncPutSetting(core.ModuleSettingsKey, `{"things":{"interval":5}}`); err != nil {
		t.Fatal(err)
	}
	if err := a.st.SyncPutSealedSetting("module_settings_secrets", `{"things":{"token":"tok-A"}}`); err != nil {
		t.Fatal(err)
	}
	_ = a.st.RecordSyncChange(syncer.PreferencesModule, "pref", core.ModuleSettingsEntity, false)
	a.vault.items["k1"] = vaultItem{Name: "key one", Secret: "pem-A"}
	_ = a.st.RecordSyncChange(syncer.PreferencesModule, "vault_item", "k1", false)

	// Export order follows spec Order: collection (10) → ai (40) → layout (70) → module settings (130).
	recs, _ := a.prefs.ExportAll(context.Background(), syncer.ExportOpts{})
	var got []string
	for _, r := range recs {
		got = append(got, r.EntityType+"/"+r.EntityID)
	}
	want := []string{"vault_item/k1", "pref/ai", "pref/workbench_layout", "pref/module_settings"}
	if len(got) != len(want) {
		t.Fatalf("export order %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("export order %v, want %v", got, want)
		}
	}

	if rep := a.sync(t); rep.Pushed != 4 {
		t.Fatalf("A pushed %+v", rep)
	}
	b.vault.items["k1"] = vaultItem{Name: "old", Secret: "pem-B"}
	b.sync(t)

	cfg, _ := b.ai.GetAISettings()
	if cfg.Model != "m1" || cfg.BaseURL != "https://llm.example/v1" || cfg.APIKey != "" {
		t.Fatalf("B ai without credentials: %+v", cfg)
	}
	if l, _ := b.st.GetWorkbenchLayout(); len(l.Order) != 2 || l.Spans["x"] != 6 {
		t.Fatalf("B layout: %+v", l)
	}
	if raw, _, _ := b.st.GetSetting(core.ModuleSettingsKey); raw != `{"things":{"interval":5}}` {
		t.Fatalf("B module settings: %s", raw)
	}
	if raw, ok, _ := b.st.GetSealedSetting("module_settings_secrets"); ok && raw != "" {
		t.Fatalf("module secrets synced without credentials: %s", raw)
	}
	if it := b.vault.items["k1"]; it.Name != "key one" || it.Secret != "pem-B" {
		t.Fatalf("B vault item (keeps local secret): %+v", it)
	}

	// Converged: a second round pushes nothing (no re-emit from SyncSave paths).
	if rep := b.sync(t); rep.Pushed != 0 {
		t.Fatalf("B second sync pushed %+v", rep)
	}
	if rep := a.sync(t); rep.Pushed != 0 {
		t.Fatalf("A second sync pushed %+v", rep)
	}

	// Deleting a collection entity propagates.
	delete(a.vault.items, "k1")
	_ = a.st.RecordSyncChange(syncer.PreferencesModule, "vault_item", "k1", true)
	a.sync(t)
	b.sync(t)
	if _, ok := b.vault.items["k1"]; ok {
		t.Fatal("vault delete not applied on B")
	}
}

func TestPreferencesAdapterCredentialsRestoreAndConflictPayload(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a := openPrefDevice(t, "DevA", be, true)
	b := openPrefDevice(t, "DevB", be, true)
	if _, err := a.ai.SaveAISettings(ai.Settings{Provider: "openai", BaseURL: "https://llm.example/v1", Model: "m1", APIKey: "sk-A"}, false); err != nil {
		t.Fatal(err)
	}
	if err := a.st.SyncPutSetting(core.ModuleSettingsKey, `{"things":{}}`); err != nil {
		t.Fatal(err)
	}
	if err := a.st.SyncPutSealedSetting("module_settings_secrets", `{"things":{"token":"tok-A"}}`); err != nil {
		t.Fatal(err)
	}
	_ = a.st.RecordSyncChange(syncer.PreferencesModule, "pref", core.ModuleSettingsEntity, false)
	a.sync(t)
	b.sync(t)
	if cfg, _ := b.ai.GetAISettings(); cfg.APIKey != "sk-A" {
		t.Fatalf("credentials on: key not synced: %+v", cfg)
	}
	if raw, _, _ := b.st.GetSealedSetting("module_settings_secrets"); raw != `{"things":{"token":"tok-A"}}` {
		t.Fatalf("credentials on: module secrets %q", raw)
	}

	// Snapshot round trip into a fresh device, collection first.
	recs, _ := a.prefs.ExportAll(context.Background(), syncer.ExportOpts{IncludeCredentials: true})
	recs = append(recs, syncer.ChangeRecord{EntityType: "pref", EntityID: "from_newer_build", Payload: json.RawMessage(`{}`)})
	c := openPrefDevice(t, "DevC", syncer.NewMemoryBackend(), true)
	res, err := c.prefs.RestoreSnapshot(context.Background(), recs, syncer.ApplyOpts{IncludeCredentials: true})
	if err != nil || res.Restored != 2 || res.Skipped != 1 {
		t.Fatalf("restore: %+v %v", res, err)
	}
	if cfg, _ := c.ai.GetAISettings(); cfg.APIKey != "sk-A" || cfg.Model != "m1" {
		t.Fatalf("restored ai: %+v", cfg)
	}

	// Conflict-center resolution applies the payload and re-emits it.
	n0, _ := c.st.SyncTables.PendingOutboxCount(syncer.PreferencesModule)
	payload, _ := json.Marshal(ai.ToSyncPayload(ai.Settings{Provider: "openai", BaseURL: "https://llm.example/v1", Model: "m2", Effort: "low"}, false))
	if err := c.prefs.ApplyConflictPayload(context.Background(), "pref", "ai", payload, false, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := c.ai.GetAISettings(); cfg.Model != "m2" || cfg.APIKey != "sk-A" {
		t.Fatalf("conflict payload: %+v", cfg)
	}
	if n1, _ := c.st.SyncTables.PendingOutboxCount(syncer.PreferencesModule); n1 != n0+1 {
		t.Fatalf("conflict resolution did not re-emit: %d → %d", n0, n1)
	}
}
