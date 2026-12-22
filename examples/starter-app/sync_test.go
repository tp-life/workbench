package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tp-life/workbench/examples/starter-app/modules/bookmarks"
	"github.com/tp-life/workbench/examples/starter-app/modules/pomodoro"
	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

type device struct {
	app *workbench.App
	h   http.Handler
}

func newDevice(t *testing.T, name string, be syncer.Backend) *device {
	t.Helper()
	app, err := workbench.New(workbench.BrandConfig{
		AppID:          "starter-hub",
		AppName:        "StarterHub",
		DefaultAddr:    "127.0.0.1:0",
		DefaultDataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close() })
	bm, err := bookmarks.New(app.Store(), app.Events(), app.Broker())
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Register(bm, pomodoro.New(app.Store())); err != nil {
		t.Fatal(err)
	}
	d := &device{app: app, h: app.BuildHandler()}
	eng := app.Sync()
	eng.BackendOverride = be
	eng.KDFMinIters = 1000

	var cur map[string]any
	d.do(t, http.MethodGet, "/api/sync/settings", nil, &cur)
	mods, _ := cur["modules"].(map[string]any)
	if mods["bookmarks"] != true || mods[syncer.RecordsModule] != true {
		t.Fatalf("default module selection = %v", mods)
	}
	cur["enabled"] = true
	cur["device_name"] = name
	cur["endpoint"] = "https://mock.r2.example"
	cur["bucket"] = "starter"
	cur["access_key"] = "ak"
	cur["secret_key"] = "sk"
	cur["passphrase"] = "correct horse battery"
	d.do(t, http.MethodPut, "/api/sync/settings", cur, nil)
	return d
}

func (d *device) do(t *testing.T, method, path string, body, out any) {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "http://127.0.0.1"+path, rd)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	d.h.ServeHTTP(rec, req)
	if rec.Code >= 300 {
		t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s decode: %v (%s)", method, path, err, rec.Body.String())
		}
	}
}

func (d *device) sync(t *testing.T) syncer.RunReport {
	t.Helper()
	rep, err := d.app.Sync().RunSync(context.Background(), nil)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	return rep
}

func (d *device) bookmarks(t *testing.T) []bookmarks.Item {
	var out struct{ Items []bookmarks.Item }
	d.do(t, http.MethodGet, "/api/bookmarks/", nil, &out)
	return out.Items
}

func pushed(rep syncer.RunReport) int {
	n := 0
	for _, m := range rep.Modules {
		n += m.Pushed
	}
	return n
}

func TestStarterAppTwoDeviceSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a := newDevice(t, "Device-A", be)
	b := newDevice(t, "Device-B", be)

	var modResp struct {
		Modules []syncer.ModuleMeta `json:"modules"`
	}
	a.do(t, http.MethodGet, "/api/sync/modules", nil, &modResp)
	ids := map[string]bool{}
	for _, m := range modResp.Modules {
		ids[m.ID] = true
	}
	if !ids["bookmarks"] || !ids[syncer.RecordsModule] {
		t.Fatalf("/api/sync/modules = %+v", modResp.Modules)
	}

	// A creates a bookmark and a structured record (pomodoro session); B pulls both.
	var item bookmarks.Item
	a.do(t, http.MethodPost, "/api/bookmarks/", map[string]any{"title": "Kernel sync", "url": "https://example.com"}, &item)
	if _, err := a.app.Store().PutModuleRecord(store.ModuleRecordInput{
		ModuleID: "pomodoro", Collection: "sessions", ID: "s1",
		Data: json.RawMessage(`{"minutes":25,"label":"write tests"}`),
	}, false); err != nil {
		t.Fatal(err)
	}
	if rep := a.sync(t); rep.Modules["bookmarks"].Pushed != 1 || rep.Modules[syncer.RecordsModule].Pushed != 1 {
		t.Fatalf("A first sync = %+v", rep.Modules)
	}
	b.sync(t)
	got := b.bookmarks(t)
	if len(got) != 1 || got[0].UID != item.UID || got[0].Title != "Kernel sync" {
		t.Fatalf("B bookmarks = %+v", got)
	}
	rec, err := b.app.Store().GetModuleRecord("pomodoro", "sessions", "s1", false)
	if err != nil || recordDoc(rec)["label"] != "write tests" {
		t.Fatalf("B record = %+v err=%v", rec, err)
	}

	// Converged: a second round on both devices pushes nothing (no re-emit).
	if n := pushed(b.sync(t)); n != 0 {
		t.Fatalf("B second sync pushed %d", n)
	}
	if n := pushed(a.sync(t)); n != 0 {
		t.Fatalf("A second sync pushed %d", n)
	}

	// Offline edits to different fields of the same record merge; B stars the bookmark.
	if _, err := a.app.Store().PutModuleRecord(store.ModuleRecordInput{
		ModuleID: "pomodoro", Collection: "sessions", ID: "s1",
		Data: json.RawMessage(`{"minutes":50,"label":"write tests"}`),
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := b.app.Store().PutModuleRecord(store.ModuleRecordInput{
		ModuleID: "pomodoro", Collection: "sessions", ID: "s1",
		Data: json.RawMessage(`{"minutes":25,"label":"review"}`),
	}, false); err != nil {
		t.Fatal(err)
	}
	b.do(t, http.MethodPatch, "/api/bookmarks/"+itoa(got[0].ID)+"/star", nil, nil)
	a.sync(t)
	b.sync(t)
	a.sync(t)
	for _, d := range []*device{a, b} {
		r, err := d.app.Store().GetModuleRecord("pomodoro", "sessions", "s1", false)
		if err != nil || toInt(recordDoc(r)["minutes"]) != 50 || recordDoc(r)["label"] != "review" {
			t.Fatalf("merged record = %+v err=%v", r, err)
		}
	}
	if items := a.bookmarks(t); len(items) != 1 || !items[0].Starred {
		t.Fatalf("A bookmarks after star = %+v", items)
	}

	// Deletion propagates as a tombstone.
	aItems := a.bookmarks(t)
	a.do(t, http.MethodDelete, "/api/bookmarks/"+itoa(aItems[0].ID), nil, nil)
	a.sync(t)
	b.sync(t)
	if items := b.bookmarks(t); len(items) != 0 {
		t.Fatalf("B bookmarks after delete = %+v", items)
	}
	if n := pushed(b.sync(t)) + pushed(a.sync(t)); n != 0 {
		t.Fatalf("final round pushed %d", n)
	}
}

func itoa(n int64) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}

func toInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	}
	return -1
}

func recordDoc(r *store.ModuleRecord) map[string]any {
	doc := map[string]any{}
	if r != nil {
		_ = json.Unmarshal(r.Data, &doc)
	}
	return doc
}
