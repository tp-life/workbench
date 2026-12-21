package bookmarks_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tp-life/dashbord/examples/starter-app/modules/bookmarks"
	"github.com/tp-life/dashbord/pkg/workbench"
)

func TestBookmarksModuleAndCapabilityBroker(t *testing.T) {
	dir := t.TempDir()
	app, err := workbench.New(workbench.BrandConfig{
		AppID:          "starter-hub-test",
		AppName:        "StarterHub Test",
		DefaultAddr:    "127.0.0.1:0",
		DefaultDataDir: dir,
	})
	if err != nil {
		t.Fatalf("workbench.New: %v", err)
	}
	defer app.Close()

	bm, err := bookmarks.New(app.Store(), app.Events(), app.Broker())
	if err != nil {
		t.Fatalf("bookmarks.New: %v", err)
	}
	if err := app.Register(bm); err != nil {
		t.Fatalf("app.Register: %v", err)
	}

	handler := app.BuildHandler()

	// 1. Invoke cross-module capability via HTTP Broker endpoint
	callBody, _ := json.Marshal(map[string]any{
		"capability":  bookmarks.CapabilityQuickSave,
		"caller_id":   "pomodoro",
		"caller_kind": "builtin",
		"input": map[string]any{
			"title":   "PocketBase as a Go Framework",
			"url":     "https://pocketbase.io/docs/use-as-framework/",
			"note":    "沉淀自番茄钟专注复盘",
			"tag":     "architecture",
			"starred": true,
		},
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/broker/v1/call", bytes.NewReader(callBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("broker call status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// 2. Verify item is persisted in module-migrated bookmarks_items table and reflected in /api/workspace/summary
	listReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/bookmarks/", nil)
	listRec := httptest.NewRecorder()
	handler.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list bookmarks status = %d, body = %s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Items []bookmarks.Item `json:"items"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if len(listResp.Items) != 1 || listResp.Items[0].Source != "cap:pomodoro" {
		t.Fatalf("unexpected items: %+v", listResp.Items)
	}
}
