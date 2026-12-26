package module

import (
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
)

var createTableRE = regexp.MustCompile(`(?i)\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?["` + "`" + `\[]?([a-zA-Z_][a-zA-Z0-9_]*)["` + "`" + `\]]?`)

// ExtractSQLTables returns the sorted, unique table names created by DDL statements in sqlTexts.
func ExtractSQLTables(sqlTexts ...string) []string {
	seen := map[string]bool{}
	for _, s := range sqlTexts {
		for _, match := range createTableRE.FindAllStringSubmatch(s, -1) {
			if len(match) > 1 && match[1] != "" {
				seen[match[1]] = true
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// CollectRouteSurface invokes mount on a throwaway chi.Router and returns the sorted unique
// top-level route prefixes (e.g. "/items") and total mounted HTTP method+route count.
func CollectRouteSurface(mount func(chi.Router)) (prefixes []string, count int) {
	if mount == nil {
		return nil, 0
	}
	r := chi.NewRouter()
	func() {
		defer func() { _ = recover() }()
		mount(r)
	}()
	seen := map[string]bool{}
	_ = chi.Walk(r, func(method string, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == "" || route == "" {
			return nil
		}
		count++
		trimmed := strings.TrimPrefix(route, "/")
		if seg, _, _ := strings.Cut(trimmed, "/"); seg != "" {
			seen["/"+seg] = true
		} else {
			seen["/"] = true
		}
		return nil
	})
	if len(seen) == 0 {
		return nil, count
	}
	prefixes = make([]string, 0, len(seen))
	for p := range seen {
		prefixes = append(prefixes, p)
	}
	sort.Strings(prefixes)
	return prefixes, count
}
