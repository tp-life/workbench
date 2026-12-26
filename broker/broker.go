// Package broker implements the Capability & Slot Broker for the Workbench Host Kernel.
//
// Modules register versioned capabilities (<module>.<action>.v<N>) and typed extension slots
// without holding concrete struct pointers to each other. Every cross-module call passes four
// security gates (module active check, compiled_only visibility isolation, explicit cap:<id>
// caller grant, and host capability/profile gate), cycle/depth bounds (MaxCallDepth = 4),
// timeout/panic isolation, zero-copy local fast-path (CallLocal), and live telemetry exposed
// at /api/broker/v1/*.
package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
)

const (
	MaxCallDepth   = 4
	DefaultTimeout = 10 * time.Second
	MaxTimeout     = 45 * time.Second
)

var (
	ErrCapabilityUnavailable = errors.New("ERR_CAPABILITY_UNAVAILABLE")
	ErrCapabilityDenied      = errors.New("ERR_CAPABILITY_DENIED")
	ErrCapabilityCycle       = errors.New("ERR_CAPABILITY_CYCLE")
	ErrCapabilityTimeout     = errors.New("ERR_CAPABILITY_TIMEOUT")
	ErrUndeclaredConsumer    = errors.New("ERR_UNDECLARED_CONSUMER")
)

var CapIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*\.[a-z0-9_.]+\.v[1-9][0-9]*$`)

// ValidCapabilityID reports whether id matches <module>.<domain_action>.v<N>.
func ValidCapabilityID(id string) bool {
	return CapIDPattern.MatchString(id)
}

// Caller identifies the invoking module, plugin, or external connector.
type Caller struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"` // module.KindBuiltin | module.KindPlugin | module.KindConnector | module.KindSystem
	Grants   []string `json:"grants,omitempty"`
	Internal bool     `json:"-"` // true when invoked by compiled Go modules or authenticated panel UI
}

// BuiltinCaller constructs a trusted compiled-module Caller descriptor.
func BuiltinCaller(id string) Caller {
	return Caller{ID: id, Kind: module.KindBuiltin, Internal: true}
}

// HandlerFunc handles JSON-serialized capability invocations (HTTP / plugin / cross-module).
type HandlerFunc func(ctx context.Context, caller Caller, input json.RawMessage) (any, error)

// LocalHandlerFunc handles zero-copy in-process Go capability invocations while still passing all 4 security gates.
type LocalHandlerFunc func(ctx context.Context, caller Caller, arg any) (any, error)

type registeredCap struct {
	providerID   string
	spec         module.CapabilitySpec
	handler      HandlerFunc
	localHandler LocalHandlerFunc
	typed        bool // registered through a Capability descriptor: its local handler takes the request type
	callCount    int64
	lastCalledAt time.Time
	lastCaller   string
	consumers    map[string]bool
}

type RegisteredSlot struct {
	OwnerID string          `json:"owner_id"`
	Spec    module.SlotSpec `json:"spec"`
}

type RegisteredSlotItem struct {
	ContributorID string                  `json:"contributor_id"`
	Contribution  module.SlotContribution `json:"contribution"`
}

type chainKey struct{}

// Broker coordinates capabilities and typed extension slots across builtin modules, plugins, and connectors.
type Broker struct {
	mu               sync.RWMutex
	caps             map[string]*registeredCap
	pendingConsumers map[string]map[string]bool
	slots            map[string]RegisteredSlot
	slotItems        map[string][]RegisteredSlotItem
	extPoints        map[string]extensionPoint
	extContribs      map[string][]extensionContribution
	moduleEnabled    func(id string) bool
	allowPrivExec    func() bool
	hostCapCheck     func(hostCap string) error
	declMode         module.DeclarationMode
	consumerCheck    func(callerID, capabilityID string) bool
}

var (
	_ module.Module    = (*Broker)(nil)
	_ module.Describer = (*Broker)(nil)
)

