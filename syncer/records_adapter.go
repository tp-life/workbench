package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/store"
)

// RecordsModule is the sync module ID of the kernel's structured record store (module_records).
const RecordsModule = "module_data"

// RecordsAdapter syncs the kernel's Tier 2 structured collections (module_records):
//
//   - EntityType "record", EntityID store.ModuleRecordSyncID(module, collection, id) — the same key
//     store.UpsertModuleRecord / DeleteModuleRecord pass to RecordSyncChange.
//   - Merge: top-level body fields carry their own HLCs (field_hlcs, "del:<key>" for removals), so
//     offline edits to different fields of one record merge without a conflict.
//   - Secrets travel only with ExportOpts.IncludeCredentials; otherwise the payload says
//     redacted_secrets and the receiver keeps its own.
//   - Local-only records (local_only = 1) never leave the device.
type RecordsAdapter struct {
	st *store.Store
}

// NewRecordsAdapter returns the module_records adapter over st.
func NewRecordsAdapter(st *store.Store) *RecordsAdapter { return &RecordsAdapter{st: st} }

func (a *RecordsAdapter) Module() string { return RecordsModule }

// SyncMeta describes the module to the settings UI (an app may override it with SetModuleMeta).
func (a *RecordsAdapter) SyncMeta() ModuleMeta {
	return ModuleMeta{ID: RecordsModule, Title: "结构化模块数据", DefaultEnabled: true, Order: 1000}
}

