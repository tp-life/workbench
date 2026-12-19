package broker

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/module"
)

func TestBrokerConfusedDeputyCallLocalAndCycleDetection(t *testing.T) {
	enabled := map[string]bool{
		"deploy":    true,
		"bookmarks": true,
		"pomodoro":  true,
		"plugin-a":  true,
		"plugin-b":  true,
	}
	allowExec := false
	hostFSAllowed := false

	b := New(
		func(id string) bool { return enabled[id] },
		func() bool { return allowExec },
		func(hostCap string) error {
			if hostCap == "host.fs" && !hostFSAllowed {
				return errors.New("host.fs restricted")
			}
			return nil
		},
	)

	// DeclareConsumer BEFORE Provide works order-independently.
	b.DeclareConsumer("pomodoro", "bookmarks.quick_save.v1")

	// 1. Compiled-only privileged capability
	_ = b.Provide("deploy", module.CapabilitySpec{
		ID:         "deploy.ensure_caddy.v1",
		Title:      "Configure Caddy",
		Visibility: "compiled_only",
		Effect:     "privileged",
	}, func(_ context.Context, _ Caller, _ json.RawMessage) (any, error) {
		return map[string]bool{"configured": true}, nil
	})

	// Untrusted plugin cannot invoke compiled_only even if it claims a grant.
	_, err := b.Call(context.Background(), Caller{
		ID:     "plugin-a",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:deploy.ensure_caddy.v1", "cap:*"},
	}, "deploy.ensure_caddy.v1", nil)
	if !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected ErrCapabilityDenied for plugin calling compiled_only, got %v", err)
	}

	// Builtin caller is blocked when server profile disallows privileged exec.
	_, err = b.Call(context.Background(), BuiltinCaller("bookmarks"), "deploy.ensure_caddy.v1", nil)
	if !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected server profile gate to block privileged capability, got %v", err)
	}

	allowExec = true
	res, err := b.Call(context.Background(), BuiltinCaller("bookmarks"), "deploy.ensure_caddy.v1", nil)
	if err != nil || res == nil {
		t.Fatalf("expected builtin call to succeed once allowExec=true, got %v", err)
	}

	// 2. RequiredHostCap (Gate 4) + CallLocal zero-copy fast path + order-independent consumer tracking.
	_ = b.ProvideWithLocal(
		"bookmarks",
		module.CapabilitySpec{
			ID:              "bookmarks.quick_save.v1",
			Title:           "Save bookmark",
			Visibility:      "public",
			Effect:          "write",
			RequiredHostCap: "host.fs",
		},
		func(_ context.Context, _ Caller, _ json.RawMessage) (any, error) {
			return "saved-json", nil
		},
		func(_ context.Context, _ Caller, arg any) (any, error) {
			return "saved-local:" + arg.(string), nil
		},
	)

	// Blocked while RequiredHostCap ("host.fs") fails.
	if _, err := b.CallLocal(context.Background(), BuiltinCaller("pomodoro"), "bookmarks.quick_save.v1", "idea"); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected RequiredHostCap gate denial, got %v", err)
	}
	hostFSAllowed = true

	localOut, err := b.CallLocal(context.Background(), BuiltinCaller("pomodoro"), "bookmarks.quick_save.v1", "idea")
	if err != nil || localOut != "saved-local:idea" {
		t.Fatalf("expected CallLocal fast path result, got %v (%v)", localOut, err)
	}

	// Verify consumer topology + call count telemetry.
	caps := b.ListCapabilities()
	var foundQuickSave *CapabilityStatus
	for i := range caps {
		if caps[i].ID == "bookmarks.quick_save.v1" {
			foundQuickSave = &caps[i]
		}
	}
	if foundQuickSave == nil || foundQuickSave.CallCount != 1 || len(foundQuickSave.Consumers) != 1 || foundQuickSave.Consumers[0] != "pomodoro" {
		t.Fatalf("unexpected capability telemetry/consumers: %+v", foundQuickSave)
	}

	// 3. Public capability requires explicit cap:<id> grant for plugins.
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
	if err != nil || got != "saved-json" {
		t.Fatalf("expected granted plugin call to succeed, got %v, %v", got, err)
	}

	// Gate 1: Disabling provider returns BOTH ErrCapabilityUnavailable and module.ErrModuleDisabled.
	enabled["bookmarks"] = false
	_, err = b.Call(context.Background(), BuiltinCaller("pomodoro"), "bookmarks.quick_save.v1", nil)
	if !errors.Is(err, ErrCapabilityUnavailable) || !errors.Is(err, module.ErrModuleDisabled) {
		t.Fatalf("expected ErrCapabilityUnavailable + ErrModuleDisabled when module disabled, got %v", err)
	}

	// 4. Cycle detection: A -> B -> A rejected immediately.
	_ = b.Provide("plugin-a", module.CapabilitySpec{ID: "plugin-a.ping.v1"}, func(ctx context.Context, _ Caller, _ json.RawMessage) (any, error) {
		return b.Call(ctx, BuiltinCaller("plugin-a"), "plugin-b.pong.v1", nil)
	})
	_ = b.Provide("plugin-b", module.CapabilitySpec{ID: "plugin-b.pong.v1"}, func(ctx context.Context, _ Caller, _ json.RawMessage) (any, error) {
		return b.Call(ctx, BuiltinCaller("plugin-b"), "plugin-a.ping.v1", nil)
	})
	_, err = b.Call(context.Background(), BuiltinCaller("shell"), "plugin-a.ping.v1", nil)
	if !errors.Is(err, ErrCapabilityCycle) {
		t.Fatalf("expected ErrCapabilityCycle on A->B->A loop, got %v", err)
	}
}
