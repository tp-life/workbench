package moduletest

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/broker"
)

func TestNewHostDegradesWithoutProviders(t *testing.T) {
	_, h := NewHost(t, "solo")
	if h.ModuleID() != "solo" || h.Broker() == nil || h.Bus() == nil || h.Store() == nil {
		t.Fatal("host context incomplete")
	}
	_, err := broker.Invoke[struct{}, struct{}](context.Background(), h.Broker(), "solo", "absent.thing.v1", struct{}{})
	if !broker.IsUnavailable(err) {
		t.Fatalf("want unavailable, got %v", err)
	}
}

func TestGoldenJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.req.json")
	t.Setenv(UpdateGoldenEnv, "1")
	GoldenJSON(t, path, map[string]any{"title": "a"})
	t.Setenv(UpdateGoldenEnv, "")
	GoldenJSON(t, path, map[string]any{"title": "a"})
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
