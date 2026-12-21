package core

import (
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// IsAllowedHost blocks DNS-rebinding attacks: IP literals and localhost cannot be rebound, so
// they are always allowed; any other hostname must appear in allowedHosts.
func IsAllowedHost(hostport string, allowedHosts []string) bool {
	h := hostport
	if hh, _, err := net.SplitHostPort(hostport); err == nil {
		h = hh
	}
	h = strings.TrimSuffix(strings.Trim(h, "[]"), ".")
	if h == "" {
		return false
	}
	if strings.EqualFold(h, "localhost") || net.ParseIP(h) != nil {
		return true
	}
	for _, allowed := range allowedHosts {
		if strings.EqualFold(strings.TrimSpace(allowed), h) {
			return true
		}
	}
	return false
}

// ParseAllowedHosts splits a comma-separated host allowlist.
func ParseAllowedHosts(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ParseTrustedProxies parses a comma-separated list of proxy IPs or CIDRs.
func ParseTrustedProxies(raw string) []*net.IPNet {
	var out []*net.IPNet
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if !strings.Contains(p, "/") {
			if ip := net.ParseIP(p); ip != nil {
				bits := 128
				if ip.To4() != nil {
					ip = ip.To4()
					bits = 32
				}
				out = append(out, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			} else {
				log.Printf("忽略无效的可信代理地址: %q", p)
			}
			continue
		}
		if _, n, err := net.ParseCIDR(p); err == nil {
			out = append(out, n)
		} else {
			log.Printf("忽略无效的可信代理网段: %q", p)
		}
	}
	return out
}

// RemoteIP returns the direct TCP peer address without port.
func RemoteIP(r *http.Request) string {
	if h, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr)); err == nil {
		return h
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// FromTrustedProxy reports whether the direct peer falls inside trusted.
func FromTrustedProxy(r *http.Request, trusted []*net.IPNet) bool {
	if len(trusted) == 0 {
		return false
	}
	ip := net.ParseIP(RemoteIP(r))
	if ip == nil {
		return false
	}
	for _, n := range trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// ClientIP returns the right-most untrusted X-Forwarded-For entry when the request arrived through
// a trusted reverse proxy, otherwise the direct peer IP.
func ClientIP(r *http.Request, trusted []*net.IPNet) string {
	direct := RemoteIP(r)
	if !FromTrustedProxy(r, trusted) {
		return direct
	}
	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				hops = append(hops, p)
			}
		}
	}
	for i := len(hops) - 1; i >= 0; i-- {
		ip := net.ParseIP(hops[i])
		if ip == nil {
			break
		}
		isTrusted := false
		for _, n := range trusted {
			if n.Contains(ip) {
				isTrusted = true
				break
			}
		}
		if !isTrusted {
			return ip.String()
		}
	}
	return direct
}

// IsSecureRequest reports whether the client reached the server over HTTPS directly or through a
// trusted TLS-terminating reverse proxy.
func IsSecureRequest(r *http.Request, trusted []*net.IPNet) bool {
	if r.TLS != nil {
		return true
	}
	if !FromTrustedProxy(r, trusted) {
		return false
	}
	proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
	return strings.EqualFold(proto, "https")
}

// Default login throttling limits (5 failures -> 1 minute lockout).
const (
	DefaultLoginMaxFailures = 5
	DefaultLoginLockout     = time.Minute
)

type loginAttempt struct {
	failures    int
	lockedUntil time.Time
}

// LoginLimiter throttles password guessing per client address. Zero value is ready to use.
type LoginLimiter struct {
	MaxFailures int
	Lockout     time.Duration

	mu       sync.Mutex
	attempts map[string]*loginAttempt
}

func (l *LoginLimiter) maxFailures() int {
	if l.MaxFailures > 0 {
		return l.MaxFailures
	}
	return DefaultLoginMaxFailures
}

func (l *LoginLimiter) lockout() time.Duration {
	if l.Lockout > 0 {
		return l.Lockout
	}
	return DefaultLoginLockout
}

func (l *LoginLimiter) BlockedFor(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if a := l.attempts[key]; a != nil {
		if d := time.Until(a.lockedUntil); d > 0 {
			return d
		}
	}
	return 0
}

func (l *LoginLimiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.attempts == nil {
		l.attempts = make(map[string]*loginAttempt)
	}
	a := l.attempts[key]
	if a == nil {
		a = &loginAttempt{}
		l.attempts[key] = a
	}
	a.failures++
	if a.failures >= l.maxFailures() {
		a.failures = 0
		a.lockedUntil = time.Now().Add(l.lockout())
	}
}

func (l *LoginLimiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, key)
}
