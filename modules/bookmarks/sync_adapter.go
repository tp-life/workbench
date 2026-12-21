package bookmarks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/syncer"
)

// SyncModule is the bookmarks sync module ID (the key in the sync settings' module selection).
const SyncModule = "bookmarks"

const entityItem = "item"

// recordChange queues a local user change for sync (never called on the sync apply path).
func (m *Module) recordChange(uid string, deleted bool) {
	if m.ledger != nil && uid != "" {
		_ = m.ledger.RecordSyncChange(SyncModule, entityItem, uid, deleted)
	}
}

func (m *Module) uidOf(ctx context.Context, id int64) (string, error) {
	var uid string
	err := m.db.QueryRowContext(ctx, `SELECT uid FROM bookmarks_items WHERE id = ?`, id).Scan(&uid)
	return uid, err
}

// SyncAdapter implements syncer.Provider: the kernel registers it with the sync engine.
func (m *Module) SyncAdapter() syncer.Adapter { return &syncAdapter{m: m} }

type syncAdapter struct{ m *Module }

// itemPayload is the synced shape of one bookmark: no local row ID, timestamps at second precision.
type itemPayload struct {
	UID       string    `json:"uid"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Note      string    `json:"note"`
	Tag       string    `json:"tag"`
	Source    string    `json:"source"`
	Starred   bool      `json:"starred"`
	CreatedAt time.Time `json:"created_at"`
}

func (a *syncAdapter) Module() string { return SyncModule }

func (a *syncAdapter) SyncMeta() syncer.ModuleMeta {
	return syncer.ModuleMeta{Title: "灵感书签", DefaultEnabled: true, Order: 10}
}

func (a *syncAdapter) load(ctx context.Context, uid string) (*itemPayload, error) {
	var p itemPayload
	var star int
	err := a.m.db.QueryRowContext(ctx, `SELECT uid, title, url, note, tag, source, starred, created_at FROM bookmarks_items WHERE uid = ?`, uid).
		Scan(&p.UID, &p.Title, &p.URL, &p.Note, &p.Tag, &p.Source, &star, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.Starred = star != 0
	p.CreatedAt = p.CreatedAt.UTC().Truncate(time.Second)
	return &p, nil
}

func export(p itemPayload) syncer.ChangeRecord {
	raw, h := syncer.MarshalAndHash(p)
	return syncer.ChangeRecord{EntityType: entityItem, EntityID: p.UID, Hash: h, Payload: raw}
}

func (a *syncAdapter) ExportAll(ctx context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	rows, err := a.m.db.QueryContext(ctx, `SELECT uid FROM bookmarks_items WHERE uid != '' ORDER BY uid`)
	if err != nil {
		return nil, err
	}
	var uids []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			rows.Close()
			return nil, err
		}
		uids = append(uids, uid)
	}
	rows.Close()
	out := make([]syncer.ChangeRecord, 0, len(uids))
	for _, uid := range uids {
		p, err := a.load(ctx, uid)
		if err != nil {
			return nil, err
		}
		if p != nil {
			out = append(out, export(*p))
		}
	}
	return out, nil
}

func (a *syncAdapter) ExportEntity(ctx context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	if entityType != entityItem {
		return nil, nil
	}
	p, err := a.load(ctx, entityID)
	if err != nil || p == nil {
		return nil, err
	}
	cr := export(*p)
	return &cr, nil
}

// upsert writes a synced item WITHOUT recording an outbox change (no re-emit).
func (a *syncAdapter) upsert(ctx context.Context, p itemPayload) error {
	star := 0
	if p.Starred {
		star = 1
	}
	_, err := a.m.db.ExecContext(ctx, `
		INSERT INTO bookmarks_items(uid, title, url, note, tag, source, starred, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(uid) DO UPDATE SET
			title = excluded.title, url = excluded.url, note = excluded.note, tag = excluded.tag,
			source = excluded.source, starred = excluded.starred, created_at = excluded.created_at
	`, p.UID, p.Title, p.URL, p.Note, p.Tag, p.Source, star, p.CreatedAt.UTC())
	return err
}

func (a *syncAdapter) remove(ctx context.Context, uid string) error {
	_, err := a.m.db.ExecContext(ctx, `DELETE FROM bookmarks_items WHERE uid = ?`, uid)
	return err
}

func decode(raw json.RawMessage, uid string) (itemPayload, bool) {
	var p itemPayload
	if json.Unmarshal(raw, &p) != nil || p.UID == "" || p.UID != uid || p.Title == "" {
		return p, false
	}
	return p, true
}

func (a *syncAdapter) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if rec.EntityType != entityItem {
		return syncer.ApplyResult{}, nil
	}
	var remote itemPayload
	if !rec.Deleted {
		var ok bool
		if remote, ok = decode(rec.Payload, rec.EntityID); !ok {
			return syncer.ApplyResult{}, nil
		}
	}
	res, err := syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
		Module:     SyncModule,
		EntityType: entityItem,
		Rec:        rec,
		Base:       base,
		Opts:       opts,
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			p, err := a.load(ctx, rec.EntityID)
			if err != nil || p == nil {
				return false, "", nil, "", err
			}
			cr := export(*p)
			return true, cr.Hash, cr.Payload, p.Title, nil
		},
		RemoteLabel: func() string { return remote.Title },
		ApplyRemote: func() (bool, error) { return true, a.upsert(ctx, remote) },
		DeleteLocal: func() error { return a.remove(ctx, rec.EntityID) },
	})
	if err == nil && res.NotifyChange && a.m.bus != nil {
		a.m.bus.Publish(events.Event{Type: "bookmarks.changed", Source: "bookmarks"})
	}
	return res, err
}

// ApplyConflictPayload applies the side the user picked in the Conflict Center as a local change.
func (a *syncAdapter) ApplyConflictPayload(ctx context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	if entityType != entityItem {
		return nil
	}
	if deleted {
		if err := a.remove(ctx, entityID); err != nil {
			return err
		}
	} else {
		p, ok := decode(payload, entityID)
		if !ok {
			return errors.New("invalid bookmark payload")
		}
		if err := a.upsert(ctx, p); err != nil {
			return err
		}
	}
	a.m.recordChange(entityID, deleted)
	return nil
}

// RestoreSnapshot rolls bookmarks back to the snapshot (items created afterwards are removed).
func (a *syncAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	keep := map[string]bool{}
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != entityItem {
			continue
		}
		p, ok := decode(rec.Payload, rec.EntityID)
		if !ok {
			res.Skipped++
			continue
		}
		if err := a.upsert(ctx, p); err != nil {
			res.Warnings = append(res.Warnings, "恢复书签 "+p.Title+" 失败："+err.Error())
			continue
		}
		keep[p.UID] = true
		res.Restored++
	}
	current, err := a.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		return res, err
	}
	for _, cr := range current {
		if !keep[cr.EntityID] {
			_ = a.remove(ctx, cr.EntityID)
		}
	}
	if a.m.bus != nil {
		a.m.bus.Publish(events.Event{Type: "bookmarks.changed", Source: "bookmarks"})
	}
	return res, nil
}
