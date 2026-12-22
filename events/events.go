// Package events provides a business-agnostic asynchronous event bus and SSE stream hub for the
// Workbench Host Kernel. Modules publish arbitrary domain events (e.g. "<module>.changed" or
// activity notifications) without coupling to one another.
package events

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	TypeTaskStarted       = "task.started"
	TypeTaskProgress      = "task.progress"
	TypeTaskFinished      = "task.finished"
	TypePluginsChanged    = "plugins.changed"
	TypePluginsKVChanged  = "plugins.kv_changed"
	TypeModuleDataChanged = "module_data.changed"
	TypePluginNotify      = "plugin.notify"
	TypePluginActivity    = "plugin.activity"
	TypeConnectorsChanged = "connectors.changed"
	TypeConnectorStatus   = "connector.status"
	TypeFeaturesChanged   = "features.changed"
	TypeSyncStatus        = "sync.status"
	TypeSyncConflict      = "sync.conflict"
	TypeSyncPending       = "sync.pending"
	TypeSyncModuleChanged = "sync.module_changed" // Payload: {"module": "<sync module id>"}
)

const (
	SeverityInfo  = "info"
	SeverityOK    = "ok"
	SeverityWarn  = "warn"
	SeverityError = "error"
)

type Link struct {
	Module string `json:"module"`
	Tab    string `json:"tab,omitempty"`
	Ref    string `json:"ref,omitempty"`
}

// Task describes a background task lifecycle event for the task tray. It never carries logs or credentials.
type Task struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`   // generic background task category (e.g. clone, build, script, sync)
	Module     string     `json:"module"` // module that owns the task
	Title      string     `json:"title"`
	Status     string     `json:"status"` // running | success | error | cancelled
	Stage      string     `json:"stage,omitempty"`
	Message    string     `json:"message,omitempty"`
	Link       *Link      `json:"link,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// TaskEvent builds the standardized event for a background task lifecycle transition.
func TaskEvent(t Task, started bool) Event {
	ev := Event{Source: t.Module, Payload: t, Link: t.Link}
	switch {
	case started:
		ev.Type, ev.Severity, ev.Summary = TypeTaskStarted, SeverityInfo, t.Title+" 已开始"
	case t.Status == "running":
		ev.Type, ev.Severity, ev.Summary = TypeTaskProgress, SeverityInfo, t.Title
	default:
		ev.Type = TypeTaskFinished
		switch t.Status {
		case "success":
			ev.Severity, ev.Summary = SeverityOK, t.Title+" 已完成"
		case "cancelled":
			ev.Severity, ev.Summary = SeverityWarn, t.Title+" 已中止"
		default:
			ev.Severity, ev.Summary = SeverityError, t.Title+" 失败"
		}
		ev.Detail = t.Message
	}
	return ev
}

type Event struct {
	Seq      int64     `json:"seq,omitempty"`
	Type     string    `json:"type"`
	Source   string    `json:"source"`
	Summary  string    `json:"summary,omitempty"`
	Detail   string    `json:"detail,omitempty"`
	Severity string    `json:"severity,omitempty"`
	Link     *Link     `json:"link,omitempty"`
	Payload  any       `json:"payload,omitempty"`
	Persist  bool      `json:"-"` // when true, persisted to the activity feed by the kernel hub
	At       time.Time `json:"at"`
}

type Handler func(ctx context.Context, ev Event) (string, error)

// Delivery is one subscriber handler invocation recorded in the bus delivery log.
type Delivery struct {
	At         time.Time `json:"at"`
	Type       string    `json:"type"`
	Source     string    `json:"source"`
	Summary    string    `json:"summary"`
	Subscriber string    `json:"subscriber"`
	OK         bool      `json:"ok"`
	Message    string    `json:"message"`
	Duration   string    `json:"duration"`
}

type subscription struct {
	name    string
	handler Handler
}

const (
	ringCapacity   = 256
	maxDeliveryLog = 200
	handlerTimeout = 2 * time.Minute
)

type Bus struct {
	seq        atomic.Int64
	mu         sync.RWMutex
	subs       map[string][]subscription
	taps       []func(Event)
	deliveryFn []func(Delivery)
	log        []Delivery
	ring       []Event
	clients    map[chan Event]struct{}
	closed     bool
	wg         sync.WaitGroup
}

func New() *Bus {
	return &Bus{
		subs:    make(map[string][]subscription),
		clients: make(map[chan Event]struct{}),
	}
}

func (b *Bus) Tap(fn func(Event)) {
	b.mu.Lock()
	b.taps = append(b.taps, fn)
	b.mu.Unlock()
}

