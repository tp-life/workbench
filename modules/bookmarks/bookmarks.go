// Package bookmarks is a reference custom Go module built on top of pkg/workbench.
//
// It demonstrates:
//  1. Independent module SQLite migrations (`module.Migrator` -> `bookmarks_items` table)
//  2. Declarative Home block contribution (`module.HomeContributor`) & 4-metric Summary (`module.Summarizer`)
//  3. Exposing a versioned cross-module capability (`bookmarks.quick_save.v1`) on `broker.Broker`
//  4. Declaring a typed extension slot (`bookmarks.item.actions`) for companion modules to inject actions
//  5. Multi-device sync (`syncer.Provider` -> sync_adapter.go): every local write records an outbox
//     change keyed by the item's stable UID
package bookmarks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	"github.com/tp-life/dashbord/pkg/workbench/store"
)

const CapabilityQuickSave = "bookmarks.quick_save.v1"
const SlotItemActions = "bookmarks.item.actions"

type Item struct {
	ID        int64     `json:"id"`
	UID       string    `json:"uid"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Note      string    `json:"note"`
	Tag       string    `json:"tag"`
	Source    string    `json:"source"`
	Starred   bool      `json:"starred"`
	CreatedAt time.Time `json:"created_at"`
}

type Module struct {
	db     *sql.DB
	ledger *store.SyncTables
	bus    *events.Bus
}

// New creates the module over the kernel store (its DB and sync ledger).
func New(st *store.Store, bus *events.Bus, brk *broker.Broker) (*Module, error) {
	m := &Module{db: st.DB(), ledger: st.SyncTables, bus: bus}
	if brk != nil {
		err := brk.Provide("bookmarks", module.CapabilitySpec{
			ID:          CapabilityQuickSave,
			Title:       "快速沉淀灵感书签",
			Description: "允许其他功能模块或插件一键将链接、阅读摘录或专注产出写入灵感书签库",
			Effect:      "write",
			Visibility:  "public",
		}, m.handleQuickSaveCapability)
		if err != nil {
			return nil, err
		}
	}
	return m, nil
}

func (m *Module) ID() string   { return "bookmarks" }
func (m *Module) Close() error { return nil }

func (m *Module) Migrations() []module.Migration {
	return []module.Migration{
		{
			Version: 1,
			UpSQL: `
				CREATE TABLE IF NOT EXISTS bookmarks_items (
					id         INTEGER PRIMARY KEY AUTOINCREMENT,
					title      TEXT NOT NULL,
					url        TEXT NOT NULL DEFAULT '',
					note       TEXT NOT NULL DEFAULT '',
					tag        TEXT NOT NULL DEFAULT 'general',
					source     TEXT NOT NULL DEFAULT 'manual',
					starred     INTEGER NOT NULL DEFAULT 0,
					created_at DATETIME NOT NULL
				);
				CREATE INDEX IF NOT EXISTS idx_bookmarks_items_created ON bookmarks_items(created_at DESC);
			`,
		},
		{
			// v2: a stable UID per item is the sync EntityID (local autoincrement IDs differ per device).
			Version: 2,
			UpFunc: func(tx *sql.Tx) error {
				if _, err := tx.Exec(`ALTER TABLE bookmarks_items ADD COLUMN uid TEXT NOT NULL DEFAULT ''`); err != nil {
					return err
				}
				rows, err := tx.Query(`SELECT id FROM bookmarks_items WHERE uid = ''`)
				if err != nil {
					return err
				}
				var ids []int64
				for rows.Next() {
					var id int64
					if err := rows.Scan(&id); err != nil {
						rows.Close()
						return err
					}
					ids = append(ids, id)
				}
				rows.Close()
				for _, id := range ids {
					if _, err := tx.Exec(`UPDATE bookmarks_items SET uid = ? WHERE id = ?`, uuid.NewString(), id); err != nil {
						return err
					}
				}
				_, err = tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_bookmarks_items_uid ON bookmarks_items(uid)`)
				return err
			},
		},
	}
}

func (m *Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{
			ID:          "bookmarks",
			Title:       "灵感书签库",
			Description: "跨模块沉淀的技术文章、灵感摘录与星标收藏",
			FeatureID:   "bookmarks",
			Priority:    20,
			DefaultSpan: 6,
		},
	}
}

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              "bookmarks",
		Title:           "灵感书签",
		Description:     "支持独立 SQLite 表迁移、向其他模块开放快速保存能力并预留条目动作插槽",
		Version:         "0.1.0",
		Kind:            module.KindBuiltin,
		Icon:            "bookmark",
		Group:           "core",
		Enabled:         true,
		MobileReady:     true,
		HomeBlocks:      m.HomeBlocks(),
		Capabilities: []module.CapabilitySpec{
			{
				ID:          CapabilityQuickSave,
				Title:       "快速沉淀灵感书签",
				Description: "写入一条书签或灵感摘录",
				Effect:      "write",
				Visibility:  "public",
			},
		},
		Slots: []module.SlotSpec{
			{
				ID:          SlotItemActions,
				Title:       "书签条目扩展动作",
				Kind:        "action",
				Description: "其他模块可向单条书签注入快捷操作（例如送入番茄专注电台）",
			},
		},
	}
}

