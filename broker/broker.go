// Package broker implements the Capability & Slot Broker for the Workbench Host Kernel.
//
// It decouples cross-module communication so modules never hold struct pointers to one another,
// enforces 4-gate anti-Confused-Deputy authorization, detects synchronous call cycles, and mounts
// /api/broker/v1/* endpoints for frontend modules, ESM plugins, and external connectors.
package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"
	"github.com/tp-life/dashbord/pkg/workbench/module"
)

const (
	MaxCallDepth   = 4
	DefaultTimeout = 5 * time.Second
	MaxTimeout     = 30 * time.Second
)

var (
	ErrCapabilityUnavailable = errors.New("ERR_CAPABILITY_UNAVAILABLE")
	ErrCapabilityDenied      = errors.New("ERR_CAPABILITY_DENIED")
	ErrCapabilityCycle       = errors.New("ERR_CAPABILITY_CYCLE")
	ErrCapabilityTimeout     = errors.New("ERR_CAPABILITY_TIMEOUT")
)

var capIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*\.[a-z0-9_.]+\.v[1-9][0-9]*$`)

// Caller describes the module invoking a capability.
type Caller struct {
	ID       string   // e.g. "pomodoro" or "shell"
	Kind     string   // module.KindBuiltin | module.KindPlugin | module.KindConnector | module.KindSystem
	Grants   []string // granted permissions for non-builtin callers, e.g. ["cap:bookmarks.quick_save.v1"]
	Internal bool     // true when invoked by trusted compiled Go code or the authenticated panel owner UI
}

type HandlerFunc func(ctx context.Context, caller Caller, input json.RawMessage) (any, error)

type registeredCap struct {
	providerID string
	spec       module.CapabilitySpec
	handler    HandlerFunc
}

type chainKey struct{}

type Broker struct {
	mu             sync.RWMutex
	caps           map[string]registeredCap
	slots          map[string]module.SlotSpec
	slotItems      map[string][]RegisteredSlotItem
	moduleEnabled  func(id string) bool
	allowPrivExec  func() bool
}

type RegisteredSlotItem struct {
	ContributorID string                  `json:"contributor_id"`
	Contribution  module.SlotContribution `json:"contribution"`
}

func New(moduleEnabled func(id string) bool, allowPrivExec func() bool) *Broker {
	return &Broker{
		caps:          make(map[string]registeredCap),
		slots:         make(map[string]module.SlotSpec),
		slotItems:     make(map[string][]RegisteredSlotItem),
		moduleEnabled: moduleEnabled,
		allowPrivExec: allowPrivExec,
	}
}

// Provide registers a versioned capability handler owned by providerID.
func (b *Broker) Provide(providerID string, spec module.CapabilitySpec, handler HandlerFunc) error {
	if !capIDRe.MatchString(spec.ID) {
		return fmt.Errorf("broker: invalid capability id %q (want <module>.<action>.v<N>)", spec.ID)
	}
	if spec.Visibility == "" {
		spec.Visibility = "public"
	}
	if spec.Effect == "" {
		spec.Effect = "read"
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.caps[spec.ID] = registeredCap{
		providerID: providerID,
		spec:       spec,
		handler:    handler,
	}
	return nil
}

// RegisterSlot declares a typed UI/data extension slot owned by a module.
func (b *Broker) RegisterSlot(ownerID string, slot module.SlotSpec) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.slots[slot.ID] = slot
}

// ContributeSlot attaches an action/card contribution to a target slot.
func (b *Broker) ContributeSlot(contributorID string, item module.SlotContribution) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.slotItems[item.Target] = append(b.slotItems[item.Target], RegisteredSlotItem{
		ContributorID: contributorID,
		Contribution:  item,
	})
}

func (b *Broker) isEnabled(id string) bool {
	if id == "" || id == "shell" || b.moduleEnabled == nil {
		return true
	}
	return b.moduleEnabled(id)
}

// Call executes capabilityID on behalf of caller after verifying all 4 security gates and cycle bounds.
func (b *Broker) Call(ctx context.Context, caller Caller, capabilityID string, input json.RawMessage) (any, error) {
	b.mu.RLock()
	entry, exists := b.caps[capabilityID]
	b.mu.RUnlock()
	if !exists {
		return nil, fmt.Errorf("%w: %s is not registered", ErrCapabilityUnavailable, capabilityID)
	}

	// Gate 1: Both caller and provider modules must be active on this device.
	if !b.isEnabled(caller.ID) || !b.isEnabled(entry.providerID) {
		return nil, fmt.Errorf("%w: module disabled", ErrCapabilityUnavailable)
	}

	// Gate 2: Visibility boundary ("compiled_only" blocks runtime plugins & external connectors).
	if entry.spec.Visibility == "compiled_only" && !caller.Internal && caller.Kind != module.KindBuiltin && caller.Kind != module.KindSystem {
		return nil, fmt.Errorf("%w: %s is restricted to compiled modules", ErrCapabilityDenied, capabilityID)
	}

	// Gate 3: Explicit capability grant check for untrusted/sandboxed callers (Confused-Deputy guard).
	if !caller.Internal && caller.Kind != module.KindBuiltin && caller.Kind != module.KindSystem {
		wantGrant := "cap:" + capabilityID
		granted := false
		for _, g := range caller.Grants {
			if g == wantGrant || g == "cap:*" {
				granted = true
				break
			}
		}
		if !granted {
			return nil, fmt.Errorf("%w: caller %q lacks grant %q", ErrCapabilityDenied, caller.ID, wantGrant)
		}
	}

	// Gate 4: Host runtime profile gate (privileged capabilities blocked in server mode without ALLOW_EXEC).
	if entry.spec.Effect == "privileged" && b.allowPrivExec != nil && !b.allowPrivExec() {
		return nil, fmt.Errorf("%w: privileged capability %s disabled in current server profile", ErrCapabilityDenied, capabilityID)
	}

	// Cycle & call-depth guard.
	chain, _ := ctx.Value(chainKey{}).([]string)
	if len(chain) >= MaxCallDepth {
		return nil, fmt.Errorf("%w: max depth %d exceeded", ErrCapabilityCycle, MaxCallDepth)
	}
	for _, prev := range chain {
		if prev == capabilityID {
			return nil, fmt.Errorf("%w: %v -> %s", ErrCapabilityCycle, chain, capabilityID)
		}
	}
	nextCtx := context.WithValue(ctx, chainKey{}, append(append([]string(nil), chain...), capabilityID))

	if _, hasDeadline := nextCtx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		nextCtx, cancel = context.WithTimeout(nextCtx, DefaultTimeout)
		defer cancel()
	}

	type callRes struct {
		val any
		err error
	}
	ch := make(chan callRes, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- callRes{err: fmt.Errorf("capability %s panic: %v", capabilityID, r)}
			}
		}()
		val, err := entry.handler(nextCtx, caller, input)
		ch <- callRes{val: val, err: err}
	}()

	select {
	case out := <-ch:
		return out.val, out.err
	case <-nextCtx.Done():
		return nil, fmt.Errorf("%w: %s", ErrCapabilityTimeout, capabilityID)
	}
}

type CapabilityStatus struct {
	module.CapabilitySpec
	ProviderID string `json:"provider_id"`
	Available  bool   `json:"available"`
}

func (b *Broker) ListCapabilities() []CapabilityStatus {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]CapabilityStatus, 0, len(b.caps))
	for _, c := range b.caps {
		avail := b.isEnabled(c.providerID)
		if c.spec.Effect == "privileged" && b.allowPrivExec != nil && !b.allowPrivExec() {
			avail = false
		}
		out = append(out, CapabilityStatus{
			CapabilitySpec: c.spec,
			ProviderID:     c.providerID,
			Available:      avail,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (b *Broker) ListSlots() map[string][]RegisteredSlotItem {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make(map[string][]RegisteredSlotItem, len(b.slotItems))
	for target, items := range b.slotItems {
		filtered := make([]RegisteredSlotItem, 0, len(items))
		for _, it := range items {
			if b.isEnabled(it.ContributorID) {
				filtered = append(filtered, it)
			}
		}
		out[target] = filtered
	}
	return out
}

// Mount registers /broker/v1/* routes on the authenticated /api router.
func (b *Broker) Mount(r chi.Router) {
	r.Get("/broker/v1/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"capabilities": b.ListCapabilities()})
	})
	r.Get("/broker/v1/slots", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"slots": b.ListSlots()})
	})
	r.Post("/broker/v1/call", b.handleHTTPBrokerCall)
}

func (b *Broker) handleHTTPBrokerCall(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Capability string          `json:"capability"`
		CallerID   string          `json:"caller_id,omitempty"`
		CallerKind string          `json:"caller_kind,omitempty"`
		Grants     []string        `json:"grants,omitempty"`
		Input      json.RawMessage `json:"input"`
		TimeoutMs  int             `json:"timeout_ms,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("invalid broker request payload"))
		return
	}
	caller := Caller{
		ID:       body.CallerID,
		Kind:     body.CallerKind,
		Grants:   body.Grants,
		Internal: body.CallerKind == "" || body.CallerKind == module.KindBuiltin || body.CallerKind == module.KindSystem,
	}
	if caller.ID == "" {
		caller.ID = "shell"
	}

	timeout := DefaultTimeout
	if body.TimeoutMs > 0 {
		timeout = time.Duration(body.TimeoutMs) * time.Millisecond
		if timeout > MaxTimeout {
			timeout = MaxTimeout
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	res, err := b.Call(ctx, caller, body.Capability, body.Input)
	if err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, ErrCapabilityUnavailable):
			code = http.StatusServiceUnavailable
		case errors.Is(err, ErrCapabilityDenied):
			code = http.StatusForbidden
		case errors.Is(err, ErrCapabilityCycle):
			code = http.StatusConflict
		case errors.Is(err, ErrCapabilityTimeout):
			code = http.StatusGatewayTimeout
		}
		httpx.WriteErr(w, code, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}
