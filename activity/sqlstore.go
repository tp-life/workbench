package activity

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	maxTitle  = 300
	maxDetail = 2000
)

// SQLStore implements Store on the kernel's activity_events table (created by store.Open):
// id → Seq, source → Module, summary → Title, link_json → Link, is_read → Read, created_at → At.
type SQLStore struct{ db *sql.DB }

// NewSQLStore returns a Store over db's activity_events table.
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{db: db} }

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func (s *SQLStore) AddActivity(a Activity) (Activity, error) {
	if a.At.IsZero() {
		a.At = time.Now()
	}
	a.At = a.At.UTC()
	if a.Severity == "" {
		a.Severity = "info"
	}
	a.Title = truncateRunes(strings.TrimSpace(a.Title), maxTitle)
	a.Detail = truncateRunes(strings.TrimSpace(a.Detail), maxDetail)
	link := ""
	if a.Link != nil {
		b, err := json.Marshal(a.Link)
		if err != nil {
			return a, err
		}
		link = string(b)
	}
	res, err := s.db.Exec(`INSERT INTO activity_events(type, source, severity, summary, detail, link_json, is_read, created_at) VALUES (?, ?, ?, ?, ?, ?, 0, ?)`,
		a.Type, a.Module, a.Severity, a.Title, a.Detail, link, a.At)
	if err != nil {
		return a, err
	}
	a.Seq, err = res.LastInsertId()
	a.Read = false
	return a, err
}

const sqlCols = `id, created_at, type, source, severity, summary, detail, link_json, is_read`

func (s *SQLStore) query(q string, args ...any) ([]Activity, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		var a Activity
		var link string
		var read int
		if err := rows.Scan(&a.Seq, &a.At, &a.Type, &a.Module, &a.Severity, &a.Title, &a.Detail, &link, &read); err != nil {
			return nil, err
		}
		a.Read = read != 0
		if link != "" {
			var l Link
			if json.Unmarshal([]byte(link), &l) == nil && l.Module != "" {
				a.Link = &l
			}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *SQLStore) ListActivity(f Filter) ([]Activity, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	var where []string
	var args []any
	if f.Before > 0 {
		where, args = append(where, "id < ?"), append(args, f.Before)
	}
	if f.Module != "" {
		where, args = append(where, "source = ?"), append(args, f.Module)
	}
	if f.Severity != "" {
		where, args = append(where, "severity = ?"), append(args, f.Severity)
	}
	q := `SELECT ` + sqlCols + ` FROM activity_events`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY id DESC LIMIT ?"
	return s.query(q, append(args, f.Limit)...)
}

func (s *SQLStore) ActivityAfter(after int64, limit int) ([]Activity, error) {
	return s.query(`SELECT `+sqlCols+` FROM activity_events WHERE id > ? ORDER BY id ASC LIMIT ?`, after, limit)
}

func (s *SQLStore) ActivityBounds() (min, max int64, err error) {
	err = s.db.QueryRow(`SELECT COALESCE(MIN(id), 0), COALESCE(MAX(id), 0) FROM activity_events`).Scan(&min, &max)
	return
}

func (s *SQLStore) UnreadActivityCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM activity_events WHERE is_read = 0`).Scan(&n)
	return n, err
}

func (s *SQLStore) MarkActivityRead(upto int64, ids []int64) (int64, error) {
	var total int64
	if upto > 0 {
		res, err := s.db.Exec(`UPDATE activity_events SET is_read = 1 WHERE is_read = 0 AND id <= ?`, upto)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	if len(ids) > 0 {
		if len(ids) > 500 {
			return total, fmt.Errorf("一次最多标记 500 条")
		}
		ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		args := make([]any, 0, len(ids))
		for _, id := range ids {
			args = append(args, id)
		}
		res, err := s.db.Exec(`UPDATE activity_events SET is_read = 1 WHERE is_read = 0 AND id IN (`+ph+`)`, args...)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

func (s *SQLStore) ClearActivity() error {
	_, err := s.db.Exec(`DELETE FROM activity_events`)
	return err
}

func (s *SQLStore) PruneActivity(maxAge time.Duration, maxRows int) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM activity_events WHERE created_at < ? OR id <= (SELECT COALESCE(MAX(id), 0) - ? FROM activity_events)`,
		time.Now().Add(-maxAge).UTC(), maxRows)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
