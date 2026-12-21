package syncer

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/store"
)

// HLC is a Hybrid Logical Clock timestamp: (wall_ms, counter, device_id).
// Formatted strings are fixed-width so standard lexicographical comparison matches total order.
type HLC struct {
	WallMS   int64
	Counter  uint32
	DeviceID string
}

// String encodes HLC in lexicographically sortable canonical form: 0000000000000-000000-deviceID.
func (h HLC) String() string {
	return fmt.Sprintf("%013d-%06d-%s", h.WallMS, h.Counter, h.DeviceID)
}

// ParseHLC parses an HLC string; returns zero value and false if invalid.
func ParseHLC(s string) (HLC, bool) {
	parts := strings.SplitN(s, "-", 3)
	if len(parts) != 3 {
		return HLC{}, false
	}
	ms, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return HLC{}, false
	}
	cnt, err := strconv.ParseUint(parts[1], 10, 32)
	if err != nil {
		return HLC{}, false
	}
	return HLC{WallMS: ms, Counter: uint32(cnt), DeviceID: parts[2]}, true
}

// CompareHLC compares two canonical HLC strings (-1 if a < b, 0 if a == b, +1 if a > b).
func CompareHLC(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return -1
	}
	if b == "" {
		return 1
	}
	ha, oka := ParseHLC(a)
	hb, okb := ParseHLC(b)
	if !oka || !okb {
		if a < b {
			return -1
		}
		return 1
	}
	if ha.WallMS != hb.WallMS {
		if ha.WallMS < hb.WallMS {
			return -1
		}
		return 1
	}
	if ha.Counter != hb.Counter {
		if ha.Counter < hb.Counter {
			return -1
		}
		return 1
	}
	if ha.DeviceID < hb.DeviceID {
		return -1
	}
	if ha.DeviceID > hb.DeviceID {
		return 1
	}
	return 0
}

// Clock generates strictly monotonic HLC timestamps for one device.
type Clock struct {
	mu       sync.Mutex
	deviceID string
	lastMS   int64
	counter  uint32
	nowFunc  func() time.Time
}

// NewClock creates an HLC clock bound to deviceID.
func NewClock(deviceID string) *Clock {
	return &Clock{deviceID: deviceID, nowFunc: time.Now}
}

// SetNowFunc overrides the clock's time source (primarily for deterministic tests).
func (c *Clock) SetNowFunc(fn func() time.Time) {
	c.mu.Lock()
	c.nowFunc = fn
	c.mu.Unlock()
}

// Next issues the next local HLC timestamp.
func (c *Clock) Next() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	nowMS := c.nowFunc().UTC().UnixMilli()
	if nowMS > c.lastMS {
		c.lastMS = nowMS
		c.counter = 0
	} else {
		c.counter++
	}
	return HLC{WallMS: c.lastMS, Counter: c.counter, DeviceID: c.deviceID}.String()
}

// Observe advances the local clock to stay causally ahead of a remote HLC.
func (c *Clock) Observe(remote string) {
	rh, ok := ParseHLC(remote)
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	nowMS := c.nowFunc().UTC().UnixMilli()
	switch {
	case nowMS > c.lastMS && nowMS > rh.WallMS:
		c.lastMS = nowMS
		c.counter = 0
	case rh.WallMS > c.lastMS:
		c.lastMS = rh.WallMS
		c.counter = rh.Counter + 1
	case rh.WallMS == c.lastMS:
		if rh.Counter >= c.counter {
			c.counter = rh.Counter + 1
		}
	}
}

// EffectiveLocalHLC returns the HLC representing the local entity's latest version for LWW comparison.
// When base.LocalDirty is false, it returns base.BaseHLC.
// When base.LocalDirty is true (unpushed local edit), it uses the exact LocalHLC stamped at edit time
// (falling back to synthesizing from base.UpdatedAt for legacy rows without LocalHLC), guaranteed to
// be causally newer than base.BaseHLC.
func EffectiveLocalHLC(base *store.SyncState, localDeviceID string) string {
	if base == nil {
		return ""
	}
	if !base.LocalDirty {
		return base.BaseHLC
	}
	var cand HLC
	if parsed, ok := ParseHLC(base.LocalHLC); ok {
		cand = parsed
	} else {
		cand = HLC{
			WallMS:   base.UpdatedAt.UTC().UnixMilli(),
			Counter:  0,
			DeviceID: localDeviceID,
		}
	}
	if bh, ok := ParseHLC(base.BaseHLC); ok {
		if cand.WallMS < bh.WallMS {
			cand.WallMS = bh.WallMS
			cand.Counter = bh.Counter + 1
		} else if cand.WallMS == bh.WallMS && cand.Counter <= bh.Counter {
			cand.Counter = bh.Counter + 1
		}
	}
	return cand.String()
}

// RecordTime returns the best-known edit timestamp for a remote ChangeRecord:
// prefers rec.At, then the WallMS component of rec.HLC, and finally time.Now().UTC().
func RecordTime(rec ChangeRecord) time.Time {
	if !rec.At.IsZero() {
		return rec.At.UTC()
	}
	if h, ok := ParseHLC(rec.HLC); ok && h.WallMS > 0 {
		return time.UnixMilli(h.WallMS).UTC()
	}
	return time.Now().UTC()
}

// HLCTime returns the UTC timestamp encoded in an HLC string (or zero if invalid).
func HLCTime(hlc string) time.Time {
	if h, ok := ParseHLC(hlc); ok && h.WallMS > 0 {
		return time.UnixMilli(h.WallMS).UTC()
	}
	return time.Time{}
}
