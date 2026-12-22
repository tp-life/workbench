// Package activity turns event bus traffic into the workbench's live layer: it persists what is
// worth reviewing (activity feed / notification center), tracks background tasks for the task
// tray, and fans everything out to browsers over one Server-Sent Events stream with
// Last-Event-ID replay.
//
// The hub is host-agnostic: which events are persisted (Hub.Persist) and which extra fields an SSE
// frame carries (Hub.Decorate) are hooks, and storage is the Store interface. NewSQLStore keeps
// entries in the kernel's activity_events table; a distribution with its own legacy table supplies
// its own Store.
//
// Sync: excluded. The activity feed is device-local runtime history and never enters the outbox.
package activity

import (
	"encoding/json"
	"time"

	"github.com/tp-life/workbench/events"
)

// Activity is one entry of the activity feed / notification center. Title and Detail are
// user-facing text written by the publisher and never contain credentials.
type Activity struct {
	Seq      int64     `json:"seq"`
	At       time.Time `json:"at"`
	Type     string    `json:"type"`
	Module   string    `json:"module"`
	Severity string    `json:"severity"`
	Title    string    `json:"title"`
	Detail   string    `json:"detail,omitempty"`
	Link     *Link     `json:"link,omitempty"`
	Read     bool      `json:"read"`
}

// Link points at a place in the web UI.
type Link struct {
	Module string `json:"module"`
	Tab    string `json:"tab,omitempty"`
	Ref    string `json:"ref,omitempty"`
}

// Filter narrows Store.ListActivity. Before > 0 returns entries older than that seq.
type Filter struct {
	Before   int64
	Limit    int
	Module   string
	Severity string
}

// Store persists the activity feed. Seq must increase monotonically and never be reused (also
// across ClearActivity) so SSE resume ids stay valid.
type Store interface {
	AddActivity(a Activity) (Activity, error)
	// ListActivity returns entries newest first.
	ListActivity(f Filter) ([]Activity, error)
	// ActivityAfter returns up to limit entries with seq > after, oldest first (SSE replay).
	ActivityAfter(after int64, limit int) ([]Activity, error)
	// ActivityBounds returns the lowest and highest stored seq (0, 0 when empty).
	ActivityBounds() (min, max int64, err error)
	UnreadActivityCount() (int, error)
	// MarkActivityRead marks every entry with seq <= upto (when upto > 0) plus ids as read.
	MarkActivityRead(upto int64, ids []int64) (int64, error)
	ClearActivity() error
	// PruneActivity deletes entries older than maxAge and keeps at most maxRows newest ones.
	PruneActivity(maxAge time.Duration, maxRows int) (int64, error)
}

// Message types that are not event bus types.
const (
	TypeHello             = "hello"
	TypeReset             = "reset"
	TypeActivityRead      = "activity.read"
	TypeActivityCleared   = "activity.cleared"
	TypeSummaryInvalidate = "summary.invalidate"
	TypeLinkDelivery      = "link.delivery"
)

// Message is one SSE payload. Seq > 0 marks persisted activity (also the SSE event id).
// Extra holds host-defined top-level fields (set by Hub.Decorate); they are flattened into the
// JSON object and never override the fields above.
type Message struct {
	Seq      int64          `json:"seq,omitempty"`
	Type     string         `json:"type"`
	Activity *Activity      `json:"activity,omitempty"`
	Task     *events.Task   `json:"task,omitempty"`
	Unread   *int           `json:"unread,omitempty"`
	Extra    map[string]any `json:"-"`
}

// MarshalJSON flattens Extra next to the fixed fields.
func (m Message) MarshalJSON() ([]byte, error) {
	type base Message
	b, err := json.Marshal(base(m))
	if err != nil || len(m.Extra) == 0 {
		return b, err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil {
		return nil, err
	}
	for k, v := range m.Extra {
		if _, taken := obj[k]; taken || v == nil {
			continue
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		obj[k] = raw
	}
	return json.Marshal(obj)
}

// DefaultPersist persists finished background tasks and the events whose publisher set
// Event.Persist. Task start and progress frames are always live-only.
func DefaultPersist(ev events.Event) bool {
	switch ev.Type {
	case events.TypeTaskStarted, events.TypeTaskProgress:
		return false
	case events.TypeTaskFinished:
		return true
	}
	return ev.Persist
}

// EventFields is a Decorate hook that forwards the raw event (source, summary, severity, link,
// payload, at) on every frame, matching @workbench/sdk WorkbenchLiveEvent. Hosts whose browsers
// only need the typed fields can leave Decorate nil to keep frames small.
func EventFields(ev events.Event, m *Message) {
	if m.Extra == nil {
		m.Extra = map[string]any{}
	}
	if ev.Source != "" {
		m.Extra["source"] = ev.Source
	}
	if ev.Summary != "" {
		m.Extra["summary"] = ev.Summary
	}
	if ev.Detail != "" {
		m.Extra["detail"] = ev.Detail
	}
	if ev.Severity != "" {
		m.Extra["severity"] = ev.Severity
	}
	if ev.Link != nil {
		m.Extra["link"] = ev.Link
	}
	if ev.Payload != nil {
		m.Extra["payload"] = ev.Payload
	}
	if !ev.At.IsZero() {
		m.Extra["at"] = ev.At
	}
}
