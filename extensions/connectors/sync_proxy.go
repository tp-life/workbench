package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

/*
 * Tier 3 External Connector Custom Sync Proxy (`/dashbord-sync/v1`, Architecture Plan §7):
 *
 * External `per_device` (or opt-in) programs keep their own database, declare
 * `"sync_path": "/dashbord-sync/v1"` in `dashbord-connector.json`, and expose:
 *   - `GET  <sync_path>/export?include_credentials=0|1` -> `{"items": [{"key": "...", "data": {...}, "secrets": {...}}]}`
 *   - `POST <sync_path>/apply`                          -> `{"key": "...", "data": {...}, "secrets": {...}, "secrets_redacted": bool, "deleted": bool, "hlc": "..."}`
 *   - `POST <sync_path>/restore`                        -> `{"items": [...]}`
 *
 * Dashbord's host sync engine (`ConnectorsAdapter`) calls these local loopback/LAN endpoints
 * with injected connector auth, derives deterministic UUIDv5 entity IDs, and handles HLC LWW,
 * Conflict Center backups, and AES-256-GCM encryption to R2 — the external process never sees
 * R2 bucket credentials or master encryption keys.
 */

const (
	connectorSyncTimeout = 15 * time.Second
	maxSyncExportBytes   = 16 << 20 // 16 MiB max export payload per connector
)

var syncItemKeyRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/@-]{0,191}$`)

type connectorSyncKeyRef struct {
	connectorID string
	key         string
}

type upstreamSyncItem struct {
	Key     string            `json:"key"`
	Data    json.RawMessage   `json:"data"`
	Secrets map[string]string `json:"secrets,omitempty"`
}

func (m *Module) rememberSyncKey(connectorID, key string) string {
	eid := DataSyncID(connectorID, key)
	m.syncKeys.Store(eid, connectorSyncKeyRef{connectorID: connectorID, key: key})
	return eid
}

func (m *Module) lookupSyncKey(entityID string) (connectorSyncKeyRef, bool) {
	if v, ok := m.syncKeys.Load(entityID); ok {
		return v.(connectorSyncKeyRef), true
	}
	return connectorSyncKeyRef{}, false
}

func (m *Module) syncCapableEntry(id string) (*entry, bool) {
	e, err := m.load(id)
	if err != nil || e == nil || !m.active(*e) || e.mf == nil || e.mf.SyncPath == "" {
		return nil, false
	}
	if m.precheck(e.effectiveURL()) != nil {
		return nil, false
	}
	return e, true
}

func normalizeSyncItem(connectorID string, raw upstreamSyncItem, includeCredentials bool) (SyncItem, bool) {
	key := strings.TrimSpace(raw.Key)
	if !syncItemKeyRe.MatchString(key) {
		return SyncItem{}, false
	}
	data := raw.Data
	if len(bytes.TrimSpace(data)) == 0 {
		data = json.RawMessage(`{}`)
	}
	canon, _, err := normalizeJSONDocument(data)
	if err != nil {
		return SyncItem{}, false
	}
	item := SyncItem{
		ConnectorID: connectorID,
		Key:         key,
		Data:        canon,
	}
	if includeCredentials {
		if len(raw.Secrets) > 0 {
			item.Secrets = make(map[string]string, len(raw.Secrets))
			for k, v := range raw.Secrets {
				if v != "" {
					item.Secrets[k] = v
				}
			}
		}
	} else {
		item.SecretsRedacted = true
	}
	return item, true
}

func (m *Module) fetchConnectorExport(ctx context.Context, e entry, includeCredentials bool) ([]SyncItem, bool, error) {
	inc := "0"
	if includeCredentials {
		inc = "1"
	}
	target := strings.TrimRight(e.effectiveURL(), "/") + e.mf.SyncPath + "/export?include_credentials=" + inc
	rctx, cancel := context.WithTimeout(ctx, connectorSyncTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Accept", "application/json")
	authorize(req, e.c)
	resp, err := m.client(connectorSyncTimeout).Do(req)
	if err != nil {
		// Unreachable local connector is treated as offline/unavailable rather than aborting other sync work.
		return nil, false, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNotImplemented || resp.StatusCode >= 500 {
		return nil, false, nil
	}
	if resp.StatusCode >= 400 {
		return nil, false, fmt.Errorf("连接器 %s 导出同步数据返回 HTTP %d", e.c.ID, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSyncExportBytes+1))
	if err != nil {
		return nil, false, nil
	}
	if len(body) > maxSyncExportBytes {
		return nil, false, fmt.Errorf("连接器 %s 同步导出数据超过 16 MiB 上限", e.c.ID)
	}
	var parsed struct {
		Items []upstreamSyncItem `json:"items"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, false, fmt.Errorf("连接器 %s 同步导出 JSON 解析失败: %w", e.c.ID, err)
	}
	out := make([]SyncItem, 0, len(parsed.Items))
	seen := make(map[string]bool, len(parsed.Items))
	for _, raw := range parsed.Items {
		it, ok := normalizeSyncItem(e.c.ID, raw, includeCredentials)
		if !ok || seen[it.Key] {
			continue
		}
		seen[it.Key] = true
		m.rememberSyncKey(e.c.ID, it.Key)
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, true, nil
}