type recordPayload struct {
	ModuleID        string            `json:"module_id"`
	Collection      string            `json:"collection"`
	ID              string            `json:"id"`
	Body            map[string]any    `json:"body"`
	Secrets         map[string]string `json:"secrets,omitempty"`
	RedactedSecrets bool              `json:"redacted_secrets,omitempty"`
	IdxStr1         string            `json:"idx_str_1,omitempty"`
	IdxStr2         string            `json:"idx_str_2,omitempty"`
	IdxNum1         float64           `json:"idx_num_1,omitempty"`
	SearchText      string            `json:"search_text,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
}

func (a *RecordsAdapter) export(r store.ModuleRecord, includeCreds bool) ChangeRecord {
	body := r.Body
	if body == nil {
		body = map[string]any{}
	}
	pl := recordPayload{
		ModuleID:   r.ModuleID,
		Collection: r.Collection,
		ID:         r.RecordID,
		Body:       body,
		IdxStr1:    r.IdxStr1,
		IdxStr2:    r.IdxStr2,
		IdxNum1:    r.IdxNum1,
		SearchText: r.SearchText,
		CreatedAt:  r.CreatedAt.UTC().Truncate(time.Second),
	}
	if includeCreds {
		if len(r.Secrets) > 0 {
			pl.Secrets = r.Secrets
		}
	} else {
		// Always mark redacted when credentials are excluded so two devices with different local
		// secrets (or one with none) hash identically and never ping-pong.
		pl.RedactedSecrets = true
	}
	raw, h := MarshalAndHash(pl)
	var fh map[string]string
	if len(r.FieldHLCs) > 0 {
		fh = make(map[string]string, len(r.FieldHLCs))
		for k, v := range r.FieldHLCs {
			fh[k] = v
		}
	}
	return ChangeRecord{
		EntityType: "record",
		EntityID:   store.ModuleRecordSyncID(r.ModuleID, r.Collection, r.RecordID),
		Hash:       h,
		Payload:    raw,
		FieldHLCs:  fh,
	}
}

func (a *RecordsAdapter) ExportAll(_ context.Context, opts ExportOpts) ([]ChangeRecord, error) {
	list, err := a.st.ListSyncedModuleRecords()
	if err != nil {
		return nil, err
	}
	out := make([]ChangeRecord, 0, len(list))
	for _, r := range list {
		out = append(out, a.export(r, opts.IncludeCredentials))
	}
	return out, nil
}

func (a *RecordsAdapter) ExportEntity(_ context.Context, entityType, entityID string, opts ExportOpts) (*ChangeRecord, error) {
	if entityType != "record" {
		return nil, nil
	}
	r, err := a.st.FindModuleRecordBySyncID(entityID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cr := a.export(*r, opts.IncludeCredentials)
	return &cr, nil
}

func decodeRecordPayload(rec ChangeRecord) (recordPayload, bool) {
	var p recordPayload
	if json.Unmarshal(rec.Payload, &p) != nil || p.ModuleID == "" || p.Collection == "" || p.ID == "" {
		return p, false
	}
	return p, store.ModuleRecordSyncID(p.ModuleID, p.Collection, p.ID) == rec.EntityID
}

func (p recordPayload) storeRecord(fieldHLCs map[string]string) store.ModuleRecord {
	return store.ModuleRecord{
		ModuleID:     p.ModuleID,
		Collection:   p.Collection,
		RecordID:     p.ID,
		Body:         p.Body,
		Secrets:      p.Secrets,
		ClearSecrets: !p.RedactedSecrets && len(p.Secrets) == 0,
		FieldHLCs:    fieldHLCs,
		IdxStr1:      p.IdxStr1,
		IdxStr2:      p.IdxStr2,
		IdxNum1:      p.IdxNum1,
		SearchText:   p.SearchText,
		CreatedAt:    p.CreatedAt,
	}
}

func (a *RecordsAdapter) ApplyRemote(_ context.Context, rec ChangeRecord, base *store.SyncState, opts ApplyOpts) (ApplyResult, error) {
	if rec.EntityType != "record" {
		return ApplyResult{}, nil
	}
	var pl recordPayload
	if !rec.Deleted {
		var ok bool
		if pl, ok = decodeRecordPayload(rec); !ok {
			return ApplyResult{}, nil
		}
	}
	local, err := a.st.FindModuleRecordBySyncID(rec.EntityID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return ApplyResult{}, err
	}

	if rec.Deleted || local == nil {
		// Presence decisions (delete vs edit, re-create after a local delete) follow the standard
		// three-way LWW with edit-wins-over-delete.
		return ApplyStandardLWW(LWWEntitySpec{
			Module:     RecordsModule,
			EntityType: "record",
			Rec:        rec,
			Base:       base,
			Opts:       opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				if local == nil {
					return false, "", nil, "", nil
				}
				cr := a.export(*local, opts.IncludeCredentials)
				return true, cr.Hash, cr.Payload, local.ModuleID + "/" + local.Collection + "/" + local.RecordID, nil
			},
			RemoteLabel: func() string { return pl.ModuleID + "/" + pl.Collection + "/" + pl.ID },
			ApplyRemote: func() (bool, error) {
				return true, a.st.SyncApplyModuleRecord(pl.storeRecord(rec.FieldHLCs), opts.IncludeCredentials && !pl.RedactedSecrets)
			},
			DeleteLocal: func() error {
				return a.st.SyncDeleteModuleRecord(local.ModuleID, local.Collection, local.RecordID)
			},
		})
	}

	before := a.export(*local, opts.IncludeCredentials)
	if before.Hash == rec.Hash {
		return ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NewFieldHLCs: before.FieldHLCs}, nil
	}
	// Both sides hold the record: merge field by field (newer field HLC wins).
	if err := a.st.SyncApplyModuleRecord(pl.storeRecord(rec.FieldHLCs), opts.IncludeCredentials && !pl.RedactedSecrets); err != nil {
		return ApplyResult{}, err
	}
	merged, err := a.st.GetModuleRecord(pl.ModuleID, pl.Collection, pl.ID)
	if err != nil {
		return ApplyResult{}, err
	}
	after := a.export(*merged, opts.IncludeCredentials)
	return ApplyResult{
		Applied:      true,
		NeedsPush:    after.Hash != rec.Hash,
		NewHash:      rec.Hash,
		NewHLC:       rec.HLC,
		NewFieldHLCs: after.FieldHLCs,
		NotifyChange: after.Hash != before.Hash,
	}, nil
}

// ApplyConflictPayload applies the side the user picked in the Conflict Center as a local change.
func (a *RecordsAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts ApplyOpts) error {
	if entityType != "record" {
		return nil
	}
	if deleted {
		if cur, err := a.st.FindModuleRecordBySyncID(entityID); err == nil {
			_ = a.st.SyncDeleteModuleRecord(cur.ModuleID, cur.Collection, cur.RecordID)
		}
		return a.st.RecordSyncChange(RecordsModule, "record", entityID, true)
	}
	p, ok := decodeRecordPayload(ChangeRecord{EntityID: entityID, Payload: payload})
	if !ok {
		return errors.New("invalid module record payload")
	}
	if err := a.replace(p, nil, opts); err != nil {
		return err
	}
	return a.st.RecordSyncChange(RecordsModule, "record", entityID, false)
}

func (a *RecordsAdapter) replace(p recordPayload, fieldHLCs map[string]string, opts ApplyOpts) error {
	if err := a.st.SyncDeleteModuleRecord(p.ModuleID, p.Collection, p.ID); err != nil {
		return err
	}
	return a.st.SyncApplyModuleRecord(p.storeRecord(fieldHLCs), opts.IncludeCredentials && !p.RedactedSecrets)
}

// RestoreSnapshot rolls synced records back to the snapshot: listed records are rewritten as they
// were, synced records created afterwards are removed (local-only records are untouched).
func (a *RecordsAdapter) RestoreSnapshot(_ context.Context, records []ChangeRecord, opts ApplyOpts) (RestoreResult, error) {
	var res RestoreResult
	keep := map[string]bool{}
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "record" {
			continue
		}
		p, ok := decodeRecordPayload(rec)
		if !ok {
			res.Skipped++
			continue
		}
		if err := a.replace(p, rec.FieldHLCs, opts); err != nil {
			res.Warnings = append(res.Warnings, "恢复结构化记录 "+p.ModuleID+"/"+p.Collection+"/"+p.ID+" 失败："+err.Error())
			continue
		}
		keep[rec.EntityID] = true
		res.Restored++
	}
	existing, err := a.st.ListSyncedModuleRecords()
	if err != nil {
		return res, err
	}
	for _, r := range existing {
		if !keep[store.ModuleRecordSyncID(r.ModuleID, r.Collection, r.RecordID)] {
			_ = a.st.SyncDeleteModuleRecord(r.ModuleID, r.Collection, r.RecordID)
		}
	}
	return res, nil
}