// New creates a CapabilityBroker. The optional third argument supplies a host-capability check
// (Gate 4 `RequiredHostCap`); omitting it keeps 2-argument callers backward-compatible.
func New(
	moduleEnabled func(id string) bool,
	allowPrivExec func() bool,
	hostCapCheck ...func(hostCap string) error,
) *Broker {
	var hcc func(string) error
	if len(hostCapCheck) > 0 {
		hcc = hostCapCheck[0]
	}
	return &Broker{
		caps:             make(map[string]*registeredCap),
		pendingConsumers: make(map[string]map[string]bool),
		slots:            make(map[string]RegisteredSlot),
		slotItems:        make(map[string][]RegisteredSlotItem),
		extPoints:        make(map[string]extensionPoint),
		extContribs:      make(map[string][]extensionContribution),
		moduleEnabled:    moduleEnabled,
		allowPrivExec:    allowPrivExec,
		hostCapCheck:     hcc,
	}
}

func (b *Broker) ID() string { return "broker" }

func (b *Broker) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              "broker",
		Title:           "模块能力与插槽总线",
		Description:     "跨模块版本化能力路由、四重防越权门控与类型化扩展槽注册表",
		Kind:            module.KindSystem,
		Enabled:         true,
		State:           "ok",
	}
}

func (b *Broker) Close() error { return nil }

// SetHostCapCheck configures or updates the Gate 4 host-capability verifier.
func (b *Broker) SetHostCapCheck(fn func(hostCap string) error) {
	b.mu.Lock()
	b.hostCapCheck = fn
	b.mu.Unlock()
}

// SetConsumerCheck configures runtime enforcement of Manifest.Consumes for compiled module callers.
func (b *Broker) SetConsumerCheck(mode module.DeclarationMode, fn func(callerID, capabilityID string) bool) {
	b.mu.Lock()
	b.declMode = mode
	b.consumerCheck = fn
	b.mu.Unlock()
}

// Provide registers a JSON capability handler owned by providerID.
func (b *Broker) Provide(providerID string, spec module.CapabilitySpec, handler HandlerFunc) error {
	return b.ProvideWithLocal(providerID, spec, handler, nil)
}

// ProvideWithLocal registers both a JSON handler (for HTTP/plugins) and an optional zero-copy Go handler.
func (b *Broker) ProvideWithLocal(
	providerID string,
	spec module.CapabilitySpec,
	handler HandlerFunc,
	localHandler LocalHandlerFunc,
) error {
	return b.provide(providerID, spec, handler, localHandler, false)
}

