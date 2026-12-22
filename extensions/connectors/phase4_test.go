package connectors

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

)

func TestManifestIframeBridgeAndSyncPath(t *testing.T) {
	// Bridged iframe retains declared permissions and validates sync_path.
	mf, err := ParseManifest([]byte(`{
		"manifest_version": 2,
		"id": "live-board",
		"name": "Live Board",
		"version": "1.1.0",
		"sync_path": "/dashbord-sync/v1/",
		"permissions": ["notify"],
		"ui": {
			"mode": "iframe",
			"iframe_path": "/",
			"iframe_base_path_aware": true,
			"bridge": true
		}
	}`))
	if err != nil {
		t.Fatalf("ParseManifest bridged iframe: %v", err)
	}
	if !mf.UI.Bridge {
		t.Fatal("expected ui.bridge = true")
	}
	if mf.SyncPath != "/dashbord-sync/v1" {
		t.Fatalf("sync_path = %q, want /dashbord-sync/v1", mf.SyncPath)
	}
	if len(mf.Permissions) != 1 || mf.Permissions[0] != "notify" {
		t.Fatalf("bridged iframe permissions dropped: %v", mf.Permissions)
	}

	// Unsafe sync_path is rejected.
	for _, bad := range []string{
		`{"id":"x-tool","name":"X","version":"1.0.0","sync_path":"http://evil.com/sync"}`,
		`{"id":"x-tool","name":"X","version":"1.0.0","sync_path":"/../escape"}`,
		`{"id":"x-tool","name":"X","version":"1.0.0","sync_path":"relative/path"}`,
	} {
		if _, err := ParseManifest([]byte(bad)); err == nil {
			t.Fatalf("expected error for invalid sync_path: %s", bad)
		}
	}
}

