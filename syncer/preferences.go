package syncer

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/tp-life/workbench/store"
)

// PreferencesModule is the sync module carrying portable user preferences.
const PreferencesModule = "preferences"

// PrefEntity is one exported entity of a collection-shaped preference spec (e.g. managed SSH keys).
type PrefEntity struct {
	ID      string
	Label   string
	Payload any
}

// PrefEntitySpec registers one preference item, or one collection of preference entities, with the
// PreferencesAdapter. Exactly one shape is used:
//
//   - Singleton (ID set): Export returns the payload (ok=false when nothing is configured and nothing
//     should be exported); Apply stores a remote payload without emitting to sync_outbox.
//   - Collection (ID empty): List returns every entity; Upsert / Delete apply one remote entity
//     without emitting to sync_outbox.
//
// Payloads are exported as json.Marshal(payload) and hashed with CanonicalHash(payload), so a spec
// ported from a hand-written adapter keeps its wire bytes. Credentials must be omitted from the
// payload unless ExportOpts.IncludeCredentials, and Apply / Upsert must keep the device's own
// secrets when ApplyOpts.IncludeCredentials is off.
type PrefEntitySpec struct {
	// EntityType defaults to "pref".
	EntityType string
	// Order sorts specs for export and restore (lower first): entities referenced by others (keys
	// before accounts) must restore first. Specs with equal Order keep registration order.
	Order int
	// ID is the entity ID of a singleton spec.
	ID string
	// Label names the item in conflicts and logs (singletons; collections label per entity).
	Label string

	Export func(opts ExportOpts) (payload any, ok bool, err error)
	Apply  func(raw json.RawMessage, opts ApplyOpts) (applied bool, err error)

	List   func(opts ExportOpts) ([]PrefEntity, error)
	Upsert func(id string, raw json.RawMessage, opts ApplyOpts) error
	Delete func(id string) error
	// RemoteLabel names a remote collection entity in conflicts (optional).
	RemoteLabel func(raw json.RawMessage) string
}

func (sp PrefEntitySpec) entityType() string {
	if sp.EntityType == "" {
		return "pref"
	}
	return sp.EntityType
}

func (sp PrefEntitySpec) collection() bool { return sp.ID == "" }

// ChangeRecorder queues local changes for sync (the store's RecordSyncChange).
type ChangeRecorder func(module, entityType, entityID string, deleted bool)

// PreferencesAdapter syncs registered preference specs as the "preferences" module.
type PreferencesAdapter struct {
	// Record queues the re-emit after a conflict-center resolution (required for
	// ApplyConflictPayload).
	Record ChangeRecorder
	specs  []PrefEntitySpec
}

// NewPreferencesAdapter returns an adapter over specs (more may be added with Register).
func NewPreferencesAdapter(record ChangeRecorder, specs ...PrefEntitySpec) *PreferencesAdapter {
	a := &PreferencesAdapter{Record: record}
	a.Register(specs...)
	return a
}

// Register adds specs; a singleton with an already registered (EntityType, ID) replaces it.
func (a *PreferencesAdapter) Register(specs ...PrefEntitySpec) {
	for _, sp := range specs {
		replaced := false
		for i, cur := range a.specs {
			if !sp.collection() && cur.ID == sp.ID && cur.entityType() == sp.entityType() {
				a.specs[i], replaced = sp, true
			}
		}
		if !replaced {
			a.specs = append(a.specs, sp)
		}
	}
	sort.SliceStable(a.specs, func(i, j int) bool { return a.specs[i].Order < a.specs[j].Order })
}

// Specs returns the registered specs in export order.
func (a *PreferencesAdapter) Specs() []PrefEntitySpec {
	return append([]PrefEntitySpec(nil), a.specs...)
}

func (a *PreferencesAdapter) Module() string { return PreferencesModule }

// SyncMeta implements Describer: preferences are on by default and run early (other modules may
// reference credentials it carries).
func (a *PreferencesAdapter) SyncMeta() ModuleMeta {
	return ModuleMeta{ID: PreferencesModule, Title: "偏好设置", DefaultEnabled: true, Priority: -10}
}

func record(entityType, id string, payload any) ChangeRecord {
	raw, _ := json.Marshal(payload)
	h, _ := CanonicalHash(payload)
	return ChangeRecord{EntityType: entityType, EntityID: id, Hash: h, Payload: raw}
}

func (a *PreferencesAdapter) ExportAll(_ context.Context, opts ExportOpts) ([]ChangeRecord, error) {
	var out []ChangeRecord
	for _, sp := range a.specs {
		if sp.collection() {
			if sp.List == nil {
				continue
			}
			items, err := sp.List(opts)
			if err != nil {
				return nil, err
			}
			for _, it := range items {
				out = append(out, record(sp.entityType(), it.ID, it.Payload))
			}
			continue
		}
		if sp.Export == nil {
			continue
		}
		p, ok, err := sp.Export(opts)
		if err != nil || !ok {
			continue // an unreadable item is skipped, as hand-written adapters did
		}
		out = append(out, record(sp.entityType(), sp.ID, p))
	}
	return out, nil
}

