// Package apitokens issues scoped API tokens that let external programs (browser extensions,
// inbound pushes, scripts) call a narrow slice of the workbench API without the panel password.
// Only a SHA-256 hash is stored; the plaintext is shown once. The kernel defines no scopes of its
// own: modules and hosts declare grantable scopes and the routes each opens (ScopeProvider).
//
// Sync: explicitly excluded. Tokens are machine-bound credentials: every device issues its own, so a
// token leaked from one machine never opens another and revocation is local.
package apitokens

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// DefaultPrefix starts every token unless the host picks its own (Service.Prefix).
const DefaultPrefix = "wbt_"

var (
	// ErrNotFound is returned for unknown or revoked tokens.
	ErrNotFound = errors.New("接入令牌不存在")
	// ErrScope is returned for a valid token that lacks the required scope.
	ErrScope = errors.New("令牌没有这个操作的权限")
)

// Token is a stored token (never the plaintext).
type Token struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Hint       string     `json:"hint"` // first characters, to tell tokens apart
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// ScopeSpec declares one grantable scope. A scope ending in ":*" is a family: it also grants every
// "<family>:<x>" scope; Valid (optional) accepts concrete members of a family, e.g. "inbound:<slug>".
type ScopeSpec struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	// ExtensionDefault marks scopes a browser extension token gets by default.
	ExtensionDefault bool `json:"extension_default,omitempty"`
	// Valid accepts concrete scopes of a family ID "<family>:*" (the part after the colon).
	Valid func(member string) bool `json:"-"`
}

// ScopeRoute opens one route to tokens holding Scope. Path is an anchored regexp over the full
// request path (e.g. `^/api/things/[^/]+$`). Scope "*" accepts any valid token.
type ScopeRoute struct {
	Method string
	Path   string
	Scope  string
}

// ScopeProvider is implemented by modules (or hosts) that let tokens reach their routes.
type ScopeProvider interface {
	TokenScopes() []ScopeSpec
	TokenRoutes() []ScopeRoute
}

type compiledRoute struct {
	method string
	re     *regexp.Regexp
	scope  string
}

// Service manages the api_tokens table and scope registry.
type Service struct {
	db *sql.DB
	// Prefix starts every issued token (DefaultPrefix when empty). Only tokens with this prefix are
	// recognised in Authorization headers.
	Prefix string
	// SelfInfo, when set, adds fields to GET /token/self (e.g. the bundled extension version).
	SelfInfo func(t *Token) map[string]any

	mu     sync.RWMutex
	scopes []ScopeSpec
	routes []compiledRoute
}

// New returns a Service over db. Call Migrate once before use.
func New(db *sql.DB) *Service {
	s := &Service{db: db}
	s.addRoutes([]ScopeRoute{{Method: "GET", Path: `^/api/token/self$`, Scope: "*"}})
	return s
}

