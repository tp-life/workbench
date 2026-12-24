package broker

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"

	"github.com/tp-life/workbench/module"
)

// ExtensionSpec declares a one-to-many aggregation point (see module.ExtensionPointSpec).
type ExtensionSpec = module.ExtensionPointSpec

type extensionPoint struct {
	ownerID string
	spec    ExtensionSpec
}

type extensionContribution struct {
	contributorID string
	handler       HandlerFunc
	local         LocalHandlerFunc // set by ExtensionPoint.Contribute: takes the request type in-process
}

// ExtensionResult is one contributor's answer to CollectExtensions. A failing contributor reports
// Err without affecting the others.
type ExtensionResult[Res any] struct {
	ContributorID string
	Value         Res
	Err           error
}

// RegisterExtensionPoint declares an aggregation point owned by ownerID. Contributions may be
// attached before or after the point is declared.
func (b *Broker) RegisterExtensionPoint(ownerID string, spec ExtensionSpec) error {
	if !ValidCapabilityID(spec.ID) {
		return fmt.Errorf("broker: invalid extension point id %q (want <module>.<name>.v<N>)", spec.ID)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.extPoints[spec.ID] = extensionPoint{ownerID: ownerID, spec: spec}
	return nil
}

// ContributeExtension attaches contributorID's JSON handler to extensionPointID (replacing an
// earlier contribution by the same contributor).
func (b *Broker) ContributeExtension(contributorID, extensionPointID string, handler HandlerFunc) error {
	return b.contributeExtension(contributorID, extensionPointID, handler, nil)
}

func (b *Broker) contributeExtension(contributorID, pointID string, handler HandlerFunc, local LocalHandlerFunc) error {
	if contributorID == "" || handler == nil {
		return fmt.Errorf("broker: extension contribution to %q needs a contributor and a handler", pointID)
	}
	if !ValidCapabilityID(pointID) {
		return fmt.Errorf("broker: invalid extension point id %q", pointID)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.extContribs[pointID]
	out := make([]extensionContribution, 0, len(list)+1)
	for _, c := range list {
		if c.contributorID != contributorID {
			out = append(out, c)
		}
	}
	b.extContribs[pointID] = append(out, extensionContribution{contributorID: contributorID, handler: handler, local: local})
	return nil
}

// CollectExtensions asks every enabled contributor of extensionPointID for its answer to req, in
// parallel, each under its own timeout and panic isolation. Disabled contributors are skipped;
// results are ordered by contributor ID. It fails only when the point itself is unavailable (not
// declared, or its owner or the caller is switched off) or the call chain would cycle.
func CollectExtensions[Req, Res any](ctx context.Context, b *Broker, callerID, extensionPointID string, req Req) ([]ExtensionResult[Res], error) {
	if b == nil {
		return nil, fmt.Errorf("%w: %s (no broker)", ErrCapabilityUnavailable, extensionPointID)
	}
	b.mu.RLock()
	point, declared := b.extPoints[extensionPointID]
	contribs := append([]extensionContribution(nil), b.extContribs[extensionPointID]...)
	b.mu.RUnlock()
	if !declared {
		return nil, fmt.Errorf("%w: extension point %s is not registered", ErrCapabilityUnavailable, extensionPointID)
	}
	if !b.isEnabled(callerID) || !b.isEnabled(point.ownerID) {
		return nil, fmt.Errorf("%w: %w", ErrCapabilityUnavailable, module.ErrModuleDisabled)
	}
	chain, _ := ctx.Value(chainKey{}).([]string)
	if len(chain) >= MaxCallDepth {
		return nil, fmt.Errorf("%w: max depth %d exceeded", ErrCapabilityCycle, MaxCallDepth)
	}
	for _, prev := range chain {
		if prev == extensionPointID {
			return nil, fmt.Errorf("%w: %v -> %s", ErrCapabilityCycle, chain, extensionPointID)
		}
	}
	ctx = context.WithValue(ctx, chainKey{}, append(append([]string(nil), chain...), extensionPointID))

	active := contribs[:0:0]
	for _, c := range contribs {
		if b.isEnabled(c.contributorID) {
			active = append(active, c)
		}
	}
	sort.Slice(active, func(i, j int) bool { return active[i].contributorID < active[j].contributorID })

	var raw json.RawMessage
	needJSON := false
	for _, c := range active {
		if c.local == nil {
			needJSON = true
		}
	}
	if needJSON {
		var err error
		if raw, err = json.Marshal(req); err != nil {
			return nil, fmt.Errorf("broker: encode %s request: %w", extensionPointID, err)
		}
	}

	caller := BuiltinCaller(callerID)
	out := make([]ExtensionResult[Res], len(active))
	var wg sync.WaitGroup
	for i, c := range active {
		wg.Add(1)
		go func() {
			defer wg.Done()
			val, err := runIsolated(ctx, extensionPointID+"@"+c.contributorID, func(ctx context.Context) (any, error) {
				if c.local != nil {
					return c.local(ctx, caller, req)
				}
				return c.handler(ctx, caller, raw)
			})
			res := ExtensionResult[Res]{ContributorID: c.contributorID, Err: err}
			if err == nil {
				res.Value, res.Err = convertResult[Res](val)
			}
			out[i] = res
		}()
	}
	wg.Wait()
	return out, nil
}

// ExtensionPoint is a typed descriptor for an aggregation point (see Capability).
type ExtensionPoint[Req, Res any] struct {
	ID string
}

// Ext returns the ExtensionPoint descriptor for id.
func Ext[Req, Res any](id string) ExtensionPoint[Req, Res] { return ExtensionPoint[Req, Res]{ID: id} }

// Declare registers the point as owned by ownerID (spec.ID may be empty; it must not differ).
func (p ExtensionPoint[Req, Res]) Declare(b *Broker, ownerID string, spec ExtensionSpec) error {
	if spec.ID == "" {
		spec.ID = p.ID
	}
	if spec.ID != p.ID {
		return fmt.Errorf("broker: extension spec id %q does not match descriptor %q", spec.ID, p.ID)
	}
	return b.RegisterExtensionPoint(ownerID, spec)
}

// Contribute attaches fn as contributorID's handler.
func (p ExtensionPoint[Req, Res]) Contribute(b *Broker, contributorID string, fn func(ctx context.Context, caller Caller, req Req) (Res, error)) error {
	jsonHandler := func(ctx context.Context, caller Caller, input json.RawMessage) (any, error) {
		var req Req
		if len(input) > 0 && string(input) != "null" {
			if err := json.Unmarshal(input, &req); err != nil {
				return nil, fmt.Errorf("%s: invalid input: %w", p.ID, err)
			}
		}
		return fn(ctx, caller, req)
	}
	local := func(ctx context.Context, caller Caller, arg any) (any, error) {
		req, err := convertResult[Req](arg)
		if err != nil {
			return nil, fmt.Errorf("%s: invalid input: %w", p.ID, err)
		}
		return fn(ctx, caller, req)
	}
	return b.contributeExtension(contributorID, p.ID, jsonHandler, local)
}

// Collect gathers every enabled contributor's answer (see CollectExtensions).
func (p ExtensionPoint[Req, Res]) Collect(ctx context.Context, b *Broker, callerID string, req Req) ([]ExtensionResult[Res], error) {
	return CollectExtensions[Req, Res](ctx, b, callerID, p.ID, req)
}

// ExtensionContributor is one contributor in the topology.
type ExtensionContributor struct {
	ID        string `json:"id"`
	Available bool   `json:"available"`
}

// ExtensionPointStatus describes an aggregation point for /api/broker/v1/topology. Registered is
// false for contributions whose point nobody declared (a dangling contribution).
type ExtensionPointStatus struct {
	ExtensionSpec
	OwnerID        string                 `json:"owner_id"`
	OwnerAvailable bool                   `json:"owner_available"`
	Registered     bool                   `json:"registered"`
	Contributors   []ExtensionContributor `json:"contributors"`
}

// ListExtensionPoints returns every declared point plus any point that only has contributions.
func (b *Broker) ListExtensionPoints() []ExtensionPointStatus {
	b.mu.RLock()
	defer b.mu.RUnlock()
	ids := map[string]bool{}
	for id := range b.extPoints {
		ids[id] = true
	}
	for id := range b.extContribs {
		ids[id] = true
	}
	out := make([]ExtensionPointStatus, 0, len(ids))
	for id := range ids {
		st := ExtensionPointStatus{ExtensionSpec: ExtensionSpec{ID: id, Title: id}, Contributors: []ExtensionContributor{}}
		if p, ok := b.extPoints[id]; ok {
			st.ExtensionSpec, st.OwnerID, st.Registered = p.spec, p.ownerID, true
			st.OwnerAvailable = b.isEnabled(p.ownerID)
		}
		for _, c := range b.extContribs[id] {
			st.Contributors = append(st.Contributors, ExtensionContributor{ID: c.contributorID, Available: b.isEnabled(c.contributorID)})
		}
		sort.Slice(st.Contributors, func(i, j int) bool { return st.Contributors[i].ID < st.Contributors[j].ID })
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
