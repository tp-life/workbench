package httpx

import (
	"errors"
	"net/url"
	"sync"
	"time"
)

// ErrCircuitOpen is returned when an upstream host or source is cooling down after consecutive failures.
var ErrCircuitOpen = errors.New("数据源暂时熔断")

// BreakerStatus summarizes the runtime health of one tracked key.
type BreakerStatus struct {
	Fails     int        `json:"fails"`
	Open      bool       `json:"open"`
	OpenUntil *time.Time `json:"open_until,omitempty"`
	LastOKAt  *time.Time `json:"last_ok_at,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

// HostBreaker tracks consecutive failures per upstream host or source ID with optional
// exponential backoff so broken endpoints fail fast instead of stalling requests.
type HostBreaker struct {
	mu          sync.Mutex
	hosts       map[string]*hostState
	thresh      int
	cooldown    time.Duration
	maxCooldown time.Duration
	now         func() time.Time
}

type hostState struct {
	fails     int
	openUntil time.Time
	lastOK    time.Time
	lastErr   string
}

// NewHostBreaker creates a circuit breaker that opens after threshold consecutive failures
// for cooldown (with exponential backoff up to maxCooldown when maxCooldown > cooldown).
func NewHostBreaker(threshold int, cooldown time.Duration) *HostBreaker {
	if threshold <= 0 {
		threshold = 2
	}
	return &HostBreaker{
		hosts:       map[string]*hostState{},
		thresh:      threshold,
		cooldown:    cooldown,
		maxCooldown: cooldown,
		now:         time.Now,
	}
}

// WithMaxCooldown enables exponential backoff up to maxCooldown on repeated failures.
func (b *HostBreaker) WithMaxCooldown(maxCooldown time.Duration) *HostBreaker {
	if maxCooldown > b.cooldown {
		b.maxCooldown = maxCooldown
	}
	return b
}

// SetClock overrides the clock (for deterministic tests).
func (b *HostBreaker) SetClock(fn func() time.Time) {
	b.mu.Lock()
	b.now = fn
	b.mu.Unlock()
}

// HostOf extracts the hostname from rawURL.
func HostOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// timeReached reports whether now has reached or passed target using both monotonic and wall
// clocks, so cooldowns still expire across system sleep/suspend when CLOCK_MONOTONIC pauses.
func timeReached(now, target time.Time) bool {
	return now.After(target) || now.Round(0).After(target.Round(0))
}

// Allow reports whether requests to key should proceed.
func (b *HostBreaker) Allow(key string) bool {
	if b == nil || key == "" {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.hosts[key]
	if !ok || st.openUntil.IsZero() {
		return true
	}
	if timeReached(b.now(), st.openUntil) {
		st.openUntil = time.Time{}
		if st.fails >= b.thresh {
			st.fails = b.thresh - 1
		}
		return true
	}
	return false
}

// Reset clears any open circuit and failure count for key so the next request probes immediately.
func (b *HostBreaker) Reset(key string) {
	if b == nil || key == "" {
		return
	}
	b.mu.Lock()
	delete(b.hosts, key)
	b.mu.Unlock()
}

// ResetAll clears all tracked host breaker states.
func (b *HostBreaker) ResetAll() {
	if b == nil {
		return
	}
	b.mu.Lock()
	clear(b.hosts)
	b.mu.Unlock()
}

// RecordOK resets failure counters for key and records the success time.
func (b *HostBreaker) RecordOK(key string) {
	if b == nil || key == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.hosts[key]
	if !ok {
		st = &hostState{}
		b.hosts[key] = st
	}
	st.fails = 0
	st.openUntil = time.Time{}
	st.lastOK = b.now().UTC()
	st.lastErr = ""
}

// RecordFail increments the failure counter and opens the circuit when threshold is reached.
func (b *HostBreaker) RecordFail(key string, errMsg ...string) {
	if b == nil || key == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.hosts[key]
	if !ok {
		st = &hostState{}
		b.hosts[key] = st
	}
	st.fails++
	if len(errMsg) > 0 && errMsg[0] != "" {
		st.lastErr = errMsg[0]
	}
	if st.fails >= b.thresh {
		shift := st.fails - b.thresh
		if shift > 10 {
			shift = 10
		}
		cd := b.cooldown << shift
		if cd > b.maxCooldown {
			cd = b.maxCooldown
		}
		st.openUntil = b.now().Add(cd)
	}
}

// Status returns a snapshot of the breaker state for key.
func (b *HostBreaker) Status(key string) BreakerStatus {
	if b == nil || key == "" {
		return BreakerStatus{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.hosts[key]
	if !ok {
		return BreakerStatus{}
	}
	out := BreakerStatus{Fails: st.fails, LastError: st.lastErr}
	if !st.lastOK.IsZero() {
		t := st.lastOK
		out.LastOKAt = &t
	}
	if !st.openUntil.IsZero() && !timeReached(b.now(), st.openUntil) {
		t := st.openUntil
		out.Open = true
		out.OpenUntil = &t
	}
	return out
}