func (m *Module) exportAllWithCompleteness(ctx context.Context, includeCredentials bool) ([]SyncItem, bool, error) {
	entries, err := m.loadAll()
	if err != nil {
		return nil, false, err
	}
	complete := true
	var out []SyncItem
	for _, e := range entries {
		if !m.active(e) {
			// A connector known not to declare sync_path never owns connector_data; otherwise an
			// unenabled/untrusted connector on this device could own synced connector_data, so
			// implicit diff-based deletions cannot be confirmed.
			if e.mf != nil && e.mf.SyncPath == "" {
				continue
			}
			complete = false
			continue
		}
		if e.mf == nil {
			complete = false
			continue
		}
		if e.mf.SyncPath == "" {
			continue
		}
		if m.precheck(e.effectiveURL()) != nil {
			complete = false
			continue
		}
		items, ok, err := m.fetchConnectorExport(ctx, e, includeCredentials)
		if err != nil {
			m.syncExportComplete.Store(false)
			m.syncExportChecked.Store(true)
			return nil, false, err
		}
		if !ok {
			complete = false
			continue
		}
		out = append(out, items...)
	}
	m.syncExportComplete.Store(complete)
	m.syncExportChecked.Store(true)
	return out, complete, nil
}

// ExportAllConnectorData implements `store.ConnectorSyncBridge`.
func (m *Module) ExportAllConnectorData(ctx context.Context, includeCredentials bool) ([]SyncItem, error) {
	out, _, err := m.exportAllWithCompleteness(ctx, includeCredentials)
	return out, err
}

// AllSyncConnectorsOnline reports whether every registered sync-capable (or not-yet-probed) connector
// on this device is currently active and answered `/export` HTTP 200 in the latest export pass.
func (m *Module) AllSyncConnectorsOnline(ctx context.Context) bool {
	if m.syncExportChecked.Load() {
		return m.syncExportComplete.Load()
	}
	_, complete, err := m.exportAllWithCompleteness(ctx, false)
	return err == nil && complete
}

// ExportConnectorDataItem loads a single `(connectorID, key)` item from an active, sync-capable connector.
// The boolean `online` reports whether the connector is active and answered `/export` on this device.
func (m *Module) ExportConnectorDataItem(ctx context.Context, connectorID, key string, includeCredentials bool) (*SyncItem, bool, error) {
	e, ok := m.syncCapableEntry(connectorID)
	if !ok {
		return nil, false, nil
	}
	items, online, err := m.fetchConnectorExport(ctx, *e, includeCredentials)
	if err != nil || !online {
		return nil, false, err
	}
	for i := range items {
		if items[i].Key == key {
			cp := items[i]
			return &cp, true, nil
		}
	}
	return nil, true, nil
}

// CheckConnectorDataEntityOnline resolves an `entityID` and reports both the current item (if present)
// and whether the owning connector was online to confirm presence/absence.
func (m *Module) CheckConnectorDataEntityOnline(ctx context.Context, entityID string, includeCredentials bool) (*SyncItem, bool, error) {
	if ref, ok := m.lookupSyncKey(entityID); ok {
		return m.ExportConnectorDataItem(ctx, ref.connectorID, ref.key, includeCredentials)
	}
	all, complete, err := m.exportAllWithCompleteness(ctx, includeCredentials)
	if err != nil {
		return nil, false, err
	}
	for i := range all {
		if DataSyncID(all[i].ConnectorID, all[i].Key) == entityID {
			cp := all[i]
			return &cp, true, nil
		}
	}
	return nil, complete, nil
}

// ExportConnectorDataByEntityID resolves an outbox `entityID` back to `(connectorID, key)` and exports it.
func (m *Module) ExportConnectorDataByEntityID(ctx context.Context, entityID string, includeCredentials bool) (*SyncItem, error) {
	it, _, err := m.CheckConnectorDataEntityOnline(ctx, entityID, includeCredentials)
	return it, err
}