// OnDelivery registers fn to observe every recorded subscriber delivery.
// It is called from the delivering goroutine and must not block.
func (b *Bus) OnDelivery(fn func(Delivery)) {
	b.mu.Lock()
	b.deliveryFn = append(b.deliveryFn, fn)
	b.mu.Unlock()
}

func (b *Bus) Subscribe(eventType, subscriber string, h Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subs[eventType] = append(b.subs[eventType], subscription{name: subscriber, handler: h})
}

func (b *Bus) Publish(ev Event) {
	if b == nil {
		return
	}
	if ev.At.IsZero() {
		ev.At = time.Now().UTC()
	}
	ev.Seq = b.seq.Add(1)

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.ring = append(b.ring, ev)
	if len(b.ring) > ringCapacity {
		b.ring = append([]Event(nil), b.ring[len(b.ring)-ringCapacity:]...)
	}
	subs := append([]subscription(nil), b.subs[ev.Type]...)
	taps := append([]func(Event){}, b.taps...)
	for ch := range b.clients {
		select {
		case ch <- ev:
		default:
		}
	}
	b.mu.Unlock()

	for _, tap := range taps {
		tap(ev)
	}
	for _, s := range subs {
		b.wg.Add(1)
		go b.deliver(ev, s)
	}
}

func (b *Bus) deliver(ev Event, s subscription) {
	defer b.wg.Done()
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), handlerTimeout)
	defer cancel()

	var msg string
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("订阅方异常: %v", r)
			}
		}()
		msg, err = s.handler(ctx, ev)
	}()

	d := Delivery{
		At:         start,
		Type:       ev.Type,
		Source:     ev.Source,
		Summary:    ev.Summary,
		Subscriber: s.name,
		OK:         err == nil,
		Message:    msg,
		Duration:   time.Since(start).Round(time.Millisecond).String(),
	}
	if err != nil {
		d.Message = err.Error()
		log.Printf("[workbench/events] %s -> %s error: %v", ev.Type, s.name, err)
	}
	b.mu.Lock()
	b.log = append(b.log, d)
	if len(b.log) > maxDeliveryLog {
		b.log = append([]Delivery(nil), b.log[len(b.log)-maxDeliveryLog:]...)
	}
	fns := append([]func(Delivery){}, b.deliveryFn...)
	b.mu.Unlock()
	for _, fn := range fns {
		fn(d)
	}
}

// Log returns recorded subscriber deliveries, newest first.
func (b *Bus) Log() []Delivery {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Delivery, len(b.log))
	for i, d := range b.log {
		out[len(b.log)-1-i] = d
	}
	return out
}

// Wait blocks until all in-flight subscriber deliveries finish.
func (b *Bus) Wait() { b.wg.Wait() }

// ServeSSE streams real-time events over /api/events/stream with Last-Event-ID replay.
func (b *Bus) ServeSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := make(chan Event, 64)
	var replay []Event
	lastID, _ := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.clients[ch] = struct{}{}
	if lastID > 0 {
		for _, item := range b.ring {
			if item.Seq > lastID {
				replay = append(replay, item)
			}
		}
	}
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.clients, ch)
		b.mu.Unlock()
	}()

	_, _ = fmt.Fprintf(w, "data: {\"type\":\"hello\"}\n\n")
	flusher.Flush()

	writeEv := func(ev Event) bool {
		raw, err := json.Marshal(ev)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", ev.Seq, raw); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	for _, ev := range replay {
		if !writeEv(ev) {
			return
		}
	}

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-ch:
			if !open || !writeEv(ev) {
				return
			}
		case <-ticker.C:
			if _, err := fmt.Fprintf(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (b *Bus) Close() {
	b.mu.Lock()
	if !b.closed {
		b.closed = true
		for ch := range b.clients {
			close(ch)
			delete(b.clients, ch)
		}
	}
	b.mu.Unlock()
	b.wg.Wait()
}

// PluginChange is the payload of plugins.changed / plugins.kv_changed / module_data.changed /
// connectors.changed. An empty ID means "every item may have changed" (e.g. after a sync pull).
type PluginChange struct {
	ID          string   `json:"id,omitempty"`
	Keys        []string `json:"keys,omitempty"`
	Source      string   `json:"source,omitempty"` // local | sync
	Origin      string   `json:"origin,omitempty"` // browser tab that made the change
	ReloadNonce int64    `json:"reload_nonce,omitempty"`
	// Popup asks the browser to raise a toast (plugin.notify).
	Popup bool `json:"popup,omitempty"`
}

// ConnectorStatus is published (connector.status) when a connector's health state changes.
type ConnectorStatus struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Prev    string `json:"prev,omitempty"`
	Message string `json:"message,omitempty"`
}