func (b *Broker) provide(providerID string, spec module.CapabilitySpec, handler HandlerFunc, localHandler LocalHandlerFunc, typed bool) error {
	if !ValidCapabilityID(spec.ID) {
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
	consumers := map[string]bool{}
	if prev := b.caps[spec.ID]; prev != nil {
		for k := range prev.consumers {
			consumers[k] = true
		}
	}
	if pending := b.pendingConsumers[spec.ID]; pending != nil {
		for k := range pending {
			consumers[k] = true
		}
		delete(b.pendingConsumers, spec.ID)
	}
	b.caps[spec.ID] = &registeredCap{
		providerID:   providerID,
		spec:         spec,
		handler:      handler,
		localHandler: localHandler,
		typed:        typed,
		consumers:    consumers,
	}
	return nil
}

// DeclareConsumer records that consumerID depends on capabilityID (order-independent for topology visualization).
func (b *Broker) DeclareConsumer(consumerID, capabilityID string) {
	if consumerID == "" || capabilityID == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if entry, ok := b.caps[capabilityID]; ok {
		entry.consumers[consumerID] = true
		return
	}
	if b.pendingConsumers[capabilityID] == nil {
		b.pendingConsumers[capabilityID] = make(map[string]bool)
	}
	b.pendingConsumers[capabilityID][consumerID] = true
}

// RegisterSlot declares an extension slot owned by ownerID.
func (b *Broker) RegisterSlot(ownerID string, slot module.SlotSpec) {
	if slot.ID == "" {
		return
	}
	if slot.Kind == "" {
		slot.Kind = "action"
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.slots[slot.ID] = RegisteredSlot{OwnerID: ownerID, Spec: slot}
}

// ContributeSlot attaches a structured action / slash / card contribution to a target slot.
func (b *Broker) ContributeSlot(contributorID string, item module.SlotContribution) {
	if item.Target == "" || item.ID == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.slotItems[item.Target]
	filtered := make([]RegisteredSlotItem, 0, len(list)+1)
	for _, existing := range list {
		if existing.ContributorID == contributorID && existing.Contribution.ID == item.ID {
			continue
		}
		filtered = append(filtered, existing)
	}
	b.slotItems[item.Target] = append(filtered, RegisteredSlotItem{
		ContributorID: contributorID,
		Contribution:  item,
	})
}

func (b *Broker) isEnabled(id string) bool {
	if id == "" || id == "shell" || id == "broker" || b.moduleEnabled == nil {
		return true
	}
	return b.moduleEnabled(id)
}

// LookupCapability returns the spec and availability of capabilityID, if registered.
func (b *Broker) LookupCapability(capabilityID string) (module.CapabilitySpec, string, bool, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	entry, ok := b.caps[capabilityID]
	if !ok {
		return module.CapabilitySpec{}, "", false, false
	}
	avail := b.entryAvailableLocked(entry)
	return entry.spec, entry.providerID, avail, true
}

func (b *Broker) entryAvailableLocked(entry *registeredCap) bool {
	if !b.isEnabled(entry.providerID) {
		return false
	}
	if entry.spec.Effect == "privileged" && b.allowPrivExec != nil && !b.allowPrivExec() {
		return false
	}
	if entry.spec.RequiredHostCap != "" && b.hostCapCheck != nil {
		if err := b.hostCapCheck(entry.spec.RequiredHostCap); err != nil {
			return false
		}
	}
	return true
}

func (b *Broker) checkGates(ctx context.Context, caller Caller, capabilityID string) (*registeredCap, context.Context, error) {
	b.mu.RLock()
	entry, exists := b.caps[capabilityID]
	allowPriv := b.allowPrivExec
	hostCapFn := b.hostCapCheck
	declMode := b.declMode
	consumerCheck := b.consumerCheck
	b.mu.RUnlock()
	if !exists {
		return nil, ctx, fmt.Errorf("%w: %s is not registered", ErrCapabilityUnavailable, capabilityID)
	}

	// Gate 1: Both caller and provider modules must be active on this device.
	if !b.isEnabled(caller.ID) || !b.isEnabled(entry.providerID) {
		return nil, ctx, fmt.Errorf("%w: %w", ErrCapabilityUnavailable, module.ErrModuleDisabled)
	}

	compiledCaller := caller.Internal || caller.Kind == module.KindBuiltin || caller.Kind == module.KindSystem

	// Declaration gate: compiled modules must declare consumed capabilities in Manifest.Consumes.
	if declMode != module.DeclarationOff && compiledCaller && caller.ID != "" && caller.ID != "shell" && caller.ID != entry.providerID && consumerCheck != nil {
		if !consumerCheck(caller.ID, capabilityID) {
			if declMode == module.DeclarationEnforce {
				return nil, ctx, fmt.Errorf("%w: module %q called %s without declaring it in Manifest.Consumes", ErrUndeclaredConsumer, caller.ID, capabilityID)
			}
			log.Printf("workbench: undeclared capability call: %s -> %s", caller.ID, capabilityID)
		}
	}

	// Gate 2: Visibility boundary ("compiled_only" blocks runtime ESM plugins & external connectors).
	if entry.spec.Visibility == "compiled_only" && !compiledCaller {
		return nil, ctx, fmt.Errorf("%w: %s is restricted to compiled modules", ErrCapabilityDenied, capabilityID)
	}

	// Gate 3: Explicit user capability grant check for non-compiled callers (anti-Confused-Deputy).
	if !compiledCaller {
		wantGrant := "cap:" + capabilityID
		granted := false
		for _, g := range caller.Grants {
			if g == wantGrant || g == "cap:*" {
				granted = true
				break
			}
		}
		if !granted {
			return nil, ctx, fmt.Errorf("%w: caller %q lacks permission %q", ErrCapabilityDenied, caller.ID, wantGrant)
		}
	}

	// Gate 4: Host runtime profile & capability gate.
	if entry.spec.Effect == "privileged" && allowPriv != nil && !allowPriv() {
		return nil, ctx, fmt.Errorf("%w: privileged capability %s disabled in current profile", ErrCapabilityDenied, capabilityID)
	}
	if entry.spec.RequiredHostCap != "" && hostCapFn != nil {
		if err := hostCapFn(entry.spec.RequiredHostCap); err != nil {
			return nil, ctx, fmt.Errorf("%w: %v", ErrCapabilityDenied, err)
		}
	}

	// Cycle & call-depth guard.
	chain, _ := ctx.Value(chainKey{}).([]string)
	if len(chain) >= MaxCallDepth {
		return nil, ctx, fmt.Errorf("%w: max depth %d exceeded", ErrCapabilityCycle, MaxCallDepth)
	}
	for _, prev := range chain {
		if prev == capabilityID {
			return nil, ctx, fmt.Errorf("%w: %v -> %s", ErrCapabilityCycle, chain, capabilityID)
		}
	}
	nextCtx := context.WithValue(ctx, chainKey{}, append(append([]string(nil), chain...), capabilityID))
	return entry, nextCtx, nil
}

func (b *Broker) recordTelemetry(entry *registeredCap, callerID string) {
	b.mu.Lock()
	entry.callCount++
	entry.lastCalledAt = time.Now()
	entry.lastCaller = callerID
	if callerID != "" && callerID != "shell" && callerID != entry.providerID {
		entry.consumers[callerID] = true
	}
	b.mu.Unlock()
}

// Call executes capabilityID with JSON payload on behalf of caller.
func (b *Broker) Call(ctx context.Context, caller Caller, capabilityID string, input json.RawMessage) (any, error) {
	entry, nextCtx, err := b.checkGates(ctx, caller, capabilityID)
	if err != nil {
		return nil, err
	}
	if entry.handler == nil {
		return nil, fmt.Errorf("%w: %s has no JSON handler", ErrCapabilityUnavailable, capabilityID)
	}

	val, err := runIsolated(nextCtx, capabilityID, func(ctx context.Context) (any, error) {
		return entry.handler(ctx, caller, input)
	})
	if err == nil {
		b.recordTelemetry(entry, caller.ID)
	}
	return val, err
}

// runIsolated runs fn on its own goroutine with panic isolation, under DefaultTimeout unless ctx
// already carries a deadline.
func runIsolated(ctx context.Context, id string, fn func(ctx context.Context) (any, error)) (any, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultTimeout)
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
				ch <- callRes{err: fmt.Errorf("capability %s panic: %v", id, r)}
			}
		}()
		val, err := fn(ctx)
		ch <- callRes{val: val, err: err}
	}()

	select {
	case out := <-ch:
		return out.val, out.err
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %s", ErrCapabilityTimeout, id)
	}
}

