package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

/*
 * PluginsAdapter syncs frontend plugins:
 *
 *   entity "plugin" (ID = UUIDv5("plugin-meta", id)) — github/local plugin rows: package metadata,
 *     manifest, enabled flag and grants. Merged per field group (pkg / state / grants) so enabling a
 *     plugin on one device and upgrading it on another both survive.
 *   entity "kv" (ID = UUIDv5("plugin-kv", id, key)) — plugin_kv rows with local_only = 0, one
 *     entity per key (LWW per key). secret = 1 values travel only with sync_credentials on;
 *     otherwise a redacted marker is exported and never clears the receiver's sealed value.
 *
 * Excluded: dev plugins and dev_path, allow_local_network, installed_at, local_only KV,
 * plugin_schedule_items and the package files themselves (the receiver derives pending_download).
 */
type PluginsAdapter struct {
	st    *SQLStore
	state SyncStateReader
}

// SyncStateReader reads the engine's per-entity sync state (store.SyncTables implements it).
type SyncStateReader interface {
	GetSyncState(module, entityType, entityID string) (*wbstore.SyncState, error)
}

// NewSyncAdapter returns the "plugins" sync adapter over st; state reads the engine's sync state.
func NewSyncAdapter(st *SQLStore, state SyncStateReader) *PluginsAdapter {
	return &PluginsAdapter{st: st, state: state}
}

func (a *PluginsAdapter) Module() string { return SyncModule }

type pluginPkg struct {
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description"`
	Author      string          `json:"author"`
	Source      string          `json:"source"`
	Repo        string          `json:"repo"`
	Ref         string          `json:"ref"`
	ReleaseTag  string          `json:"release_tag"`
	Manifest    json.RawMessage `json:"manifest"`
}

type pluginState struct {
	Enabled bool `json:"enabled"`
}

type pluginGrants struct {
	Perms []string `json:"perms"`
	Hosts []string `json:"hosts"`
}

type pluginPayload struct {
	ID     string       `json:"id"`
	Pkg    pluginPkg    `json:"pkg"`
	State  pluginState  `json:"state"`
	Grants pluginGrants `json:"grants"`
}

type pluginKVPayload struct {
	PluginID string          `json:"plugin_id"`
	Key      string          `json:"key"`
	Value    json.RawMessage `json:"value,omitempty"`
	Secret   bool            `json:"secret,omitempty"`
	Redacted bool            `json:"redacted,omitempty"`
}

var pluginGroups = []string{"pkg", "state", "grants"}

func sortedCopy(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

func compactJSON(raw json.RawMessage) json.RawMessage {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return json.RawMessage(`{}`)
	}
	b, _ := json.Marshal(v)
	return b
}

func payloadOf(p Plugin) pluginPayload {
	return pluginPayload{
		ID: p.ID,
		Pkg: pluginPkg{
			Name: p.Name, Version: p.Version, Description: p.Description, Author: p.Author, Source: p.Source,
			Repo: p.Repo, Ref: p.Ref, ReleaseTag: p.ReleaseTag, Manifest: compactJSON(p.Manifest),
		},
		State:  pluginState{Enabled: p.Enabled},
		Grants: pluginGrants{Perms: sortedCopy(p.GrantedPerms), Hosts: sortedCopy(p.GrantedHosts)},
	}
}

func groupHashes(p pluginPayload) map[string]string {
	h1, _ := syncer.CanonicalHash(p.Pkg)
	h2, _ := syncer.CanonicalHash(p.State)
	h3, _ := syncer.CanonicalHash(p.Grants)
	return map[string]string{"pkg": h1, "state": h2, "grants": h3}
}

// pluginFieldHLCs carries, per group, the HLC of its last change ("" = changed in this push, i.e.
// the record HLC) and "h:<group>" = the group hash at that baseline (to detect local edits).
func (a *PluginsAdapter) pluginFieldHLCs(id string, p pluginPayload) map[string]string {
	cur := groupHashes(p)
	out := map[string]string{}
	prev, _ := a.state.GetSyncState(SyncModule, "plugin", id)
	for _, g := range pluginGroups {
		out["h:"+g] = cur[g]
		if prev == nil || prev.FieldHLCs["h:"+g] != cur[g] {
			out[g] = "" // changed since the baseline: stamped with the push HLC
			continue
		}
		if v := prev.FieldHLCs[g]; v != "" {
			out[g] = v
		} else {
			out[g] = prev.BaseHLC
		}
	}
	return out
}

func (a *PluginsAdapter) exportPlugin(p Plugin) syncer.ChangeRecord {
	pl := payloadOf(p)
	raw, _ := json.Marshal(pl)
	h, _ := syncer.CanonicalHash(pl)
	id := PluginMetaSyncID(p.ID)
	return syncer.ChangeRecord{EntityType: "plugin", EntityID: id, Hash: h, Payload: raw, FieldHLCs: a.pluginFieldHLCs(id, pl)}
}

