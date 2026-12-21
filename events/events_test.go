package events

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBusDeliversIsolatesFailuresAndLogs(t *testing.T) {
	b := New()
	got := make(chan string, 3)
	b.Subscribe("demo.created", "ok", func(ctx context.Context, ev Event) (string, error) {
		got <- ev.Payload.(string)
		return "done", nil
	})
	b.Subscribe("demo.created", "fails", func(context.Context, Event) (string, error) {
		return "", errors.New("boom")
	})
	b.Subscribe("demo.created", "panics", func(context.Context, Event) (string, error) {
		panic("bad subscriber")
	})
	b.Subscribe("demo.other", "other", func(context.Context, Event) (string, error) {
		t.Error("unrelated subscriber must not be called")
		return "", nil
	})

	b.Publish(Event{Type: "demo.created", Source: "demo", Summary: "created", Payload: "v1"})
	b.Wait()

	if d := <-got; d != "v1" {
		t.Fatalf("payload = %q", d)
	}
	dl := b.Log()
	if len(dl) != 3 {
		t.Fatalf("expected 3 deliveries, got %+v", dl)
	}
	states := map[string]bool{}
	for _, d := range dl {
		states[d.Subscriber] = d.OK
	}
	if !states["ok"] || states["fails"] || states["panics"] {
		t.Fatalf("delivery states wrong: %+v", dl)
	}
	var nilBus *Bus
	nilBus.Publish(Event{Type: "demo.created"}) // must not panic
}

func TestTapAndOnDelivery(t *testing.T) {
	b := New()
	var tapped []string
	b.Tap(func(ev Event) { tapped = append(tapped, ev.Type) })
	got := make(chan Delivery, 1)
	b.OnDelivery(func(d Delivery) { got <- d })
	b.Subscribe("b", "sub", func(ctx context.Context, ev Event) (string, error) { return "done", nil })

	b.Publish(Event{Type: "a"})
	b.Publish(Event{Type: "b", Source: "src"})
	if len(tapped) != 2 || tapped[0] != "a" || tapped[1] != "b" {
		t.Fatalf("tapped = %v", tapped)
	}
	select {
	case d := <-got:
		if d.Subscriber != "sub" || !d.OK || d.Message != "done" || d.Source != "src" {
			t.Fatalf("delivery = %+v", d)
		}
	case <-time.After(time.Second):
		t.Fatal("no delivery callback")
	}
}

func TestTaskEventSeverity(t *testing.T) {
	cases := map[string]string{"success": SeverityOK, "cancelled": SeverityWarn, "error": SeverityError}
	for status, sev := range cases {
		ev := TaskEvent(Task{ID: "x", Title: "T", Status: status, Message: "m"}, false)
		if ev.Type != TypeTaskFinished || ev.Severity != sev || ev.Detail != "m" {
			t.Errorf("%s: %+v", status, ev)
		}
	}
	if ev := TaskEvent(Task{Status: "running"}, true); ev.Type != TypeTaskStarted {
		t.Errorf("started: %+v", ev)
	}
	if ev := TaskEvent(Task{Status: "running"}, false); ev.Type != TypeTaskProgress {
		t.Errorf("progress: %+v", ev)
	}
}

func TestServeSSEAndReplay(t *testing.T) {
	b := New()
	b.Publish(Event{Type: "one", Source: "s"})
	b.Publish(Event{Type: "two", Source: "s"})

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/events/stream", nil).WithContext(ctx)
	req.Header.Set("Last-Event-ID", "1")
	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		b.ServeSSE(rec, req)
	}()

	time.Sleep(30 * time.Millisecond)
	b.Publish(Event{Type: "three", Source: "s"})
	time.Sleep(30 * time.Millisecond)
	cancel()
	<-done

	body := rec.Body.String()
	if !strings.Contains(body, `"type":"hello"`) {
		t.Fatalf("missing hello frame: %s", body)
	}
	if strings.Contains(body, `"type":"one"`) {
		t.Fatalf("should not replay seq<=Last-Event-ID: %s", body)
	}
	if !strings.Contains(body, `"type":"two"`) || !strings.Contains(body, `"type":"three"`) {
		t.Fatalf("missing replayed/live events: %s", body)
	}
	b.Close()
}
