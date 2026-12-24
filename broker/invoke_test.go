package broker

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/module"
)

type createReq struct {
	Title    string `json:"title"`
	Markdown string `json:"markdown"`
}

type createRes struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

var createV1 = Cap[createReq, createRes]("pages.create.v1")

func newTestBroker(enabled map[string]bool) *Broker {
	return New(func(id string) bool {
		v, ok := enabled[id]
		return !ok || v
	}, func() bool { return true })
}

func TestInvokeTypedLocalAndJSON(t *testing.T) {
	b := newTestBroker(nil)
	var gotCaller string
	if err := createV1.Provide(b, "pages", module.CapabilitySpec{Title: "create", Effect: "write"}, func(_ context.Context, c Caller, req createReq) (createRes, error) {
		gotCaller = c.ID
		return createRes{ID: "p1", Title: req.Title}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if !createV1.Available(b) || !Available(b, "pages.create.v1") {
		t.Fatal("capability should be available")
	}

	res, err := createV1.Invoke(context.Background(), b, "reader", createReq{Title: "hello"})
	if err != nil || res.ID != "p1" || res.Title != "hello" || gotCaller != "reader" {
		t.Fatalf("typed invoke: %+v %v caller=%q", res, err, gotCaller)
	}

	// A consumer using its own (structurally compatible) types goes through JSON.
	type myReq struct {
		Title string `json:"title"`
	}
	type myRes struct {
		ID string `json:"id"`
	}
	r2, err := Invoke[myReq, myRes](context.Background(), b, "reader", "pages.create.v1", myReq{Title: "x"})
	if err != nil || r2.ID != "p1" {
		t.Fatalf("cross-type invoke: %+v %v", r2, err)
	}

	// The HTTP / plugin path still decodes JSON.
	val, err := b.Call(context.Background(), BuiltinCaller("shell"), "pages.create.v1", json.RawMessage(`{"title":"j"}`))
	if err != nil || val.(createRes).Title != "j" {
		t.Fatalf("json call: %+v %v", val, err)
	}

	caps := b.ListCapabilities()
	if len(caps) != 1 || len(caps[0].Consumers) != 1 || caps[0].Consumers[0] != "reader" {
		t.Fatalf("consumer topology: %+v", caps)
	}
}

func TestInvokeLegacyProvider(t *testing.T) {
	b := newTestBroker(nil)
	_ = b.Provide("pages", module.CapabilitySpec{ID: "pages.count.v1", Title: "count"}, func(_ context.Context, _ Caller, in json.RawMessage) (any, error) {
		var req struct{ N int }
		_ = json.Unmarshal(in, &req)
		return map[string]int{"n": req.N * 2}, nil
	})
	out, err := Invoke[map[string]int, struct {
		N int `json:"n"`
	}](context.Background(), b, "reader", "pages.count.v1", map[string]int{"N": 21})
	if err != nil || out.N != 42 {
		t.Fatalf("legacy invoke: %+v %v", out, err)
	}
	if err := InvokeVoid(context.Background(), b, "reader", "pages.count.v1", map[string]int{}); err != nil {
		t.Fatal(err)
	}
}

func TestInvokeDegradesWhenUnavailable(t *testing.T) {
	enabled := map[string]bool{}
	b := newTestBroker(enabled)

	// Not registered.
	if _, err := createV1.Invoke(context.Background(), b, "reader", createReq{}); !IsUnavailable(err) {
		t.Fatalf("unregistered: want unavailable, got %v", err)
	}
	if createV1.Available(b) {
		t.Fatal("unregistered capability reported available")
	}

	_ = createV1.Provide(b, "pages", module.CapabilitySpec{}, func(context.Context, Caller, createReq) (createRes, error) {
		return createRes{ID: "x"}, nil
	})
	// Provider switched off on this device (Gate 1).
	enabled["pages"] = false
	if createV1.Available(b) {
		t.Fatal("disabled provider reported available")
	}
	if _, err := createV1.Invoke(context.Background(), b, "reader", createReq{}); !IsUnavailable(err) || !errors.Is(err, module.ErrModuleDisabled) {
		t.Fatalf("disabled provider: want unavailable, got %v", err)
	}
	// Caller switched off.
	enabled["pages"], enabled["reader"] = true, false
	if _, err := createV1.Invoke(context.Background(), b, "reader", createReq{}); !IsUnavailable(err) {
		t.Fatalf("disabled caller: want unavailable, got %v", err)
	}
	// Nil broker.
	if _, err := createV1.Invoke(context.Background(), nil, "reader", createReq{}); !IsUnavailable(err) {
		t.Fatalf("nil broker: %v", err)
	}
}

func TestInvokeTypedIsolation(t *testing.T) {
	b := newTestBroker(nil)
	boom := Cap[struct{}, struct{}]("pages.boom.v1")
	_ = boom.Provide(b, "pages", module.CapabilitySpec{}, func(context.Context, Caller, struct{}) (struct{}, error) {
		panic("bad")
	})
	if _, err := boom.Invoke(context.Background(), b, "reader", struct{}{}); err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("panic not isolated: %v", err)
	}

	slow := Cap[struct{}, struct{}]("pages.slow.v1")
	_ = slow.Provide(b, "pages", module.CapabilitySpec{}, func(ctx context.Context, _ Caller, _ struct{}) (struct{}, error) {
		<-ctx.Done()
		time.Sleep(10 * time.Millisecond)
		return struct{}{}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := slow.Invoke(ctx, b, "reader", struct{}{}); !errors.Is(err, ErrCapabilityTimeout) {
		t.Fatalf("timeout: %v", err)
	}
}

func TestInvokeCycleGuard(t *testing.T) {
	b := newTestBroker(nil)
	ping := Cap[int, int]("a.ping.v1")
	pong := Cap[int, int]("b.pong.v1")
	_ = ping.Provide(b, "a", module.CapabilitySpec{}, func(ctx context.Context, _ Caller, n int) (int, error) {
		return pong.Invoke(ctx, b, "a", n+1)
	})
	_ = pong.Provide(b, "b", module.CapabilitySpec{}, func(ctx context.Context, _ Caller, n int) (int, error) {
		return ping.Invoke(ctx, b, "b", n+1)
	})
	if _, err := ping.Invoke(context.Background(), b, "c", 0); !errors.Is(err, ErrCapabilityCycle) {
		t.Fatalf("want cycle error, got %v", err)
	}
}

func TestProvideRejectsMismatchedSpec(t *testing.T) {
	b := newTestBroker(nil)
	err := createV1.Provide(b, "pages", module.CapabilitySpec{ID: "pages.other.v1"}, func(context.Context, Caller, createReq) (createRes, error) {
		return createRes{}, nil
	})
	if err == nil {
		t.Fatal("mismatched spec id accepted")
	}
}

type calItem struct {
	Title string `json:"title"`
}

var calendarItems = Ext[string, []calItem]("planner.calendar_items.v1")

func TestCollectExtensions(t *testing.T) {
	enabled := map[string]bool{}
	b := newTestBroker(enabled)

	// Contributions may arrive before the point is declared (order independence).
	_ = calendarItems.Contribute(b, "tasks", func(_ context.Context, _ Caller, day string) ([]calItem, error) {
		return []calItem{{Title: "task " + day}}, nil
	})
	if _, err := calendarItems.Collect(context.Background(), b, "planner", "mon"); !IsUnavailable(err) {
		t.Fatalf("undeclared point: %v", err)
	}
	if err := calendarItems.Declare(b, "planner", ExtensionSpec{Title: "日历条目"}); err != nil {
		t.Fatal(err)
	}
	_ = calendarItems.Contribute(b, "quotes", func(context.Context, Caller, string) ([]calItem, error) {
		return nil, errors.New("offline")
	})
	_ = calendarItems.Contribute(b, "crashy", func(context.Context, Caller, string) ([]calItem, error) {
		panic("bad")
	})
	// A JSON contributor (e.g. a plugin bridge).
	_ = b.ContributeExtension("bridge", calendarItems.ID, func(_ context.Context, _ Caller, in json.RawMessage) (any, error) {
		var day string
		_ = json.Unmarshal(in, &day)
		return []map[string]string{{"title": "bridge " + day}}, nil
	})
	enabled["off"] = false
	_ = calendarItems.Contribute(b, "off", func(context.Context, Caller, string) ([]calItem, error) {
		t.Error("disabled contributor was called")
		return nil, nil
	})

	res, err := calendarItems.Collect(context.Background(), b, "planner", "mon")
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, r := range res {
		ids = append(ids, r.ContributorID)
	}
	if strings.Join(ids, ",") != "bridge,crashy,quotes,tasks" {
		t.Fatalf("contributors: %v", ids)
	}
	if res[0].Err != nil || res[0].Value[0].Title != "bridge mon" {
		t.Fatalf("bridge: %+v", res[0])
	}
	if res[1].Err == nil || res[2].Err == nil {
		t.Fatalf("failures not isolated: %+v %+v", res[1], res[2])
	}
	if res[3].Err != nil || res[3].Value[0].Title != "task mon" {
		t.Fatalf("tasks: %+v", res[3])
	}

	// Owner switched off → the whole point is unavailable.
	enabled["planner"] = false
	if _, err := calendarItems.Collect(context.Background(), b, "planner", "mon"); !IsUnavailable(err) {
		t.Fatalf("disabled owner: %v", err)
	}

	pts := b.ListExtensionPoints()
	if len(pts) != 1 || !pts[0].Registered || pts[0].OwnerAvailable || len(pts[0].Contributors) != 5 {
		t.Fatalf("topology: %+v", pts)
	}
}

func TestExtensionDanglingContribution(t *testing.T) {
	b := newTestBroker(nil)
	_ = b.ContributeExtension("x", "nobody.items.v1", func(context.Context, Caller, json.RawMessage) (any, error) { return nil, nil })
	pts := b.ListExtensionPoints()
	if len(pts) != 1 || pts[0].Registered {
		t.Fatalf("dangling contribution should be listed unregistered: %+v", pts)
	}
	if err := b.RegisterExtensionPoint("x", ExtensionSpec{ID: "bad id"}); err == nil {
		t.Fatal("invalid extension id accepted")
	}
}