func exportKV(kv PluginKV, includeCredentials bool) syncer.ChangeRecord {
	p := pluginKVPayload{PluginID: kv.PluginID, Key: kv.Key, Secret: kv.Secret}
	if kv.Secret && !includeCredentials {
		p.Redacted = true
	} else {
		p.Value = compactJSON(kv.Value)
		if string(kv.Value) == "null" {
			p.Value = json.RawMessage(`null`)
		}
	}
	raw, _ := json.Marshal(p)
	h, _ := syncer.CanonicalHash(p)
	return syncer.ChangeRecord{EntityType: "kv", EntityID: PluginKVSyncID(kv.PluginID, kv.Key), Hash: h, Payload: raw}
}

func (a *PluginsAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord
	plugins, err := a.st.ListPlugins()
	if err != nil {
		return nil, err
	}
	for _, p := range plugins {
		if p.Synced() {
			out = append(out, a.exportPlugin(p))
		}
	}
	kvs, err := a.st.ListSyncedPluginKV()
	if err != nil {
		return nil, err
	}
	for _, kv := range kvs {
		out = append(out, exportKV(kv, opts.IncludeCredentials))
	}
	return out, nil
}

func (a *PluginsAdapter) ExportEntity(ctx context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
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

// pluginIDFor maps a plugin entity ID back to the local plugin ID (tombstones carry no payload).
func (a *PluginsAdapter) pluginIDFor(entityID string) string {
	list, _ := a.st.ListPlugins()
	for _, p := range list {
		if PluginMetaSyncID(p.ID) == entityID {
			return p.ID
		}
	}
	return ""
}

func (a *PluginsAdapter) kvKeyFor(entityID string) (string, string, bool) {
	keys, _ := a.st.ListAllPluginKVKeys()
	for _, k := range keys {
		if PluginKVSyncID(k[0], k[1]) == entityID {
			return k[0], k[1], true
		}
	}
	return "", "", false
}

func toPlugin(p pluginPayload) Plugin {
	return Plugin{
		ID: p.ID, Name: p.Pkg.Name, Version: p.Pkg.Version, Description: p.Pkg.Description, Author: p.Pkg.Author,
		Source: p.Pkg.Source, Repo: p.Pkg.Repo, Ref: p.Pkg.Ref, ReleaseTag: p.Pkg.ReleaseTag, Manifest: p.Pkg.Manifest,
		Enabled: p.State.Enabled, GrantedPerms: p.Grants.Perms, GrantedHosts: p.Grants.Hosts,
	}
}

func validPluginPayload(p pluginPayload, entityID string) bool {
	return p.ID != "" && PluginMetaSyncID(p.ID) == entityID && p.Pkg.Source != PluginSourceDev &&
		p.Pkg.Name != "" && p.Pkg.Version != "" && !strings.ContainsAny(p.ID, "/\\.")
}

func (a *PluginsAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "plugin":
		var rem pluginPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &rem); err != nil {
				return syncer.ApplyResult{}, err
			}
			if !validPluginPayload(rem, rec.EntityID) {
				return syncer.ApplyResult{Applied: false}, nil
			}
		}
		var local *Plugin
		if !rec.Deleted {
			var err error
			local, err = a.st.GetPlugin(rem.ID)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return syncer.ApplyResult{}, err
			}
		} else if id := a.pluginIDFor(rec.EntityID); id != "" {
			local, _ = a.st.GetPlugin(id)
		}
		if local != nil && local.Source == PluginSourceDev {
			// A dev link on this machine owns the ID; never overwrite or delete it from sync.
			if rec.Deleted {
				return syncer.ApplyResult{Applied: false}, nil
			}
			remHashes := groupHashes(rem)
			newFields := map[string]string{}
			for _, g := range pluginGroups {
				v := rec.FieldHLCs[g]
				if v == "" {
					v = rec.HLC
				}
				newFields[g] = v
				newFields["h:"+g] = remHashes[g]
			}
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NewFieldHLCs: newFields}, nil
		}

		var localRaw json.RawMessage
		var localHash, localLabel string
		if local != nil {
			lp := payloadOf(*local)
			localRaw, localHash = syncer.MarshalAndHash(lp)
			localLabel = local.Name
			if localLabel == "" {
				localLabel = local.ID
			}
		}
		dec := syncer.DecideEntity(syncer.DecideInput{
			Rec:           rec,
			Base:          base,
			LocalExists:   local != nil,
			LocalHash:     localHash,
			LocalDeviceID: opts.LocalDeviceID,
			SupportsMerge: true,
		})
		label := localLabel
		if label == "" {
			label = rem.Pkg.Name
			if label == "" {
				label = rem.ID
			}
		}
		switch dec.Kind {
		case syncer.DecisionSkip:
			return syncer.ApplyResult{Applied: false}, nil
		case syncer.DecisionConverge:
			h := rec.Hash
			if rec.Deleted {
				h = "deleted"
			}
			return syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: dec.BestHLC}, nil
		case syncer.DecisionDeleteLocal:
			if local != nil {
				if err := a.st.SyncDeletePlugin(local.ID); err != nil {
					return syncer.ApplyResult{}, err
				}
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		case syncer.DecisionKeepLocal:
			var conf *wbstore.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModule, EntityType: "plugin", EntityID: rec.EntityID,
					Kind: dec.ConflictKind, Winner: "local", Label: label,
					LocalPayload: localRaw, RemotePayload: nil,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			baseHash := rec.Hash
			if rec.Deleted {
				baseHash = "deleted"
			}
			return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: baseHash, NewHLC: rec.HLC, Conflict: conf}, nil
		case syncer.DecisionApplyRemote:
			remHashes := groupHashes(rem)
			newFields := map[string]string{}
			for _, g := range pluginGroups {
				v := rec.FieldHLCs[g]
				if v == "" {
					v = rec.HLC
				}
				newFields[g] = v
				newFields["h:"+g] = remHashes[g]
			}
			if err := a.st.SyncUpsertPlugin(toPlugin(rem)); err != nil {
				return syncer.ApplyResult{}, err
			}
			var conf *wbstore.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModule, EntityType: "plugin", EntityID: rec.EntityID,
					Kind: dec.ConflictKind, Winner: "remote", Label: label,
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NewFieldHLCs: newFields, Conflict: conf, NotifyChange: true}, nil
		case syncer.DecisionMerge:
			return a.mergePlugin(rec, rem, local, localRaw, base, dec)
		}
		return syncer.ApplyResult{Applied: false}, nil

	case "kv":
		var p pluginKVPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
			if p.PluginID == "" || PluginKVSyncID(p.PluginID, p.Key) != rec.EntityID {
				return syncer.ApplyResult{Applied: false}, nil
			}
			if p.Redacted {
				// Credentials were withheld by the sender: keep whatever sealed value we have.
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModule, EntityType: "kv", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				kvs, err := a.st.ListSyncedPluginKV()
				if err != nil {
					return false, "", nil, "", err
				}
				for _, kv := range kvs {
					if PluginKVSyncID(kv.PluginID, kv.Key) == rec.EntityID {
						exp := exportKV(kv, opts.IncludeCredentials)
						return true, exp.Hash, exp.Payload, kv.PluginID + "/" + kv.Key, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string { return p.PluginID + "/" + p.Key },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertPluginKV(PluginKV{PluginID: p.PluginID, Key: p.Key, Value: p.Value, Secret: p.Secret}, opts.IncludeCredentials)
				return err == nil, err
			},
			DeleteLocal: func() error {
				if pid, key, ok := a.kvKeyFor(rec.EntityID); ok {
					return a.st.SyncDeletePluginKV(pid, key)
				}
				return nil
			},
		})
	}
	return syncer.ApplyResult{Applied: false}, nil
}

