package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

/*
 * ConnectorsAdapter syncs:
 *
 * 1. Entity `"connector"` (`ID = UUIDv5("connector", id)`) — the registration catalog of dynamic
 *    external connectors ("which external tools I use and how to reach them"), merged per field group:
 *      - `base`    — name, scope, expected manifest id, base URL, manifest path, auth type and plain
 *                    auth settings, install hints snapshot;
 *      - `secrets` — token / password / header value, only with `sync_credentials` on (otherwise a
 *                    redacted marker that never clears the receiver's sealed values);
 *      - `grants`  — approved permissions and host permissions (sorted).
 *
 * 2. Entity `"connector_data"` (`ID = UUIDv5("connector-data", connector_id, key)`, Architecture Plan §7 Tier 3) —
 *    opt-in state records proxied through `SyncBridge` (`/dashbord-sync/v1/{export,apply,restore}`)
 *    for active connectors that declare `sync_path`. External processes never touch R2 credentials;
 *    peers where a `per_device` connector is not yet enabled or offline safely skip `ApplyRemote`
 *    (`Applied: false`) without advancing sync state or creating local trust rows.
 *
 * Excluded (bound to this machine): the whole `dynamic_connector_local` table — enabled flag, trust
 * confirmation, local address override, runtime mode and service binding, generated service spec,
 * cached manifest, UI nonce, pending permissions, dev mode — plus health state and any generated
 * service unit.
 */
type ConnectorsAdapter struct {
	st     *SQLStore
	state  SyncStateReader
	Bridge SyncBridge
}

// SyncStateReader reads the engine's per-entity sync state (store.SyncTables implements it).
type SyncStateReader interface {
	GetSyncState(module, entityType, entityID string) (*wbstore.SyncState, error)
}

var (
	_ syncer.Adapter            = (*ConnectorsAdapter)(nil)
	_ syncer.ConflictResolver   = (*ConnectorsAdapter)(nil)
	_ syncer.PartialDeleteGuard = (*ConnectorsAdapter)(nil)
)

// NewSyncAdapter returns the "connectors" sync adapter over st; state reads the engine's sync state.
func NewSyncAdapter(st *SQLStore, state SyncStateReader) *ConnectorsAdapter {
	return &ConnectorsAdapter{st: st, state: state}
}

// WithDataBridge attaches the Tier 3 external connector sync proxy (the connectors *Module).
func (a *ConnectorsAdapter) WithDataBridge(b SyncBridge) *ConnectorsAdapter {
	a.Bridge = b
	return a
}

func (a *ConnectorsAdapter) Module() string { return SyncModule }

// ConfirmLocalDelete suppresses implicit diff-based tombstones for `connector_data` when any
// dynamic connector on this device is offline, unenabled, or untrusted (explicit deletions via
// `POST /sync-notify {deleted: true}` still emit tombstones through the outbox).
func (a *ConnectorsAdapter) ConfirmLocalDelete(ctx context.Context, entityType, _ string) bool {
	if entityType != "connector_data" {
		return true
	}
	if a.Bridge == nil {
		return false
	}
	return a.Bridge.AllSyncConnectorsOnline(ctx)
}

type connBase struct {
	Name               string            `json:"name"`
	Scope              string            `json:"scope"`
	ExpectedManifestID string            `json:"expected_manifest_id"`
	BaseURL            string            `json:"base_url"`
	ManifestPath       string            `json:"manifest_path"`
	AuthType           string            `json:"auth_type"`
	AuthSettings       map[string]string `json:"auth_settings"`
	InstallHints       json.RawMessage   `json:"install_hints"`
}

type connManaged struct {
	Source  string `json:"source"`
	Repo    string `json:"repo,omitempty"`
	Version string `json:"version,omitempty"`
}

type connSecrets struct {
	Values   map[string]string `json:"values,omitempty"`
	Redacted bool              `json:"redacted,omitempty"`
}

type connGrants struct {
	Perms []string `json:"perms"`
	Hosts []string `json:"hosts"`
}

type connPayload struct {
	ID      string      `json:"id"`
	Base    connBase    `json:"base"`
	Secrets connSecrets `json:"secrets"`
	Grants  connGrants  `json:"grants"`
	// Managed is set for managed connectors only (absent keeps external payloads byte-identical);
	// its own merge group, so an upgrade on one device and a rename on another both survive.
	Managed *connManaged `json:"managed,omitempty"`
}

type connDataPayload struct {
	ConnectorID string          `json:"connector_id"`
	Key         string          `json:"key"`
	Data        json.RawMessage `json:"data"`
	Secrets     connSecrets     `json:"secrets"`
}