// Migrate creates the api_tokens table if missing (schema shared with flagship distributions) and
// upgrades the v0.1.0 kernel layout (scopes_json / last_used, never written by v0.1.0) in place.
func (s *Service) Migrate() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS api_tokens (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	hint TEXT NOT NULL DEFAULT '',
	token_hash TEXT NOT NULL UNIQUE,
	scopes TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	last_used_at DATETIME
);`); err != nil {
		return err
	}
	cols := map[string]bool{}
	rows, err := s.db.Query(`PRAGMA table_info(api_tokens)`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var (
			cid, notnull, pk int
			name, typ        string
			dflt             any
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		cols[name] = true
	}
	rows.Close()
	for _, add := range []struct{ col, ddl string }{
		{"hint", `ALTER TABLE api_tokens ADD COLUMN hint TEXT NOT NULL DEFAULT ''`},
		{"scopes", `ALTER TABLE api_tokens ADD COLUMN scopes TEXT NOT NULL DEFAULT ''`},
		{"last_used_at", `ALTER TABLE api_tokens ADD COLUMN last_used_at DATETIME`},
	} {
		if !cols[add.col] {
			if _, err := s.db.Exec(add.ddl); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) prefix() string {
	if s.Prefix == "" {
		return DefaultPrefix
	}
	return s.Prefix
}

// Register adds the scopes and routes of providers (modules implementing ScopeProvider).
func (s *Service) Register(providers ...ScopeProvider) {
	for _, p := range providers {
		if p == nil {
			continue
		}
		s.AddScopes(p.TokenScopes()...)
		s.addRoutes(p.TokenRoutes())
	}
}

// AddScopes declares grantable scopes directly.
func (s *Service) AddScopes(specs ...ScopeSpec) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sp := range specs {
		replaced := false
		for i := range s.scopes {
			if s.scopes[i].ID == sp.ID {
				s.scopes[i], replaced = sp, true
			}
		}
		if !replaced {
			s.scopes = append(s.scopes, sp)
		}
	}
}

// AddRoutes opens routes to scoped tokens directly.
func (s *Service) AddRoutes(routes ...ScopeRoute) { s.addRoutes(routes) }

func (s *Service) addRoutes(routes []ScopeRoute) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rt := range routes {
		s.routes = append(s.routes, compiledRoute{method: rt.Method, re: regexp.MustCompile(rt.Path), scope: rt.Scope})
	}
}

// Scopes returns the declared scopes in registration order.
func (s *Service) Scopes() []ScopeSpec {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]ScopeSpec(nil), s.scopes...)
}

// ExtensionScopes returns the IDs of scopes marked ExtensionDefault.
func (s *Service) ExtensionScopes() []string {
	var out []string
	for _, sp := range s.Scopes() {
		if sp.ExtensionDefault {
			out = append(out, sp.ID)
		}
	}
	return out
}

// ScopeForRoute returns the scope a token needs for method+path ("" when tokens may not call it).
func (s *Service) ScopeForRoute(method, path string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, rt := range s.routes {
		if rt.method == method && rt.re.MatchString(path) {
			return rt.scope
		}
	}
	return ""
}

// ValidScope reports whether scope is one the registered providers understand.
func (s *Service) ValidScope(scope string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, sp := range s.scopes {
		if sp.ID == scope {
			return true
		}
		if fam, ok := strings.CutSuffix(sp.ID, "*"); ok && sp.Valid != nil {
			if member, ok := strings.CutPrefix(scope, fam); ok && member != "" && sp.Valid(member) {
				return true
			}
		}
	}
	return false
}

func hashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

func (s *Service) normalizeScopes(scopes []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, sc := range scopes {
		sc = strings.TrimSpace(sc)
		if sc == "" || seen[sc] {
			continue
		}
		if !s.ValidScope(sc) {
			return nil, fmt.Errorf("未知的权限范围 %q", sc)
		}
		seen[sc] = true
		out = append(out, sc)
	}
	if len(out) == 0 {
		return nil, errors.New("至少需要一个权限范围")
	}
	sort.Strings(out)
	return out, nil
}

func clipRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// Create issues a token and returns it with its plaintext (shown to the user once).
func (s *Service) Create(name string, scopes []string) (*Token, string, error) {
	scopes, err := s.normalizeScopes(scopes)
	if err != nil {
		return nil, "", err
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return nil, "", err
	}
	prefix := s.prefix()
	plain := prefix + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf))
	t := Token{
		ID:        uuid.NewString(),
		Name:      clipRunes(name, 80),
		Hint:      plain[:len(prefix)+4],
		Scopes:    scopes,
		CreatedAt: time.Now().UTC().Truncate(time.Second),
	}
	if t.Name == "" {
		t.Name = "未命名令牌"
	}
	if _, err := s.db.Exec(`INSERT INTO api_tokens (id, name, hint, token_hash, scopes, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		t.ID, t.Name, t.Hint, hashToken(plain), strings.Join(scopes, " "), t.CreatedAt); err != nil {
		return nil, "", err
	}
	return &t, plain, nil
}

type rowScanner interface{ Scan(dest ...any) error }

func scanToken(r rowScanner) (Token, error) {
	var t Token
	var scopes string
	var used sql.NullTime
	if err := r.Scan(&t.ID, &t.Name, &t.Hint, &scopes, &t.CreatedAt, &used); err != nil {
		return t, err
	}
	t.Scopes = strings.Fields(scopes)
	if used.Valid {
		v := used.Time.UTC()
		t.LastUsedAt = &v
	}
	return t, nil
}

// List returns every token, newest first.
func (s *Service) List() ([]Token, error) {
	rows, err := s.db.Query(`SELECT id, name, hint, scopes, created_at, last_used_at FROM api_tokens ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Token{}
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Delete revokes a token.
func (s *Service) Delete(id string) error {
	res, err := s.db.Exec(`DELETE FROM api_tokens WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Verify checks plain against the stored hashes and that it grants scope (a "<family>:*" scope
// grants every member); an empty scope only checks the token. Unknown tokens return ErrNotFound.
func (s *Service) Verify(plain, scope string) (*Token, error) {
	plain = strings.TrimSpace(plain)
	if !strings.HasPrefix(plain, s.prefix()) {
		return nil, ErrNotFound
	}
	// Looking up by the SHA-256 of a 192-bit random token leaks nothing useful through timing.
	t, err := scanToken(s.db.QueryRow(`SELECT id, name, hint, scopes, created_at, last_used_at FROM api_tokens WHERE token_hash=?`, hashToken(plain)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if scope != "" && !Grants(t.Scopes, scope) {
		return nil, ErrScope
	}
	now := time.Now().UTC().Truncate(time.Second)
	if t.LastUsedAt == nil || now.Sub(*t.LastUsedAt) > time.Minute {
		_, _ = s.db.Exec(`UPDATE api_tokens SET last_used_at=? WHERE id=?`, now, t.ID)
		t.LastUsedAt = &now
	}
	return &t, nil
}

// Grants reports whether the held scopes grant want ("x:*" grants every "x:…").
func Grants(have []string, want string) bool {
	for _, sc := range have {
		if sc == want {
			return true
		}
		if strings.HasSuffix(sc, ":*") && strings.HasPrefix(want, strings.TrimSuffix(sc, "*")) {
			return true
		}
	}
	return false
}
