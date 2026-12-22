package activity

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"
)

const (
	maxReplay = 500
	heartbeat = 25 * time.Second
)

// Mount registers the hub's routes on /api.
func (h *Hub) Mount(r chi.Router) {
	r.Get("/events/stream", h.handleStream)
	r.Get("/tasks", h.handleTasks)
	r.Get("/activity", h.handleList)
	r.Get("/activity/unread-count", h.handleUnread)
	r.Post("/activity/read", h.handleRead)
	r.Post("/activity/read-all", h.handleReadAll)
	r.Delete("/activity", h.handleClear)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	httpx.WriteJSON(w, code, map[string]any{"error": err.Error()})
}

// handleStream is the SSE endpoint. Clients resume with Last-Event-ID (sent automatically by
// EventSource on reconnect) or ?last_id=; persisted activity after that id is replayed first.
// When the gap cannot be replayed (pruned or too long) a "reset" message tells the client to
// reload its state.
func (h *Hub) handleStream(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	c := h.register()
	defer h.unregister(c)

	lastID, _ := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	if lastID == 0 {
		lastID, _ = strconv.ParseInt(r.URL.Query().Get("last_id"), 10, 64)
	}

	send := func(m Message) bool {
		b, err := json.Marshal(m)
		if err != nil {
			return true
		}
		if m.Seq > 0 {
			if _, err := fmt.Fprintf(w, "id: %d\n", m.Seq); err != nil {
				return false
			}
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		return rc.Flush() == nil
	}

	// Replay (or reset), then announce the current position so a fresh client has a resume point.
	_, maxSeq, err := h.st.ActivityBounds()
	if err != nil {
		send(Message{Type: TypeReset})
		return
	}
	replayed := lastID
	switch {
	case lastID <= 0 || lastID >= maxSeq:
		replayed = maxSeq
	case maxSeq-lastID > maxReplay:
		replayed = maxSeq
		if !send(Message{Type: TypeReset}) {
			return
		}
	default:
		list, err := h.st.ActivityAfter(lastID, maxReplay)
		if err != nil {
			replayed = maxSeq
			if !send(Message{Type: TypeReset}) {
				return
			}
			break
		}
		for i := range list {
			a := list[i]
			if !send(Message{Seq: a.Seq, Type: a.Type, Activity: &a}) {
				return
			}
			replayed = a.Seq
		}
	}
	// "hello" carries the resume id (as SSE id) without being an activity entry.
	b, _ := json.Marshal(Message{Type: TypeHello, Unread: h.unread()})
	if replayed > 0 {
		fmt.Fprintf(w, "id: %d\n", replayed)
	}
	fmt.Fprintf(w, "retry: 3000\ndata: %s\n\n", b)
	if rc.Flush() != nil {
		return
	}

	ping := time.NewTicker(heartbeat)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-c.done:
			return
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case m := <-c.ch:
			if m.Seq > 0 && m.Seq <= replayed {
				continue // already sent during replay
			}
			if !send(m) {
				return
			}
		}
	}
}

func (h *Hub) handleTasks(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"tasks": h.Tasks()})
}

func (h *Hub) handleList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	list, err := h.st.ListActivity(Filter{Before: before, Limit: limit, Module: q.Get("module"), Severity: q.Get("severity")})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	var next int64
	if n := len(list); n == limit {
		next = list[n-1].Seq // there may be more
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": list, "next_before": next, "unread": h.unread()})
}

func (h *Hub) handleUnread(w http.ResponseWriter, r *http.Request) {
	n, err := h.st.UnreadActivityCount()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"unread": n})
}

func (h *Hub) handleRead(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Upto int64   `json:"upto"`
		IDs  []int64 `json:"ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请求格式不正确"))
		return
	}
	if _, err := h.st.MarkActivityRead(body.Upto, body.IDs); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	unread := h.unread()
	h.broadcast(Message{Type: TypeActivityRead, Unread: unread}) // keeps other tabs in sync
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"unread": unread})
}

func (h *Hub) handleClear(w http.ResponseWriter, r *http.Request) {
	if err := h.st.ClearActivity(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	zero := 0
	h.broadcast(Message{Type: TypeActivityCleared, Unread: &zero})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"unread": 0})
}

// handleReadAll marks every entry read (kept for @workbench/shell's notification center).
func (h *Hub) handleReadAll(w http.ResponseWriter, r *http.Request) {
	_, maxSeq, err := h.st.ActivityBounds()
	if err == nil && maxSeq > 0 {
		_, err = h.st.MarkActivityRead(maxSeq, nil)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	unread := h.unread()
	h.broadcast(Message{Type: TypeActivityRead, Unread: unread})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "unread": unread})
}