// mergePlugin merges a remote plugin row group by group (pkg / state / grants) for BOTH offline
// local-dirty edits AND both-pushed concurrent edits: a group changed on only one side survives;
// a group edited on both sides takes the newer group HLC and logs a field_conflict record.
func (a *PluginsAdapter) mergePlugin(rec syncer.ChangeRecord, rem pluginPayload, local *Plugin, localRaw json.RawMessage, base *wbstore.SyncState, dec syncer.Decision) (syncer.ApplyResult, error) {
	remHashes := groupHashes(rem)
	newFields := map[string]string{}
	for _, g := range pluginGroups {
		v := rec.FieldHLCs[g]
		if v == "" {
			v = rec.HLC
		}
		newFields[g] = v
		newFields["h:"+g] = remHashes[g]
	}
	merged := rem
	keptLocal := false
	sameGroupCollided := false

	if local != nil {
		lp := payloadOf(*local)
		lh := groupHashes(lp)
		for _, g := range pluginGroups {
			if lh[g] == remHashes[g] {
				continue
			}
			// Determine each group's local HLC.
			locGroupHLC := dec.LocalHLC
			if base != nil && !base.LocalDirty {
				if v := base.FieldHLCs[g]; v != "" {
					locGroupHLC = v
				}
			}
			// Did local change this group since base?
			localChangedGroup := base == nil || base.FieldHLCs["h:"+g] == "" || lh[g] != base.FieldHLCs["h:"+g]
			// Did remote change this group since base?
			remoteChangedGroup := base == nil || base.FieldHLCs["h:"+g] == "" || remHashes[g] != base.FieldHLCs["h:"+g]

			if !localChangedGroup && remoteChangedGroup {
				continue // only remote changed this group -> remote stands
			}
			if localChangedGroup && !remoteChangedGroup {
				// Only local changed this group -> keep local cleanly (no collision!).
				keptLocal = true
			} else {
				// Both sides changed the same group -> HLC LWW + record field conflict.
				sameGroupCollided = true
				if syncer.CompareHLC(newFields[g], locGroupHLC) >= 0 {
					continue
				}
				keptLocal = true
			}
			switch g {
			case "pkg":
				merged.Pkg = lp.Pkg
			case "state":
				merged.State = lp.State
			case "grants":
				merged.Grants = lp.Grants
			}
			if syncer.CompareHLC(locGroupHLC, newFields[g]) > 0 {
				newFields[g] = locGroupHLC
			}
		}
	}
	if err := a.st.SyncUpsertPlugin(toPlugin(merged)); err != nil {
		return syncer.ApplyResult{}, err
	}
	var conf *wbstore.SyncConflict
	if sameGroupCollided {
		winner := "remote"
		if keptLocal {
			winner = "local"
		}
		lbl := rem.Pkg.Name
		if lbl == "" {
			lbl = rem.ID
		}
		conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
			Module: SyncModule, EntityType: "plugin", EntityID: rec.EntityID,
			Kind: "field_conflict", Winner: winner, Label: lbl,
			LocalPayload: localRaw, RemotePayload: rec.Payload,
			LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
		})
	}
	mergedHash, _ := syncer.CanonicalHash(merged)
	needsPush := mergedHash != rec.Hash
	hash := mergedHash
	if needsPush {
		hash = rec.Hash
	}
	return syncer.ApplyResult{
		Applied:      true,
		NeedsPush:    needsPush,
		NewHash:      hash,
		NewHLC:       dec.BestHLC,
		NewFieldHLCs: newFields,
		Conflict:     conf,
		NotifyChange: true,
	}, nil
}

