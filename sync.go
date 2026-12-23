package workbench

import (
	"encoding/json"
	"github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/core"
	"github.com/tp-life/workbench/extensions/connectors"
	"github.com/tp-life/workbench/extensions/plugins"
	"sort"

	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// newSyncEngine builds the sync engine over the kernel store once every module is registered: the
// first GetSyncSettings persists the default module selection, so it must see all adapters.
func (a *App) newSyncEngine() *syncer.Engine {
	adapters := append([]syncer.Adapter{syncer.NewRecordsAdapter(a.store), a.Preferences()}, a.syncAdapters...)
	if a.ext != nil {
		adapters = append(adapters, a.ext.SyncAdapters()...)
	}
	meta := map[string]syncer.ModuleMeta{}
	for i, ad := range adapters {
		m := syncer.ModuleMeta{ID: ad.Module(), Title: ad.Module(), Order: i}
		if d, ok := ad.(syncer.Describer); ok {
			dm := d.SyncMeta()
			dm.ID = ad.Module()
			if dm.Title == "" {
				dm.Title = ad.Module()
			}
			if dm.Order == 0 {
				dm.Order = i
			}
			m = dm
		}
		meta[m.ID] = m
	}
	for _, sm := range a.SyncModules() {
		if sm.Meta != nil {
			m := *sm.Meta
			if m.Title == "" {
				m.Title = m.ID
			}
			if m.Order == 0 {
				m.Order = meta[m.ID].Order
			}
			meta[m.ID] = m
		}
	}
	for _, m := range a.opts.syncMeta {
		meta[m.ID] = m
	}

	prefix := a.brand.SyncPrefix
	a.store.SetSyncDefaults(func() store.SyncSettings {
		d := store.DefaultSyncSettings()
		if prefix != "" {
			d.Prefix = prefix
		}
		for id, m := range meta {
			if m.DefaultEnabled {
				d.Modules[id] = true
			}
		}
		return d
	})

	eng := syncer.New(a.store.SyncTables, a.store, a.brand.DataDir)
	ids := make([]string, 0, len(meta))
	for id := range meta {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		eng.SetModuleMeta(meta[id])
	}
	for _, ad := range adapters {
		eng.Register(ad)
	}
	eng.Notify = a.publishSyncNotice
	if a.opts.syncSetup != nil {
		a.opts.syncSetup(eng)
	}
	return eng
}

// Kernel preference spec orders (hosts interleave their own specs by Order).
const (
	PrefOrderAI             = 40
	PrefOrderLayout         = 70
	PrefOrderSidebar        = 80
	PrefOrderModuleSettings = 130
)

// Preferences returns the "preferences" sync adapter. It carries the kernel's own items — AI
// settings, the home layout, the module rail order and module settings — and hosts Register more PrefEntitySpecs on it
// before Run (a spec with the same ID replaces the kernel's).
func (a *App) Preferences() *syncer.PreferencesAdapter {
	if a.prefs == nil {
		a.prefs = syncer.NewPreferencesAdapter(func(mod, et, id string, del bool) { _ = a.store.RecordSyncChange(mod, et, id, del) },
			syncer.KernelLayoutPrefSpec(a.store, PrefOrderLayout),
			syncer.KernelSidebarPrefSpec(a.store, PrefOrderSidebar),
			core.ModuleSettingsPrefSpec(a.store, PrefOrderModuleSettings),
		)
		if a.ai != nil {
			k := ai.NewKernelSettings(a.store)
			a.prefs.Register(AIPrefSpec(PrefOrderAI,
				func() bool { _, ok, _ := a.store.GetSealedSetting(ai.SettingsKey); return ok },
				k.GetAISettings,
				func(in ai.Settings, includeSecrets bool) error {
					cur, _ := k.GetAISettings()
					return k.SyncSaveAISettings(ai.PrepareSync(cur, in, includeSecrets))
				}))
		}
	}
	return a.prefs
}

// publishSyncNotice turns engine notices into kernel events (activity feed + SSE refresh).
func (a *App) publishSyncNotice(n syncer.Notice) {
	if a.bus == nil {
		return
	}
	link := &events.Link{Module: "settings", Tab: "sync"}
	switch n.Kind {
	case syncer.NoticeStatus:
		a.bus.Publish(events.Event{Type: events.TypeSyncStatus, Source: "sync", Severity: n.Severity,
			Summary: n.Summary, Detail: n.Detail, Link: link})
	case syncer.NoticeConflict:
		a.bus.Publish(events.Event{Type: events.TypeSyncConflict, Source: "sync", Severity: events.SeverityWarn,
			Summary: n.Summary, Persist: true, Link: &events.Link{Module: "settings", Tab: "sync", Ref: "conflicts"}})
	case syncer.NoticePending:
		a.bus.Publish(events.Event{Type: events.TypeSyncPending, Source: "sync", Severity: events.SeverityInfo,
			Summary: "收到需要确认的远端同步变更", Payload: map[string]string{"module": n.Module, "event": n.Event},
			Link: &events.Link{Module: "settings", Tab: "sync", Ref: "pending:" + n.Module}})
	case syncer.NoticeModuleChanged:
		a.bus.Publish(events.Event{Type: events.TypeSyncModuleChanged, Source: "sync",
			Payload: map[string]string{"module": n.Module}})
		if n.Module == syncer.RecordsModule {
			a.bus.Publish(events.Event{Type: events.TypeModuleDataChanged, Source: "sync",
				Payload: map[string]string{"source": "sync"}})
		}
		switch n.Module {
		case plugins.SyncModule:
			// Plugin rows and KV may both have changed: the extension center reloads and running
			// plugins see ctx.storage.onChange({source: 'sync'}).
			a.bus.Publish(events.Event{Type: events.TypePluginsChanged, Source: "sync", Payload: events.PluginChange{Source: "sync"}})
			a.bus.Publish(events.Event{Type: events.TypePluginsKVChanged, Source: "sync", Payload: events.PluginChange{Source: "sync"}})
		case connectors.SyncModule:
			a.bus.Publish(events.Event{Type: events.TypeConnectorsChanged, Source: "sync", Payload: events.PluginChange{Source: "sync"}})
		}
		// Modules declare their own refresh events (syncer.MetaProvider).
		PublishSyncRefresh(a.bus, "sync", a.SyncRefreshEvents(n.Module))
		if n.Module == syncer.PreferencesModule {
			// Settings panes (AI, module settings) and the home layout reload on this.
			a.bus.Publish(events.Event{Type: "preferences.changed", Source: "sync",
				Payload: map[string]string{"source": "sync"}})
		}
	}
}

// AIPrefSpec is the "ai" preference spec (payload ai.SyncPayload). stored reports whether settings
// were ever saved; get returns them with keys; syncSave stores remote settings without emitting to
// outbox, keeping the device's own keys unless includeSecrets.
func AIPrefSpec(order int, stored func() bool, get func() (ai.Settings, error), syncSave func(in ai.Settings, includeSecrets bool) error) syncer.PrefEntitySpec {
	return syncer.PrefEntitySpec{
		ID: ai.SettingsKey, Label: "AI 模型配置", Order: order,
		Export: func(opts syncer.ExportOpts) (any, bool, error) {
			if !stored() {
				return nil, false, nil
			}
			c, err := get()
			if err != nil {
				return nil, false, err
			}
			return ai.ToSyncPayload(c, opts.IncludeCredentials), true, nil
		},
		Apply: func(raw json.RawMessage, opts syncer.ApplyOpts) (bool, error) {
			var p ai.SyncPayload
			if err := json.Unmarshal(raw, &p); err != nil {
				return false, err
			}
			err := syncSave(p.Settings(), opts.IncludeCredentials && p.HasSecrets)
			return err == nil, err
		},
	}
}