// ApplyConnectorDataItem posts a remote change or tombstone to `POST <sync_path>/apply`.
// Returns `applied = false` without error if the connector is not enabled/trusted or currently offline on this device.
func (m *Module) ApplyConnectorDataItem(ctx context.Context, item SyncItem, deleted bool, hlc string) (bool, error) {
	if !syncItemKeyRe.MatchString(item.Key) {
		return false, nil
	}
	e, ok := m.syncCapableEntry(item.ConnectorID)
	if !ok {
		return false, nil
	}
	payload := map[string]any{
		"key":              item.Key,
		"deleted":          deleted,
		"secrets_redacted": item.SecretsRedacted,
		"hlc":              hlc,
	}
	if !deleted {
		data := item.Data
		if len(bytes.TrimSpace(data)) == 0 {
			data = json.RawMessage(`{}`)
		}
		payload["data"] = data
		if !item.SecretsRedacted && len(item.Secrets) > 0 {
			payload["secrets"] = item.Secrets
		}
	}
	bodyBytes, _ := json.Marshal(payload)
	target := strings.TrimRight(e.effectiveURL(), "/") + e.mf.SyncPath + "/apply"
	rctx, cancel := context.WithTimeout(ctx, connectorSyncTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, target, bytes.NewReader(bodyBytes))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	authorize(req, e.c)
	resp, err := m.client(connectorSyncTimeout).Do(req)
	if err != nil {
		// Peer connector process is currently stopped: skip without marking converged.
		return false, nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode >= 400 {
		return false, fmt.Errorf("连接器 %s 应用同步数据失败（HTTP %d）", e.c.ID, resp.StatusCode)
	}
	m.rememberSyncKey(item.ConnectorID, item.Key)
	return true, nil
}

// DeleteConnectorDataByEntityID applies a remote tombstone identified only by `entityID`.
func (m *Module) DeleteConnectorDataByEntityID(ctx context.Context, entityID string, hlc string) (bool, error) {
	if ref, ok := m.lookupSyncKey(entityID); ok {
		return m.ApplyConnectorDataItem(ctx, SyncItem{ConnectorID: ref.connectorID, Key: ref.key}, true, hlc)
	}
	all, complete, err := m.exportAllWithCompleteness(ctx, false)
	if err != nil {
		return false, err
	}
	for _, it := range all {
		if DataSyncID(it.ConnectorID, it.Key) == entityID {
			return m.ApplyConnectorDataItem(ctx, SyncItem{ConnectorID: it.ConnectorID, Key: it.Key}, true, hlc)
		}
	}
	return complete, nil
}

// RestoreConnectorDataItems sends a batch restore (`POST <sync_path>/restore`) to an active connector.
func (m *Module) RestoreConnectorDataItems(ctx context.Context, connectorID string, items []SyncItem) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	e, ok := m.syncCapableEntry(connectorID)
	if !ok {
		return 0, nil
	}
	wireItems := make([]map[string]any, 0, len(items))
	for _, it := range items {
		if !syncItemKeyRe.MatchString(it.Key) {
			continue
		}
		entryMap := map[string]any{
			"key":              it.Key,
			"data":             it.Data,
			"secrets_redacted": it.SecretsRedacted,
		}
		if !it.SecretsRedacted && len(it.Secrets) > 0 {
			entryMap["secrets"] = it.Secrets
		}
		m.rememberSyncKey(connectorID, it.Key)
		wireItems = append(wireItems, entryMap)
	}
	if len(wireItems) == 0 {
		return 0, nil
	}
	bodyBytes, _ := json.Marshal(map[string]any{"items": wireItems})
	target := strings.TrimRight(e.effectiveURL(), "/") + e.mf.SyncPath + "/restore"
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, target, bytes.NewReader(bodyBytes))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	authorize(req, e.c)
	resp, err := m.client(30 * time.Second).Do(req)
	if err != nil {
		return 0, translateErr(e.effectiveURL(), err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 256<<10))
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return 0, fmt.Errorf("连接器 %s 恢复快照返回 HTTP %d", connectorID, resp.StatusCode)
	}
	return len(wireItems), nil
}

// handleSyncNotify (`POST /api/connectors/dynamic/{id}/sync-notify`) lets a connector or panel UI
// mark one or more Tier 3 keys dirty in the sync outbox for immediate incremental push.
func (m *Module) handleSyncNotify(w http.ResponseWriter, r *http.Request) {
	e := m.activeEntry(w, chi.URLParam(r, "id"))
	if e == nil {
		return
	}
	if e.mf == nil || e.mf.SyncPath == "" {
		writeErr(w, http.StatusBadRequest, errors.New("该外部连接器未声明 sync_path"))
		return
	}
	var in struct {
		Key     string   `json:"key"`
		Keys    []string `json:"keys"`
		Deleted bool     `json:"deleted"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	keys := in.Keys
	if in.Key != "" {
		keys = append(keys, in.Key)
	}
	recorded := 0
	for _, rawKey := range keys {
		k := strings.TrimSpace(rawKey)
		if !syncItemKeyRe.MatchString(k) {
			continue
		}
		eid := m.rememberSyncKey(e.c.ID, k)
		m.st.RecordSyncChange(SyncModule, "connector_data", eid, in.Deleted)
		recorded++
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "recorded": recorded})
}
