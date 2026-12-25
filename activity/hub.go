package activity

import (
	"log"
	"sort"
	"sync"
	"time"

	"github.com/tp-life/workbench/events"
)

const (
	retention        = 30 * 24 * time.Hour
	maxRows          = 5000
	pruneInterval    = time.Hour
	progressInterval = time.Second      // per-task throttle for task.progress
	finishedTaskTTL  = 10 * time.Minute // finished tasks stay in the tray this long
	invalidateDelay  = time.Second      // coalesces summary.invalidate
	inboxSize        = 1024
	clientBuffer     = 256
)

type client struct {
	ch   chan Message
	done chan struct{}
	once sync.Once
}

func (c *client) drop() { c.once.Do(func() { close(c.done) }) }

// Hub is a module (kind "system"); see Mount for its routes.
type Hub struct {
	st Store

	inbox      chan events.Event
	deliveries chan events.Delivery

	// OnChange is called (from the hub goroutine) whenever module state may have changed, e.g. to
	// drop the workbench summary cache. Set before Start.
	OnChange func()
	// Persist decides which events enter the activity feed (default DefaultPersist). Set before Start.
	Persist func(ev events.Event) bool
	// Decorate adds host-defined top-level fields to an event's SSE frame (e.g. typed payloads
	// under their own keys, or EventFields for the raw event). Set before Start.
	Decorate func(ev events.Event, m *Message)

	mu           sync.Mutex
	clients      map[*client]struct{}
	tasks        map[string]events.Task
	lastProgress map[string]time.Time
	invPending   bool

	startOnce sync.Once
	stop      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// New creates the hub and attaches it to bus.
func New(st Store, bus *events.Bus) *Hub {
	h := &Hub{
		st:           st,
		inbox:        make(chan events.Event, inboxSize),
		deliveries:   make(chan events.Delivery, inboxSize),
		clients:      map[*client]struct{}{},
		tasks:        map[string]events.Task{},
		lastProgress: map[string]time.Time{},
		stop:         make(chan struct{}),
	}
	bus.Tap(func(ev events.Event) {
		select {
		case h.inbox <- ev:
		default:
			log.Printf("[activity] 事件队列已满，丢弃 %s", ev.Type)
		}
	})
	bus.OnDelivery(func(d events.Delivery) {
		select {
		case h.deliveries <- d:
		default:
			log.Printf("[activity] 联动记录队列已满，丢弃 %s → %s", d.Type, d.Subscriber)
		}
	})
	return h
}

// Start prunes old entries and begins processing events. It is safe to call more than once.
func (h *Hub) Start() {
	h.startOnce.Do(func() {
		h.prune()
		h.wg.Add(1)
		go h.loop()
	})
}

func (h *Hub) ID() string { return "activity" }

// Close stops processing and disconnects every stream. It is safe to call more than once.
func (h *Hub) Close() error {
	h.closeOnce.Do(func() {
		close(h.stop)
		h.wg.Wait()
		h.mu.Lock()
		for c := range h.clients {
			c.drop()
		}
		h.mu.Unlock()
	})
	return nil
}

func (h *Hub) loop() {
	defer h.wg.Done()
	t := time.NewTicker(pruneInterval)
	defer t.Stop()
	for {
		select {
		case <-h.stop:
			return
		case ev := <-h.inbox:
			h.handleEvent(ev)
		case d := <-h.deliveries:
			// A delivery's event is queued (synchronously, at publish) before the delivery itself,
			// but select picks randomly among ready channels: record pending events first so the
			// feed never shows a link result ahead of the event that caused it.
			h.drainEvents()
			h.handleDelivery(d)
		case <-t.C:
			h.prune()
			h.pruneTasks()
		}
	}
}

func (h *Hub) drainEvents() {
	for {
		select {
		case ev := <-h.inbox:
			h.handleEvent(ev)
		default:
			return
		}
	}
}

func (h *Hub) prune() {
	if n, err := h.st.PruneActivity(retention, maxRows); err != nil {
		log.Printf("[activity] 清理活动记录失败: %v", err)
	} else if n > 0 {
		log.Printf("[activity] 已清理 %d 条过期活动记录", n)
	}
}

func toLink(l *events.Link) *Link {
	if l == nil {
		return nil
	}
	return &Link{Module: l.Module, Tab: l.Tab, Ref: l.Ref}
}

func (h *Hub) persisted(ev events.Event) bool {
	if h.Persist != nil {
		return h.Persist(ev)
	}
	return DefaultPersist(ev)
}

func (h *Hub) handleEvent(ev events.Event) {
	msg := Message{Type: ev.Type}
	switch d := ev.Payload.(type) {
	case events.Task:
		if !h.trackTask(ev.Type, d) {
			return // throttled progress
		}
		msg.Task = &d
	}
	if h.Decorate != nil {
		h.Decorate(ev, &msg)
	}
	if h.persisted(ev) {
		sev := ev.Severity
		if sev == "" {
			sev = events.SeverityInfo
		}
		a, err := h.st.AddActivity(Activity{
			At: ev.At, Type: ev.Type, Module: ev.Source, Severity: sev, Title: ev.Summary, Detail: ev.Detail, Link: toLink(ev.Link),
		})
		if err != nil {
			log.Printf("[activity] 写入活动记录失败: %v", err)
		} else {
			msg.Seq, msg.Activity = a.Seq, &a
			msg.Unread = h.unread()
		}
	}
	h.broadcast(msg)
	if ev.Type != events.TypeTaskProgress {
		h.changed()
	}
}

func (h *Hub) handleDelivery(d events.Delivery) {
	sev, title := events.SeverityOK, d.Subscriber+"："+d.Message
	if !d.OK {
		sev, title = events.SeverityError, d.Subscriber+" 失败："+d.Message
	}
	var link *Link
	if d.Source != "" {
		link = &Link{Module: d.Source}
	}
	a, err := h.st.AddActivity(Activity{At: d.At, Type: TypeLinkDelivery, Module: d.Source, Severity: sev, Title: title, Detail: d.Summary, Link: link})
	if err != nil {
		log.Printf("[activity] 写入联动记录失败: %v", err)
		return
	}
	h.broadcast(Message{Seq: a.Seq, Type: TypeLinkDelivery, Activity: &a, Unread: h.unread()})
	h.changed()
}

func (h *Hub) unread() *int {
	n, err := h.st.UnreadActivityCount()
	if err != nil {
		return nil
	}
	return &n
}

// trackTask updates the task tray state; it returns false when a progress update is throttled.
func (h *Hub) trackTask(typ string, t events.Task) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tasks[t.ID] = t
	switch typ {
	case events.TypeTaskProgress:
		now := time.Now()
		if last, ok := h.lastProgress[t.ID]; ok && now.Sub(last) < progressInterval {
			return false
		}
		h.lastProgress[t.ID] = now
	case events.TypeTaskFinished:
		delete(h.lastProgress, t.ID)
	}
	return true
}

