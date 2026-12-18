package broker

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/module"
)

func TestBrokerConfusedDeputyAndCycleDetection(t *testing.T) {
	enabled := map[string]bool{"deploy": true, "bookmarks": true, "plugin-a": true, "plugin-b": true}
	allowExec := false

	b := New(func(id string) bool { return enabled[id] }, func() bool { return allowExec })

	// 1. Compiled-only privileged capability
	_ = b.Provide("deploy", module.CapabilitySpec{
		ID:         "deploy.ensure_caddy.v1",
		Title:      "Configure Caddy",
		Visibility: "compiled_only",
		Effect:     "privileged",
	}, func(ctx context.Context, caller Caller, input json.RawMessage) (any, error) {
		return map[string]bool{"configured": true}, nil
	})

	// Untrusted plugin cannot invoke compiled_only even if it claims a grant.
	_, err := b.Call(context.Background(), Caller{
		ID:     "plugin-a",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:deploy.ensure_caddy.v1"},
	}, "deploy.ensure_caddy.v1", nil)
	if !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected ErrCapabilityDenied for plugin calling compiled_only, got %v", err)
	}

	// Builtin caller is still blocked when server profile disallows privileged exec!
	_, err = b.Call(context.Background(), Caller{
		ID:       "bookmarks",
		Kind:     module.KindBuiltin,
		Internal: true,
	}, "deploy.ensure_caddy.v1", nil)
	if !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected server profile gate to block privileged capability, got %v", err)
	}

	allowExec = true
	res, err := b.Call(context.Background(), Caller{
		ID:       "bookmarks",
		Kind:     module.KindBuiltin,
		Internal: true,
	}, "deploy.ensure_caddy.v1", nil)
	if err != nil || res == nil {
		t.Fatalf("expected builtin call to succeed once allowExec=true, got %v", err)
	}

	// 2. Public capability requires explicit cap:<id> grant for plugins.
	_ = b.Provide("bookmarks", module.CapabilitySpec{
		ID:         "bookmarks.quick_save.v1",
		Title:      "Save bookmark",
		Visibility: "public",
		Effect:     "write",
	}, func(ctx context.Context, caller Caller, input json.RawMessage) (any, error) {
		return "saved-id-1", nil
	})

	_, err = b.Call(context.Background(), Caller{
		ID:     "plugin-a",
		Kind:   module.KindPlugin,
		Grants: []string{},
	}, "bookmarks.quick_save.v1", nil)
	if !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected missing grant denial, got %v", err)
	}

	got, err := b.Call(context.Background(), Caller{
		ID:     "plugin-a",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:bookmarks.quick_save.v1"},
	}, "bookmarks.quick_save.v1", nil)
	if err != nil || got != "saved-id-1" {
		t.Fatalf("expected granted plugin call to succeed, got %v, %v", got, err)
	}

	// Disabling provider immediately returns ErrCapabilityUnavailable.
	enabled["bookmarks"] = false
	_, err = b.Call(context.Background(), Caller{
		ID:     "plugin-a",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:bookmarks.quick_save.v1"},
	}, "bookmarks.quick_save.v1", nil)
	if !errors.Is(err, ErrCapabilityUnavailable) {
		t.Fatalf("expected ErrCapabilityUnavailable when module disabled, got %v", err)
	}

	// 3. Cycle detection: A -> B -> A rejected immediately.
	_ = b.Provide("plugin-a", module.CapabilitySpec{ID: "plugin-a.ping.v1"}, func(ctx context.Context, c Caller, in json.RawMessage) (any, error) {
		return b.Call(ctx, Caller{ID: "plugin-a", Internal: true}, "plugin-b.pong.v1", nil)
	})
	_ = b.Provide("plugin-b", module.CapabilitySpec{ID: "plugin-b.pong.v1"}, func(ctx context.Context, c Caller, in json.RawMessage) (any, error) {
		return b.Call(ctx, Caller{ID: "plugin-b", Internal: true}, "plugin-a.ping.v1", nil)
	})
	_, err = b.Call(context.Background(), Caller{ID: "shell", Internal: true}, "plugin-a.ping.v1", nil)
	if !errors.Is(err, ErrCapabilityCycle) {
		t.Fatalf("expected ErrCapabilityCycle on A->B->A loop, got %v", err)
	}
}