var connGroups = []string{"base", "secrets", "grants", "managed"}

var (
	connIDRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)
	connDataKeyRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/@-]{0,191}$`)
)

func connPayloadOf(c DynamicConnector, includeCredentials bool) connPayload {
	auth := map[string]string{}
	for k, v := range c.AuthSettings {
		if v != "" {
			auth[k] = v
		}
	}
	p := connPayload{
		ID: c.ID,
		Base: connBase{
			Name: c.Name, Scope: c.Scope, ExpectedManifestID: c.ExpectedManifestID, BaseURL: c.BaseURL,
			ManifestPath: c.ManifestPath, AuthType: c.AuthType, AuthSettings: auth, InstallHints: compactJSON(c.InstallHints),
		},
		Grants: connGrants{Perms: sortedCopy(c.GrantedPerms), Hosts: sortedCopy(c.GrantedHosts)},
	}
	if c.RuntimeMode == RuntimeModeManaged {
		p.Managed = &connManaged{Source: c.InstallSource, Repo: c.SourceRepo, Version: c.InstalledVersion}
	}
	if includeCredentials {
		if len(c.Secrets) > 0 {
			p.Secrets.Values = map[string]string{}
			for k, v := range c.Secrets {
				if v != "" {
					p.Secrets.Values[k] = v
				}
			}
		}
	} else {
		p.Secrets.Redacted = true
	}
	return p
}

func connDataPayloadOf(it SyncItem, includeCredentials bool) connDataPayload {
	p := connDataPayload{
		ConnectorID: it.ConnectorID,
		Key:         it.Key,
		Data:        compactJSON(it.Data),
	}
	if len(p.Data) == 0 {
		p.Data = json.RawMessage(`{}`)
	}
	if includeCredentials && !it.SecretsRedacted {
		if len(it.Secrets) > 0 {
			p.Secrets.Values = map[string]string{}
			for k, v := range it.Secrets {
				if v != "" {
					p.Secrets.Values[k] = v
				}
			}
		}
	} else {
		p.Secrets.Redacted = true
	}
	return p
}

func toConnectorSyncItem(p connDataPayload) SyncItem {
	it := SyncItem{
		ConnectorID:     p.ConnectorID,
		Key:             p.Key,
		Data:            compactJSON(p.Data),
		SecretsRedacted: p.Secrets.Redacted,
	}
	if !p.Secrets.Redacted && len(p.Secrets.Values) > 0 {
		it.Secrets = make(map[string]string, len(p.Secrets.Values))
		for k, v := range p.Secrets.Values {
			it.Secrets[k] = v
		}
	}
	return it
}

func validConnDataPayload(p connDataPayload, entityID string) bool {
	return connIDRe.MatchString(p.ConnectorID) &&
		connDataKeyRe.MatchString(p.Key) &&
		DataSyncID(p.ConnectorID, p.Key) == entityID
}

func connGroupHashes(p connPayload) map[string]string {
	h1, _ := syncer.CanonicalHash(p.Base)
	h2, _ := syncer.CanonicalHash(p.Secrets)
	h3, _ := syncer.CanonicalHash(p.Grants)
	h4, _ := syncer.CanonicalHash(p.Managed)
	return map[string]string{"base": h1, "secrets": h2, "grants": h3, "managed": h4}
}

func (a *ConnectorsAdapter) fieldHLCs(id string, p connPayload) map[string]string {
	cur := connGroupHashes(p)
	out := map[string]string{}
	prev, _ := a.state.GetSyncState(SyncModule, "connector", id)
	for _, g := range connGroups {
		out["h:"+g] = cur[g]
		if prev == nil || prev.FieldHLCs["h:"+g] != cur[g] {
			out[g] = ""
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

func (a *ConnectorsAdapter) export(c DynamicConnector, includeCredentials bool) syncer.ChangeRecord {
	pl := connPayloadOf(c, includeCredentials)
	raw, h := syncer.MarshalAndHash(pl)
	id := DynamicConnectorSyncID(c.ID)
	return syncer.ChangeRecord{EntityType: "connector", EntityID: id, Hash: h, Payload: raw, FieldHLCs: a.fieldHLCs(id, pl)}
}

func exportConnData(it SyncItem, includeCredentials bool) syncer.ChangeRecord {
	pl := connDataPayloadOf(it, includeCredentials)
	raw, h := syncer.MarshalAndHash(pl)
	id := DataSyncID(it.ConnectorID, it.Key)
	return syncer.ChangeRecord{EntityType: "connector_data", EntityID: id, Hash: h, Payload: raw}
}

func (a *ConnectorsAdapter) ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	list, err := a.st.ListDynamicConnectors()
	if err != nil {
		return nil, err
	}
	out := make([]syncer.ChangeRecord, 0, len(list))
	for _, c := range list {
		out = append(out, a.export(c, opts.IncludeCredentials))
	}
	if a.Bridge != nil {
		dataItems, err := a.Bridge.ExportAllConnectorData(ctx, opts.IncludeCredentials)
		if err != nil {
			return nil, err
		}
		for _, it := range dataItems {
			out = append(out, exportConnData(it, opts.IncludeCredentials))
		}
	}
	return out, nil
}

func (a *ConnectorsAdapter) ExportEntity(ctx context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "connector":
		c := a.connectorFor(entityID)
		if c == nil {
			return nil, nil
		}
		rec := a.export(*c, opts.IncludeCredentials)
		return &rec, nil
	case "connector_data":
		if a.Bridge == nil {
			return nil, nil
		}
		it, err := a.Bridge.ExportConnectorDataByEntityID(ctx, entityID, opts.IncludeCredentials)
		if err != nil || it == nil {
			return nil, err
		}
		rec := exportConnData(*it, opts.IncludeCredentials)
		return &rec, nil
	default:
		return nil, nil
	}
}

func (a *ConnectorsAdapter) connectorFor(entityID string) *DynamicConnector {
	list, _ := a.st.ListDynamicConnectors()
	for _, c := range list {
		if DynamicConnectorSyncID(c.ID) == entityID {
			c := c
			return &c
		}
	}
	return nil
}

func validConnPayload(p connPayload, entityID string) bool {
	return connIDRe.MatchString(p.ID) && DynamicConnectorSyncID(p.ID) == entityID && (p.Base.BaseURL != "" || p.Managed != nil)
}

func toDynamicConnector(p connPayload) DynamicConnector {
	c := DynamicConnector{
		ID: p.ID, Name: p.Base.Name, Scope: p.Base.Scope, ExpectedManifestID: p.Base.ExpectedManifestID,
		BaseURL: p.Base.BaseURL, ManifestPath: p.Base.ManifestPath, AuthType: p.Base.AuthType,
		AuthSettings: map[string]string{}, Secrets: map[string]string{},
		GrantedPerms: p.Grants.Perms, GrantedHosts: p.Grants.Hosts, InstallHints: p.Base.InstallHints,
	}
	if m := p.Managed; m != nil {
		c.RuntimeMode, c.InstallSource, c.SourceRepo, c.InstalledVersion = RuntimeModeManaged, m.Source, m.Repo, m.Version
	}
	for k, v := range p.Base.AuthSettings {
		c.AuthSettings[k] = v
	}
	for k, v := range p.Secrets.Values {
		c.Secrets[k] = v
	}
	return c
}

func (a *ConnectorsAdapter) upsert(p connPayload) error {
	return a.st.SyncUpsertDynamicConnector(toDynamicConnector(p), p.Secrets.Redacted)
}

func remoteFieldHLCs(rec syncer.ChangeRecord, hashes map[string]string) map[string]string {
	out := map[string]string{}
	for _, g := range connGroups {
		v := rec.FieldHLCs[g]
		if v == "" {
			v = rec.HLC
		}
		out[g] = v
		out["h:"+g] = hashes[g]
	}
	return out
}

func (a *ConnectorsAdapter) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if rec.EntityType == "connector_data" {
		return a.applyRemoteConnectorData(ctx, rec, base, opts)
	}
	if rec.EntityType != "connector" {
		return syncer.ApplyResult{Applied: false}, nil
	}
	var rem connPayload
	var local *DynamicConnector
	if !rec.Deleted {
		if err := json.Unmarshal(rec.Payload, &rem); err != nil {
			return syncer.ApplyResult{}, err
		}
		if !validConnPayload(rem, rec.EntityID) {
			return syncer.ApplyResult{Applied: false}, nil
		}
		c, err := a.st.GetDynamicConnector(rem.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return syncer.ApplyResult{}, err
		}
		local = c
	} else {
		local = a.connectorFor(rec.EntityID)
	}

	var localRaw json.RawMessage
	var localHash, label string
	if local != nil {
		localRaw, localHash = syncer.MarshalAndHash(connPayloadOf(*local, opts.IncludeCredentials))
		label = local.Name
	}
	if label == "" {
		label = rem.Base.Name
	}
	if label == "" {
		label = rem.ID
	}
	dec := syncer.DecideEntity(syncer.DecideInput{
		Rec: rec, Base: base, LocalExists: local != nil, LocalHash: localHash,
		LocalDeviceID: opts.LocalDeviceID, SupportsMerge: true,
	})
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
			// Detach only: never stops the tool or removes a generated service unit.
			if err := a.st.SyncDeleteDynamicConnector(local.ID); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
	case syncer.DecisionKeepLocal:
		var conf *wbstore.SyncConflict
		if dec.Conflict {
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: SyncModule, EntityType: "connector", EntityID: rec.EntityID,
				Kind: dec.ConflictKind, Winner: "local", Label: label,
				LocalPayload: localRaw, LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}
		h := rec.Hash
		if rec.Deleted {
			h = "deleted"
		}
		return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: h, NewHLC: rec.HLC, Conflict: conf}, nil
	case syncer.DecisionApplyRemote:
		newFields := remoteFieldHLCs(rec, connGroupHashes(rem))
		if err := a.upsert(rem); err != nil {
			return syncer.ApplyResult{}, err
		}
		var conf *wbstore.SyncConflict
		if dec.Conflict {
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: SyncModule, EntityType: "connector", EntityID: rec.EntityID,
				Kind: dec.ConflictKind, Winner: "remote", Label: label,
				LocalPayload: localRaw, RemotePayload: rec.Payload,
				LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NewFieldHLCs: newFields, Conflict: conf, NotifyChange: true}, nil
	case syncer.DecisionMerge:
		return a.merge(rec, rem, local, localRaw, base, dec, opts)
	}
	return syncer.ApplyResult{Applied: false}, nil
}

func (a *ConnectorsAdapter) applyRemoteConnectorData(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if a.Bridge == nil {
		return syncer.ApplyResult{Applied: false, Deferred: true}, nil
	}
	var rem connDataPayload
	if !rec.Deleted {
		if err := json.Unmarshal(rec.Payload, &rem); err != nil {
			return syncer.ApplyResult{}, err
		}
		if !validConnDataPayload(rem, rec.EntityID) {
			return syncer.ApplyResult{Applied: false}, nil
		}
	}

	var preloadedItem *SyncItem
	if rec.Deleted {
		it, online, err := a.Bridge.CheckConnectorDataEntityOnline(ctx, rec.EntityID, opts.IncludeCredentials)
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		if !online {
			return syncer.ApplyResult{Applied: false, Deferred: true}, nil
		}
		preloadedItem = it
	} else {
		it, online, err := a.Bridge.ExportConnectorDataItem(ctx, rem.ConnectorID, rem.Key, opts.IncludeCredentials)
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		if !online {
			return syncer.ApplyResult{Applied: false, Deferred: true}, nil
		}
		preloadedItem = it
	}

	return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
		Module:             SyncModule,
		EntityType:         "connector_data",
		Rec:                rec,
		Base:               base,
		Opts:               opts,
		DeferWhenUnapplied: true,
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			if preloadedItem == nil {
				return false, "", nil, "", nil
			}
			raw, h := syncer.MarshalAndHash(connDataPayloadOf(*preloadedItem, opts.IncludeCredentials))
			return true, h, raw, preloadedItem.ConnectorID + "/" + preloadedItem.Key, nil
		},
		RemoteLabel: func() string {
			if rem.ConnectorID != "" && rem.Key != "" {
				return rem.ConnectorID + "/" + rem.Key
			}
			return "connector_data/" + rec.EntityID
		},
		ApplyRemote: func() (bool, error) {
			return a.Bridge.ApplyConnectorDataItem(ctx, toConnectorSyncItem(rem), false, rec.HLC)
		},
		DeleteLocalApplied: func() (bool, error) {
			return a.Bridge.DeleteConnectorDataByEntityID(ctx, rec.EntityID, rec.HLC)
		},
	})
}

// merge folds a remote registration into the local one group by group (base / secrets / grants):
// a group changed on one side only keeps that side; a group changed on both sides takes the newer
// group HLC and records a field conflict. Two devices that registered the same ID offline land
// here too and converge without a duplicate.
func (a *ConnectorsAdapter) merge(rec syncer.ChangeRecord, rem connPayload, local *DynamicConnector, localRaw json.RawMessage, base *wbstore.SyncState, dec syncer.Decision, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	remHashes := connGroupHashes(rem)
	newFields := remoteFieldHLCs(rec, remHashes)
	merged := rem
	keptLocal, collided := false, false
	if local != nil {
		lp := connPayloadOf(*local, opts.IncludeCredentials)
		lh := connGroupHashes(lp)
		for _, g := range connGroups {
			if lh[g] == remHashes[g] {
				continue
			}
			locGroupHLC := dec.LocalHLC
			if base != nil && !base.LocalDirty {
				if v := base.FieldHLCs[g]; v != "" {
					locGroupHLC = v
				}
			}
			localChanged := base == nil || base.FieldHLCs["h:"+g] == "" || lh[g] != base.FieldHLCs["h:"+g]
			remoteChanged := base == nil || base.FieldHLCs["h:"+g] == "" || remHashes[g] != base.FieldHLCs["h:"+g]
			if !localChanged && remoteChanged {
				continue
			}
			if localChanged && !remoteChanged {
				keptLocal = true
			} else {
				collided = true
				if syncer.CompareHLC(newFields[g], locGroupHLC) >= 0 {
					continue
				}
				keptLocal = true
			}
			switch g {
			case "base":
				merged.Base = lp.Base
			case "secrets":
				merged.Secrets = lp.Secrets
			case "grants":
				merged.Grants = lp.Grants
			case "managed":
				merged.Managed = lp.Managed
			}
			if syncer.CompareHLC(locGroupHLC, newFields[g]) > 0 {
				newFields[g] = locGroupHLC
			}
		}
	}
	if err := a.upsert(merged); err != nil {
		return syncer.ApplyResult{}, err
	}
	var conf *wbstore.SyncConflict
	if collided {
		winner := "remote"
		if keptLocal {
			winner = "local"
		}
		lbl := rem.Base.Name
		if lbl == "" {
			lbl = rem.ID
		}
		conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
			Module: SyncModule, EntityType: "connector", EntityID: rec.EntityID,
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
	return syncer.ApplyResult{Applied: true, NeedsPush: needsPush, NewHash: hash, NewHLC: dec.BestHLC, NewFieldHLCs: newFields, Conflict: conf, NotifyChange: true}, nil
}

func (a *ConnectorsAdapter) ApplyConflictPayload(ctx context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	if entityType == "connector_data" {
		if a.Bridge == nil {
			return nil
		}
		if deleted {
			_, err := a.Bridge.DeleteConnectorDataByEntityID(ctx, entityID, "")
			if err != nil {
				return err
			}
			a.st.record(SyncModule, "connector_data", entityID, true)
			return nil
		}
		var p connDataPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if !validConnDataPayload(p, entityID) {
			return errors.New("连接器同步项冲突数据不完整")
		}
		if _, err := a.Bridge.ApplyConnectorDataItem(ctx, toConnectorSyncItem(p), false, ""); err != nil {
			return err
		}
		a.st.record(SyncModule, "connector_data", entityID, false)
		return nil
	}
	if entityType != "connector" {
		return nil
	}
	if deleted {
		if c := a.connectorFor(entityID); c != nil {
			_ = a.st.SyncDeleteDynamicConnector(c.ID)
		}
		a.st.record(SyncModule, "connector", entityID, true)
		return nil
	}
	var p connPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if !validConnPayload(p, entityID) {
		return errors.New("连接器冲突数据不完整")
	}
	if err := a.upsert(p); err != nil {
		return err
	}
	a.st.record(SyncModule, "connector", entityID, false)
	return nil
}

func (a *ConnectorsAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	groupedData := map[string][]SyncItem{}

	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "connector":
			var p connPayload
			if json.Unmarshal(rec.Payload, &p) != nil || !validConnPayload(p, rec.EntityID) {
				res.Skipped++
				continue
			}
			// Local state (enabled, trust, address override …) is left untouched.
			if err := a.upsert(p); err != nil {
				res.Warnings = append(res.Warnings, "恢复外部连接器 "+p.ID+" 失败："+err.Error())
				continue
			}
			res.Restored++
		case "connector_data":
			var dp connDataPayload
			if json.Unmarshal(rec.Payload, &dp) != nil || !validConnDataPayload(dp, rec.EntityID) {
				res.Skipped++
				continue
			}
			groupedData[dp.ConnectorID] = append(groupedData[dp.ConnectorID], toConnectorSyncItem(dp))
		}
	}

	if a.Bridge != nil {
		for connID, items := range groupedData {
			n, err := a.Bridge.RestoreConnectorDataItems(ctx, connID, items)
			if err != nil {
				res.Warnings = append(res.Warnings, "恢复连接器 "+connID+" 自定义数据失败："+err.Error())
				continue
			}
			if n == 0 {
				res.Skipped += len(items)
			} else {
				res.Restored += n
			}
		}
	} else {
		for _, items := range groupedData {
			res.Skipped += len(items)
		}
	}
	return res, nil
}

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

// SyncMeta describes the module for the sync settings (syncer.Describer).
func (a *ConnectorsAdapter) SyncMeta() syncer.ModuleMeta {
	return syncer.ModuleMeta{Title: "外部连接器登记", DefaultEnabled: false}
}