func (a *PreferencesAdapter) ExportEntity(ctx context.Context, entityType, entityID string, opts ExportOpts) (*ChangeRecord, error) {
	all, err := a.ExportAll(ctx, opts)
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

func (a *PreferencesAdapter) singleton(entityType, id string) *PrefEntitySpec {
	for i := range a.specs {
		if !a.specs[i].collection() && a.specs[i].entityType() == entityType && a.specs[i].ID == id {
			return &a.specs[i]
		}
	}
	return nil
}

func (a *PreferencesAdapter) collectionSpec(entityType string) *PrefEntitySpec {
	for i := range a.specs {
		if a.specs[i].collection() && a.specs[i].entityType() == entityType {
			return &a.specs[i]
		}
	}
	return nil
}

func (a *PreferencesAdapter) singletonType(entityType string) bool {
	for i := range a.specs {
		if !a.specs[i].collection() && a.specs[i].entityType() == entityType {
			return true
		}
	}
	return false
}

func (a *PreferencesAdapter) applySingleton(sp *PrefEntitySpec, raw json.RawMessage, opts ApplyOpts) (bool, error) {
	if sp == nil || sp.Apply == nil {
		return false, nil
	}
	return sp.Apply(raw, opts)
}

func (a *PreferencesAdapter) ApplyRemote(ctx context.Context, rec ChangeRecord, base *store.SyncState, opts ApplyOpts) (ApplyResult, error) {
	if cs := a.collectionSpec(rec.EntityType); cs != nil {
		return ApplyStandardLWW(LWWEntitySpec{
			Module: PreferencesModule, EntityType: rec.EntityType, Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				items, err := cs.List(ExportOpts{IncludeCredentials: opts.IncludeCredentials})
				if err != nil {
					return false, "", nil, "", err
				}
				for _, it := range items {
					if it.ID == rec.EntityID {
						raw, h := MarshalAndHash(it.Payload)
						return true, h, raw, it.Label, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string {
				if cs.RemoteLabel != nil && !rec.Deleted {
					return cs.RemoteLabel(rec.Payload)
				}
				return rec.EntityID
			},
			ApplyRemote: func() (bool, error) {
				err := cs.Upsert(rec.EntityID, rec.Payload, opts)
				return err == nil, err
			},
			DeleteLocal: func() error { return cs.Delete(rec.EntityID) },
		})
	}
	if !a.singletonType(rec.EntityType) || rec.Deleted {
		return ApplyResult{Applied: false}, nil
	}
	// An ID this build does not know (a newer device's preference) still goes through LWW so its
	// sync state is tracked; applying it is a no-op.
	sp := a.singleton(rec.EntityType, rec.EntityID)
	lbl := rec.EntityID
	if sp != nil && sp.Label != "" {
		lbl = sp.Label
	}
	return ApplyStandardLWW(LWWEntitySpec{
		Module: PreferencesModule, EntityType: rec.EntityType, Rec: rec, Base: base, Opts: opts,
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			cur, err := a.ExportEntity(ctx, rec.EntityType, rec.EntityID, ExportOpts{IncludeCredentials: opts.IncludeCredentials})
			if err != nil {
				return false, "", nil, lbl, err
			}
			if cur == nil {
				return false, "", nil, lbl, nil
			}
			return true, cur.Hash, cur.Payload, lbl, nil
		},
		RemoteLabel: func() string { return lbl },
		ApplyRemote: func() (bool, error) { return a.applySingleton(sp, rec.Payload, opts) },
	})
}

// ApplyConflictPayload applies the version chosen in the conflict center and re-emits it.
func (a *PreferencesAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts ApplyOpts) error {
	emit := func(del bool) {
		if a.Record != nil {
			a.Record(PreferencesModule, entityType, entityID, del)
		}
	}
	if cs := a.collectionSpec(entityType); cs != nil {
		if deleted {
			if err := cs.Delete(entityID); err != nil {
				return err
			}
			emit(true)
			return nil
		}
		if err := cs.Upsert(entityID, payload, opts); err != nil {
			return err
		}
		emit(false)
		return nil
	}
	if deleted {
		return nil
	}
	ok, err := a.applySingleton(a.singleton(entityType, entityID), payload, opts)
	if err != nil {
		return err
	}
	if ok {
		emit(false)
	}
	return nil
}

// RestoreSnapshot applies records spec by spec in Order (referenced entities first).
func (a *PreferencesAdapter) RestoreSnapshot(_ context.Context, records []ChangeRecord, opts ApplyOpts) (RestoreResult, error) {
	var res RestoreResult
	for i := range a.specs {
		sp := &a.specs[i]
		for _, rec := range records {
			if rec.Deleted || rec.EntityType != sp.entityType() {
				continue
			}
			if sp.collection() {
				if err := sp.Upsert(rec.EntityID, rec.Payload, opts); err == nil {
					res.Restored++
				} else {
					res.Skipped++
				}
				continue
			}
			if rec.EntityID != sp.ID {
				continue
			}
			ok, err := a.applySingleton(sp, rec.Payload, opts)
			if err == nil && ok {
				res.Restored++
			} else {
				res.Skipped++
			}
		}
	}
	// Records of unregistered IDs of a singleton entity type count as skipped; unknown entity types
	// are ignored.
	for _, rec := range records {
		if !rec.Deleted && a.singletonType(rec.EntityType) && a.singleton(rec.EntityType, rec.EntityID) == nil {
			res.Skipped++
		}
	}
	return res, nil
}