func TestEmbedSDKServingAndTier3SyncProxy(t *testing.T) {
	var mu sync.Mutex
	remoteDB := map[string]map[string]any{
		"msg-1": {"text": "hello from connector", "at": "2026-12-18T10:00:00Z"},
	}
	remoteSecrets := map[string]map[string]string{
		"msg-1": {"api_key": "sec-123"},
	}

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case DefaultManifestPath:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"manifest_version": 2,
				"id":               "live-tool",
				"name":             "Live Tool",
				"version":          "1.1.0",
				"health_path":      "/healthz",
				"api_prefix":       "/api",
				"sync_path":        "/dashbord-sync/v1",
				"permissions":      []string{"notify"},
				"ui": map[string]any{
					"mode":                   "iframe",
					"iframe_path":            "/app/",
					"iframe_base_path_aware": true,
					"bridge":                 true,
				},
				"contributes": map[string]any{"page": map[string]any{"title": "实时"}},
			})
		case "/healthz":
			_, _ = w.Write([]byte("ok"))
		case "/dashbord-sync/v1/export":
			inc := r.URL.Query().Get("include_credentials") == "1"
			mu.Lock()
			items := make([]map[string]any, 0, len(remoteDB))
			for k, v := range remoteDB {
				entry := map[string]any{"key": k, "data": v}
				if inc && len(remoteSecrets[k]) > 0 {
					entry["secrets"] = remoteSecrets[k]
				}
				items = append(items, entry)
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		case "/dashbord-sync/v1/apply":
			var in struct {
				Key             string            `json:"key"`
				Deleted         bool              `json:"deleted"`
				Data            map[string]any    `json:"data"`
				Secrets         map[string]string `json:"secrets"`
				SecretsRedacted bool              `json:"secrets_redacted"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			if in.Deleted {
				delete(remoteDB, in.Key)
				delete(remoteSecrets, in.Key)
			} else {
				remoteDB[in.Key] = in.Data
				if !in.SecretsRedacted && len(in.Secrets) > 0 {
					remoteSecrets[in.Key] = in.Secrets
				}
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/dashbord-sync/v1/restore":
			var in struct {
				Items []struct {
					Key     string            `json:"key"`
					Data    map[string]any    `json:"data"`
					Secrets map[string]string `json:"secrets"`
				} `json:"items"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			for _, it := range in.Items {
				remoteDB[it.Key] = it.Data
				if len(it.Secrets) > 0 {
					remoteSecrets[it.Key] = it.Secrets
				}
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "restored": len(in.Items)})
		default:
			http.NotFound(w, r)
		}
	}))
	defer up.Close()

	m, h, _ := newTestModule(t)
	v := create(t, h, up.URL)
	if v["sync_path"] != "/dashbord-sync/v1" || v["iframe_bridge"] != true {
		t.Fatalf("expected sync_path & iframe_bridge in view, got: %v", v)
	}

	// 1. Public /sdk/dashbord-embed-sdk.js works under opaque Origin: null without panel session cookies.
	reqSDK := httptest.NewRequest(http.MethodGet, EmbedSDKPath, nil)
	reqSDK.Header.Set("Origin", "null")
	recSDK := httptest.NewRecorder()
	h.ServeHTTP(recSDK, reqSDK)
	if recSDK.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d", EmbedSDKPath, recSDK.Code)
	}
	sdkBody, _ := io.ReadAll(recSDK.Body)
	if !strings.Contains(string(sdkBody), "DashbordEmbed") || recSDK.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("unexpected embed SDK response headers=%v len=%d", recSDK.Header(), len(sdkBody))
	}

	// Also served inside /connectors-embed/{id}/{token}/__dashbord_embed_sdk.js.
	recEmb, embOut := call(t, h, http.MethodPost, "/api/connectors/dynamic/live-tool/embed", nil)
	if recEmb.Code != http.StatusOK {
		t.Fatalf("embed session: %d", recEmb.Code)
	}
	prefix := embOut["prefix"].(string)
	recInFrame, _ := call(t, h, http.MethodGet, prefix+"/__dashbord_embed_sdk.js", nil, "Origin", "null")
	if recInFrame.Code != http.StatusOK || !strings.Contains(recInFrame.Body.String(), "DashbordEmbed") {
		t.Fatalf("in-frame SDK status=%d", recInFrame.Code)
	}

	// 2. Tier 3 ExportAllConnectorData (credentials off vs credentials on).
	ctx := context.Background()
	itemsRedacted, err := m.ExportAllConnectorData(ctx, false)
	if err != nil || len(itemsRedacted) != 1 {
		t.Fatalf("ExportAllConnectorData(false): items=%v err=%v", itemsRedacted, err)
	}
	if !itemsRedacted[0].SecretsRedacted || len(itemsRedacted[0].Secrets) != 0 {
		t.Fatalf("expected redacted secrets when includeCredentials=false: %+v", itemsRedacted[0])
	}
	itemsWithCreds, err := m.ExportAllConnectorData(ctx, true)
	if err != nil || len(itemsWithCreds) != 1 || itemsWithCreds[0].Secrets["api_key"] != "sec-123" {
		t.Fatalf("ExportAllConnectorData(true): items=%+v err=%v", itemsWithCreds, err)
	}

	// 3. ApplyConnectorDataItem + DeleteConnectorDataByEntityID + RestoreConnectorDataItems.
	applied, err := m.ApplyConnectorDataItem(ctx, SyncItem{
		ConnectorID: "live-tool",
		Key:         "msg-2",
		Data:        json.RawMessage(`{"text":"from peer","at":"2026-12-18T11:00:00Z"}`),
	}, false, "0000000000001-0000-devB")
	if err != nil || !applied {
		t.Fatalf("ApplyConnectorDataItem: applied=%v err=%v", applied, err)
	}
	eid2 := DataSyncID("live-tool", "msg-2")
	deleted, err := m.DeleteConnectorDataByEntityID(ctx, eid2, "0000000000002-0000-devB")
	if err != nil || !deleted {
		t.Fatalf("DeleteConnectorDataByEntityID: deleted=%v err=%v", deleted, err)
	}
	mu.Lock()
	_, stillThere := remoteDB["msg-2"]
	mu.Unlock()
	if stillThere {
		t.Fatal("msg-2 should have been deleted upstream")
	}

	n, err := m.RestoreConnectorDataItems(ctx, "live-tool", []SyncItem{
		{ConnectorID: "live-tool", Key: "msg-restored", Data: json.RawMessage(`{"text":"restored"}`)},
	})
	if err != nil || n != 1 {
		t.Fatalf("RestoreConnectorDataItems: n=%d err=%v", n, err)
	}

	// 4. sync-notify records outbox changes.
	recNotify, notifyOut := call(t, h, http.MethodPost, "/api/connectors/dynamic/live-tool/sync-notify", map[string]any{
		"keys": []string{"msg-1", "msg-restored"},
	})
	if recNotify.Code != http.StatusOK || int(notifyOut["recorded"].(float64)) != 2 {
		t.Fatalf("sync-notify: code=%d body=%v", recNotify.Code, notifyOut)
	}
}