func (m *Module) Summary(ctx context.Context) (module.Summary, error) {
	var total, starred, tags, fromBroker int
	_ = m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bookmarks_items`).Scan(&total)
	_ = m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bookmarks_items WHERE starred = 1`).Scan(&starred)
	_ = m.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT tag) FROM bookmarks_items WHERE tag != ''`).Scan(&tags)
	_ = m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bookmarks_items WHERE source != 'manual'`).Scan(&fromBroker)

	return module.Summary{
		ModuleID: "bookmarks",
		Title:    "灵感书签",
		Kind:     module.KindBuiltin,
		State:    module.ToneOK,
		Headline: "能力总线已开放 bookmarks.quick_save.v1",
		Metrics: []module.Metric{
			{Key: "total", Label: "总收录", Value: strconv.Itoa(total), Unit: "条"},
			{Key: "starred", Label: "星标精选", Value: strconv.Itoa(starred), Unit: "条", Tone: module.ToneOK},
			{Key: "tags", Label: "分类标签", Value: strconv.Itoa(tags), Unit: "个"},
			{Key: "broker", Label: "跨模块写入", Value: strconv.Itoa(fromBroker), Unit: "条", Tone: module.ToneInfo},
		},
		Alerts:    []module.Alert{},
		UpdatedAt: time.Now().UTC(),
	}, nil
}

type quickSaveInput struct {
	Title  string `json:"title"`
	URL    string `json:"url"`
	Note   string `json:"note"`
	Tag    string `json:"tag"`
	Star   bool   `json:"starred"`
	Source string `json:"source"`
}

func (m *Module) Insert(ctx context.Context, in quickSaveInput) (Item, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return Item{}, errors.New("书签标题不能为空")
	}
	tag := strings.TrimSpace(in.Tag)
	if tag == "" {
		tag = "general"
	}
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = "manual"
	}
	now := time.Now().UTC()
	starInt := 0
	if in.Star {
		starInt = 1
	}

	uid := uuid.NewString()
	res, err := m.db.ExecContext(ctx, `
		INSERT INTO bookmarks_items(uid, title, url, note, tag, source, starred, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, uid, title, strings.TrimSpace(in.URL), strings.TrimSpace(in.Note), tag, source, starInt, now)
	if err != nil {
		return Item{}, err
	}
	id, _ := res.LastInsertId()
	m.recordChange(uid, false)
	item := Item{
		ID:        id,
		UID:       uid,
		Title:     title,
		URL:       strings.TrimSpace(in.URL),
		Note:      strings.TrimSpace(in.Note),
		Tag:       tag,
		Source:    source,
		Starred:   in.Star,
		CreatedAt: now,
	}
	if m.bus != nil {
		m.bus.Publish(events.Event{
			Type:     "bookmarks.changed",
			Source:   "bookmarks",
			Severity: "info",
			Summary:  "新增灵感书签：" + title,
			Detail:   "来源：" + source,
			Persist:  true,
			Payload:  map[string]any{"id": id, "source": source},
		})
	}
	return item, nil
}

func (m *Module) handleQuickSaveCapability(ctx context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
	var in quickSaveInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, errors.New("invalid quick_save input")
	}
	if in.Source == "" {
		in.Source = "cap:" + caller.ID
	}
	return m.Insert(ctx, in)
}

func (m *Module) Mount(r chi.Router) {
	r.Route("/bookmarks", func(r chi.Router) {
		r.Get("/", m.handleList)
		r.Post("/", m.handleCreate)
		r.Patch("/{id}/star", m.handleToggleStar)
		r.Delete("/{id}", m.handleDelete)
	})
}

func (m *Module) handleList(w http.ResponseWriter, r *http.Request) {
	tag := strings.TrimSpace(r.URL.Query().Get("tag"))
	starredOnly := r.URL.Query().Get("starred") == "1"

	query := `SELECT id, uid, title, url, note, tag, source, starred, created_at FROM bookmarks_items WHERE 1=1`
	var args []any
	if tag != "" {
		query += ` AND tag = ?`
		args = append(args, tag)
	}
	if starredOnly {
		query += ` AND starred = 1`
	}
	query += ` ORDER BY created_at DESC LIMIT 200`

	rows, err := m.db.QueryContext(r.Context(), query, args...)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()

	items := []Item{}
	for rows.Next() {
		var it Item
		var starInt int
		if err := rows.Scan(&it.ID, &it.UID, &it.Title, &it.URL, &it.Note, &it.Tag, &it.Source, &starInt, &it.CreatedAt); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		it.Starred = starInt != 0
		items = append(items, it)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (m *Module) handleCreate(w http.ResponseWriter, r *http.Request) {
	var in quickSaveInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	item, err := m.Insert(r.Context(), in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, item)
}

func (m *Module) handleToggleStar(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("invalid id"))
		return
	}
	uid, err := m.uidOf(r.Context(), id)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	_, err = m.db.ExecContext(r.Context(), `UPDATE bookmarks_items SET starred = CASE WHEN starred = 1 THEN 0 ELSE 1 END WHERE id = ?`, id)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.recordChange(uid, false)
	if m.bus != nil {
		m.bus.Publish(events.Event{Type: "bookmarks.changed", Source: "bookmarks"})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("invalid id"))
		return
	}
	uid, err := m.uidOf(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	_, err = m.db.ExecContext(r.Context(), `DELETE FROM bookmarks_items WHERE id = ?`, id)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.recordChange(uid, true)
	if m.bus != nil {
		m.bus.Publish(events.Event{Type: "bookmarks.changed", Source: "bookmarks"})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}