func (a *PluginsAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	switch entityType {
	case "plugin":
		if deleted {
			if id := a.pluginIDFor(entityID); id != "" {
				_ = a.st.SyncDeletePlugin(id)
			}
			a.st.record(SyncModule, "plugin", entityID, true)
			return nil
		}
		var p pluginPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertPlugin(toPlugin(p)); err != nil {
			return err
		}
		a.st.record(SyncModule, "plugin", PluginMetaSyncID(p.ID), false)
		return nil
	case "kv":
		if deleted {
			if pid, key, ok := a.kvKeyFor(entityID); ok {
				_ = a.st.SyncDeletePluginKV(pid, key)
			}
			a.st.record(SyncModule, "kv", entityID, true)
			return nil
		}
		var p pluginKVPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertPluginKV(PluginKV{PluginID: p.PluginID, Key: p.Key, Value: p.Value, Secret: p.Secret}, opts.IncludeCredentials); err != nil {
			return err
		}
		a.st.record(SyncModule, "kv", PluginKVSyncID(p.PluginID, p.Key), false)
		return nil
	}
	return nil
}

func (a *PluginsAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "plugin":
			var p pluginPayload
			if json.Unmarshal(rec.Payload, &p) != nil || !validPluginPayload(p, rec.EntityID) {
				res.Skipped++
				continue
			}
			if err := a.st.SyncUpsertPlugin(toPlugin(p)); err != nil {
				res.Warnings = append(res.Warnings, "恢复插件 "+p.ID+" 失败："+err.Error())
				continue
			}
			res.Restored++
		case "kv":
			var p pluginKVPayload
			if json.Unmarshal(rec.Payload, &p) != nil || p.PluginID == "" {
				res.Skipped++
				continue
			}
			if p.Redacted {
				res.Skipped++
				continue
			}
			if err := a.st.SyncUpsertPluginKV(PluginKV{PluginID: p.PluginID, Key: p.Key, Value: p.Value, Secret: p.Secret}, opts.IncludeCredentials); err != nil {
				res.Warnings = append(res.Warnings, "恢复插件数据 "+p.PluginID+"/"+p.Key+" 失败："+err.Error())
				continue
			}
			res.Restored++
		}
	}
	return res, nil
}

// SyncMeta describes the module for the sync settings (syncer.Describer).
func (a *PluginsAdapter) SyncMeta() syncer.ModuleMeta {
	return syncer.ModuleMeta{Title: "前端插件", DefaultEnabled: true}
}
