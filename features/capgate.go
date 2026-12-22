package features

import (
	"net/http"
	"regexp"
	"strings"
	"sync"
)

// CapRule maps API routes to the host capability they need. Pattern uses chi syntax relative to
// /api: {param} matches one segment, a trailing /* matches the rest of the path. An empty Method
// matches every method. Hosts and modules register their own rules; the kernel ships none.
type CapRule struct {
	Method  string
	Pattern string
	Cap     string
}

type compiledRule struct {
	CapRule
	re *regexp.Regexp
}

// CapGate enforces capability rules on /api requests (403 capability_unavailable).
type CapGate struct {
	caps *Capabilities

	mu    sync.RWMutex
	rules []compiledRule
}

// NewCapGate returns a gate over caps with the given rules.
func NewCapGate(caps *Capabilities, rules ...CapRule) *CapGate {
	g := &CapGate{caps: caps}
	g.Add(rules...)
	return g
}

// Add registers more rules; earlier rules win when several match.
func (g *CapGate) Add(rules ...CapRule) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, r := range rules {
		g.rules = append(g.rules, compiledRule{CapRule: r, re: PatternRegexp(r.Pattern)})
	}
}

// Rules returns the registered rules in match order.
func (g *CapGate) Rules() []CapRule {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]CapRule, len(g.rules))
	for i, r := range g.rules {
		out[i] = r.CapRule
	}
	return out
}

// For returns the capability an /api request needs (apiPath without the /api prefix), or "".
func (g *CapGate) For(method, apiPath string) string {
	if g == nil {
		return ""
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	for _, r := range g.rules {
		if r.Method != "" && r.Method != method {
			continue
		}
		if r.re.MatchString(apiPath) {
			return r.Cap
		}
	}
	return ""
}

// Middleware rejects /api requests whose capability is unavailable on this host. Mount it on the
// /api router (paths are matched with the /api prefix trimmed).
func (g *CapGate) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g != nil && g.caps != nil {
			if id := g.For(r.Method, strings.TrimPrefix(r.URL.Path, "/api")); id != "" {
				if cp := g.caps.Get(id); cp.Status != CapAvailable {
					WriteUnavailable(w, cp)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

var paramRe = regexp.MustCompile(`\{[^/}]+\}`)

// PatternRegexp compiles a chi-style route pattern ({param}, trailing /*) into an anchored regexp.
func PatternRegexp(p string) *regexp.Regexp {
	rest := strings.HasSuffix(p, "/*")
	p = strings.TrimSuffix(p, "/*")
	parts := paramRe.Split(p, -1)
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	expr := strings.Join(parts, `[^/]+`)
	if rest {
		expr += `(/.*)?`
	}
	return regexp.MustCompile("^" + expr + "/?$")
}
