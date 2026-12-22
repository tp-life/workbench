package apitokens

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/store"
)

func newService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "wb.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := New(st.DB())
	if err := s.Migrate(); err != nil {
		t.Fatal(err)
	}
	return s
}

type provider struct{}

func (provider) TokenScopes() []ScopeSpec {
	return []ScopeSpec{
		{ID: "things:write", Title: "写入", ExtensionDefault: true},
		{ID: "push:*", Title: "全部推送源", Valid: func(m string) bool { return !strings.ContainsAny(m, " /") }},
	}
}

func (provider) TokenRoutes() []ScopeRoute {
	return []ScopeRoute{{Method: "POST", Path: `^/api/things$`, Scope: "things:write"}}
}

func TestCreateVerifyScopesAndRevoke(t *testing.T) {
	s := newService(t)
	s.Prefix = "abc_"
	if _, _, err := s.Create("x", []string{"things:write"}); err == nil {
		t.Fatal("unknown scope accepted before registration")
	}
	s.Register(provider{})
	if !s.ValidScope("push:feed-1") || s.ValidScope("push:bad slug") || s.ValidScope("push:") || s.ValidScope("other") || !s.ValidScope("push:*") {
		t.Fatal("ValidScope")
	}
	tok, plain, err := s.Create("  浏览器扩展  ", []string{"things:write", "push:feed-1", "things:write"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plain, "abc_") || tok.Hint != plain[:8] || tok.Name != "浏览器扩展" || len(tok.Scopes) != 2 {
		t.Fatalf("%+v %q", tok, plain)
	}
	if _, err := s.Verify(plain, "things:write"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Verify(plain, "push:feed-2"); err != ErrScope {
		t.Fatalf("scope: %v", err)
	}
	if _, err := s.Verify("abc_nope", ""); err != ErrNotFound {
		t.Fatalf("unknown: %v", err)
	}
	all, _, _ := s.Create("all", []string{"push:*"})
	_ = all
	list, _ := s.List()
	if len(list) != 2 {
		t.Fatalf("list: %+v", list)
	}
	if !Grants([]string{"push:*"}, "push:x") || Grants([]string{"push:x"}, "push:y") {
		t.Fatal("Grants")
	}
	if got := s.ExtensionScopes(); len(got) != 1 || got[0] != "things:write" {
		t.Fatalf("extension scopes %v", got)
	}
	if s.ScopeForRoute("POST", "/api/things") != "things:write" || s.ScopeForRoute("GET", "/api/token/self") != "*" || s.ScopeForRoute("GET", "/api/api-tokens") != "" {
		t.Fatal("ScopeForRoute")
	}
	if err := s.Delete(tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Verify(plain, ""); err != ErrNotFound {
		t.Fatalf("revoked: %v", err)
	}
	if err := s.Delete(tok.ID); err != ErrNotFound {
		t.Fatalf("double delete: %v", err)
	}
	// The plaintext is never stored.
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM api_tokens WHERE token_hash LIKE 'abc_%'`).Scan(&n)
	if n != 0 {
		t.Fatal("plaintext stored")
	}
}

func TestMigrateUpgradesLegacyKernelTable(t *testing.T) {
	s := newService(t)
	if _, err := s.db.Exec(`DROP TABLE api_tokens`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TABLE api_tokens (id TEXT PRIMARY KEY, name TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE, scopes_json TEXT NOT NULL DEFAULT '[]', created_at DATETIME NOT NULL, last_used DATETIME)`); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatal(err)
	}
	s.Register(provider{})
	_, plain, err := s.Create("legacy", []string{"things:write"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Verify(plain, "things:write"); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(); err != nil { // idempotent
		t.Fatal(err)
	}
}