// CallLocal executes capabilityID in-process using its typed LocalHandlerFunc (or JSON fallback) after all 4 gates.
func (b *Broker) CallLocal(ctx context.Context, caller Caller, capabilityID string, arg any) (any, error) {
	entry, nextCtx, err := b.checkGates(ctx, caller, capabilityID)
	if err != nil {
		return nil, err
	}
	if entry.localHandler != nil {
		val, callErr := entry.localHandler(nextCtx, caller, arg)
		if callErr == nil {
			b.recordTelemetry(entry, caller.ID)
		}
		return val, callErr
	}
	raw, err := json.Marshal(arg)
	if err != nil {
		return nil, err
	}
	return b.Call(nextCtx, caller, capabilityID, raw)
}

type CapabilityStatus struct {
	module.CapabilitySpec
	ProviderID   string   `json:"provider_id"`
	Available    bool     `json:"available"`
	CallCount    int64    `json:"call_count"`
	LastCalledAt string   `json:"last_called_at,omitempty"`
	LastCaller   string   `json:"last_caller,omitempty"`
	Consumers    []string `json:"consumers"`
}

func (b *Broker) ListCapabilities() []CapabilityStatus {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]CapabilityStatus, 0, len(b.caps))
	for _, c := range b.caps {
		consumers := make([]string, 0, len(c.consumers))
		for k := range c.consumers {
			consumers = append(consumers, k)
		}
		sort.Strings(consumers)
		lastAt := ""
		if !c.lastCalledAt.IsZero() {
			lastAt = c.lastCalledAt.UTC().Format(time.RFC3339)
		}
		out = append(out, CapabilityStatus{
			CapabilitySpec: c.spec,
			ProviderID:     c.providerID,
			Available:      b.entryAvailableLocked(c),
			CallCount:      c.callCount,
			LastCalledAt:   lastAt,
			LastCaller:     c.lastCaller,
			Consumers:      consumers,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

type SlotTopologyItem struct {
	module.SlotSpec
	OwnerID        string               `json:"owner_id"`
	OwnerAvailable bool                 `json:"owner_available"`
	Contributions  []RegisteredSlotItem `json:"contributions"`
}

func (b *Broker) ListSlotTopology() []SlotTopologyItem {
	b.mu.RLock()
	defer b.mu.RUnlock()
	seen := map[string]bool{}
	out := make([]SlotTopologyItem, 0, len(b.slots))
	for id, reg := range b.slots {
		seen[id] = true
		items := b.activeSlotItemsLocked(id)
		out = append(out, SlotTopologyItem{
			SlotSpec:       reg.Spec,
			OwnerID:        reg.OwnerID,
			OwnerAvailable: b.isEnabled(reg.OwnerID),
			Contributions:  items,
		})
	}
	for target := range b.slotItems {
		if seen[target] {
			continue
		}
		out = append(out, SlotTopologyItem{
			SlotSpec:       module.SlotSpec{ID: target, Title: target, Kind: "action"},
			OwnerID:        "shell",
			OwnerAvailable: true,
			Contributions:  b.activeSlotItemsLocked(target),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (b *Broker) activeSlotItemsLocked(target string) []RegisteredSlotItem {
	raw := b.slotItems[target]
	out := make([]RegisteredSlotItem, 0, len(raw))
	for _, it := range raw {
		if b.isEnabled(it.ContributorID) {
			out = append(out, it)
		}
	}
	return out
}

func (b *Broker) ListSlots() map[string][]RegisteredSlotItem {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make(map[string][]RegisteredSlotItem, len(b.slotItems))
	for target := range b.slotItems {
		out[target] = b.activeSlotItemsLocked(target)
	}
	return out
}

// Mount registers /broker/v1/* routes on the authenticated /api router.
func (b *Broker) Mount(r chi.Router) {
	r.Get("/broker/v1/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"capabilities": b.ListCapabilities()})
	})
	r.Get("/broker/v1/slots", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"slots":       b.ListSlots(),
			"definitions": b.ListSlotTopology(),
		})
	})
	r.Get("/broker/v1/topology", func(w http.ResponseWriter, _ *http.Request) {
		caps := b.ListCapabilities()
		slots := b.ListSlotTopology()
		var totalCalls int64
		availCount := 0
		for _, c := range caps {
			totalCalls += c.CallCount
			if c.Available {
				availCount++
			}
		}
		exts := b.ListExtensionPoints()
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"capabilities": caps,
			"slots":        slots,
			"extensions":   exts,
			"stats": map[string]any{
				"total_capabilities":     len(caps),
				"available_capabilities": availCount,
				"total_slots":            len(slots),
				"total_extension_points": len(exts),
				"total_calls":            totalCalls,
			},
		})
	})
	r.Post("/broker/v1/call", b.handleHTTPBrokerCall)
}

// WriteBrokerError maps Broker sentinel errors to standard HTTP status codes.
func WriteBrokerError(w http.ResponseWriter, err error) {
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
}

func (b *Broker) handleHTTPBrokerCall(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Capability string          `json:"capability"`
		CallerID   string          `json:"caller_id,omitempty"`
		Input      json.RawMessage `json:"input"`
		TimeoutMs  int             `json:"timeout_ms,omitempty"`
	}
	const maxBrokerHTTPBody = 14 << 20
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBrokerHTTPBody)).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("invalid broker request payload"))
		return
	}
	callerID := body.CallerID
	if callerID == "" {
		callerID = "shell"
	}
	// Authenticated panel UI calls execute as trusted builtin/shell callers; sandboxed plugins &
	// connectors use their dedicated /api/{plugin,connector}-host/v1/{id}/capabilities/call endpoint
	// where caller identity and grants are loaded from the database rather than request JSON.
	caller := Caller{
		ID:       callerID,
		Kind:     module.KindBuiltin,
		Internal: true,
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
		WriteBrokerError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}
