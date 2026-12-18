package workbench

import (
	"path/filepath"
	"testing"
)

func TestBrandResolveIsolation(t *testing.T) {
	envMap := map[string]string{
		"CREATOR_HUB_ADDR":       "127.0.0.1:9700",
		"CREATOR_HUB_PROFILE":    "server",
		"CREATOR_HUB_ALLOW_EXEC": "1",
	}
	getenv := func(k string) string { return envMap[k] }
	home := func() (string, error) { return "/Users/tester", nil }

	dash, err := (BrandConfig{
		AppID:   "dashbord",
		AppName: "Dashbord",
	}).ResolveWithEnv(getenv, home)
	if err != nil {
		t.Fatalf("resolve dashbord: %v", err)
	}

	creator, err := (BrandConfig{
		AppID:        "creator-hub",
		AppName:      "CreatorHub",
		PrimaryColor: "#0d9488",
	}).ResolveWithEnv(getenv, home)
	if err != nil {
		t.Fatalf("resolve creator-hub: %v", err)
	}

	if dash.DataDir == creator.DataDir {
		t.Fatalf("expected isolated DataDir, both got %s", dash.DataDir)
	}
	if dash.DataDir != filepath.Join("/Users/tester", ".dashbord") {
		t.Fatalf("unexpected dashbord DataDir: %s", dash.DataDir)
	}
	if creator.DataDir != filepath.Join("/Users/tester", ".creator-hub") {
		t.Fatalf("unexpected creator DataDir: %s", creator.DataDir)
	}
	if dash.SessionCookie == creator.SessionCookie {
		t.Fatalf("expected distinct session cookies, got %s", dash.SessionCookie)
	}
	if creator.SessionCookie != "creator_hub_session" {
		t.Fatalf("unexpected session cookie: %s", creator.SessionCookie)
	}
	if creator.StoragePrefix != "creator-hub:" {
		t.Fatalf("unexpected storage prefix: %s", creator.StoragePrefix)
	}
	if creator.SyncPrefix != "creator-hub/" {
		t.Fatalf("unexpected sync prefix: %s", creator.SyncPrefix)
	}
	if creator.ListenAddr != "127.0.0.1:9700" {
		t.Fatalf("expected env override listen addr, got %s", creator.ListenAddr)
	}
	if !creator.IsServer() || !creator.AllowExec || !creator.RequireAuth() {
		t.Fatalf("expected server profile + allowExec + requireAuth on creator")
	}
	if dash.IsServer() || dash.RequireAuth() {
		t.Fatalf("expected desktop loopback defaults on dashbord")
	}
}

func TestBrandRejectsInvalidAppID(t *testing.T) {
	bad := []string{"", "A", "UpperCase", "../escape", "a", "bad_underscore"}
	for _, id := range bad {
		_, err := (BrandConfig{AppID: id}).ResolveWithEnv(
			func(string) string { return "" },
			func() (string, error) { return "/tmp", nil },
		)
		if err == nil {
			t.Errorf("expected error for invalid app_id %q", id)
		}
	}
}
