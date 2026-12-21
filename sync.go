package workbench

import (
	"sort"

	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/syncer"
)

// newSyncEngine builds the sync engine over the kernel store once every module is registered: the
// first GetSyncSettings persists the default module selection, so it must see all adapters.
func (a *App) newSyncEngine() *syncer.Engine {
	adapters := append([]syncer.Adapter{syncer.NewRecordsAdapter(a.store)}, a.syncAdapters...)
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
	}
}