func (h *Hub) pruneTasks() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, t := range h.tasks {
		if t.FinishedAt != nil && time.Since(*t.FinishedAt) > finishedTaskTTL {
			delete(h.tasks, id)
		}
	}
}

// Tasks returns running tasks and recently finished ones, newest first.
func (h *Hub) Tasks() []events.Task {
	h.pruneTasks()
	h.mu.Lock()
	out := make([]events.Task, 0, len(h.tasks))
	for _, t := range h.tasks {
		out = append(out, t)
	}
	h.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

// changed notifies OnChange and schedules one coalesced summary.invalidate for browsers.
func (h *Hub) changed() {
	if h.OnChange != nil {
		h.OnChange()
	}
	h.mu.Lock()
	if h.invPending {
		h.mu.Unlock()
		return
	}
	h.invPending = true
	h.mu.Unlock()
	time.AfterFunc(invalidateDelay, func() {
		h.mu.Lock()
		h.invPending = false
		h.mu.Unlock()
		h.broadcast(Message{Type: TypeSummaryInvalidate})
	})
}

// broadcast fans msg out; a client whose buffer is full is dropped (it reconnects and replays).
func (h *Hub) broadcast(msg Message) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		select {
		case c.ch <- msg:
		default:
			c.drop()
			delete(h.clients, c)
		}
	}
}

func (h *Hub) register() *client {
	c := &client{ch: make(chan Message, clientBuffer), done: make(chan struct{})}
	h.mu.Lock()
	select {
	case <-h.stop:
		c.drop()
	default:
		h.clients[c] = struct{}{}
	}
	h.mu.Unlock()
	return c
}

func (h *Hub) unregister(c *client) {
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
	c.drop()
}
