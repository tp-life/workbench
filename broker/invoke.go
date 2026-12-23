package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/tp-life/workbench/module"
)

// Available reports whether capabilityID is registered AND currently usable: its provider is
// enabled on this device and its privilege / host-capability gates are satisfied. Callers use it to
// hide UI or skip optional work before Invoke (late binding: registration order does not matter).
func Available(b *Broker, capabilityID string) bool {
	if b == nil {
		return false
	}
	_, _, avail, ok := b.LookupCapability(capabilityID)
	return ok && avail
}

// Available is the method form of the package-level Available.
func (b *Broker) Available(capabilityID string) bool { return Available(b, capabilityID) }

// IsUnavailable reports whether err means the capability is not registered or its provider is
// switched off (the caller should degrade gracefully rather than report a failure).
func IsUnavailable(err error) bool { return errors.Is(err, ErrCapabilityUnavailable) }

// Invoke executes capabilityID on behalf of the compiled module callerID, passing all four gates,
// the cycle/depth guard, timeout and panic isolation. req is sent as JSON unless the provider
// registered the capability through a Capability descriptor, in which case it is handed over
// in-process. The result is converted to Res (directly when the provider returned a Res, otherwise
// through JSON).
func Invoke[Req, Res any](ctx context.Context, b *Broker, callerID, capabilityID string, req Req) (Res, error) {
	var zero Res
	if b == nil {
		return zero, fmt.Errorf("%w: %s (no broker)", ErrCapabilityUnavailable, capabilityID)
	}
	val, err := b.invoke(ctx, BuiltinCaller(callerID), capabilityID, req)
	if err != nil {
		return zero, err
	}
	return convertResult[Res](val)
}

// InvokeVoid is Invoke for capabilities with no meaningful response payload.
func InvokeVoid[Req any](ctx context.Context, b *Broker, callerID, capabilityID string, req Req) error {
	if b == nil {
		return fmt.Errorf("%w: %s (no broker)", ErrCapabilityUnavailable, capabilityID)
	}
	_, err := b.invoke(ctx, BuiltinCaller(callerID), capabilityID, req)
	return err
}

func (b *Broker) invoke(ctx context.Context, caller Caller, capabilityID string, req any) (any, error) {
	b.mu.RLock()
	entry := b.caps[capabilityID]
	typed := entry != nil && entry.typed && entry.localHandler != nil
	b.mu.RUnlock()
	if !typed {
		raw, err := json.Marshal(req)
		if err != nil {
			return nil, fmt.Errorf("broker: encode %s request: %w", capabilityID, err)
		}
		return b.Call(ctx, caller, capabilityID, raw)
	}
	entry, nextCtx, err := b.checkGates(ctx, caller, capabilityID)
	if err != nil {
		return nil, err
	}
	val, err := runIsolated(nextCtx, capabilityID, func(ctx context.Context) (any, error) {
		return entry.localHandler(ctx, caller, req)
	})
	if err == nil {
		b.recordTelemetry(entry, caller.ID)
	}
	return val, err
}

// Capability is a typed descriptor binding a capability ID to its request and response types. A
// provider module declares one in its contract package and both sides use it, so a consumer can
// never pair the ID with the wrong payload type:
//
//	var CreateV1 = broker.Cap[CreateReq, CreateRes]("notes.create.v1")   // contract package
//	_ = contract.CreateV1.Provide(b, "notes", spec, m.createNote)          // provider
//	res, err := contract.CreateV1.Invoke(ctx, b, "rss", req)               // consumer
type Capability[Req, Res any] struct {
	ID string
}

// Cap returns the Capability descriptor for id.
func Cap[Req, Res any](id string) Capability[Req, Res] { return Capability[Req, Res]{ID: id} }

// Provide registers fn as the capability's handler. spec.ID may be left empty (it is set to c.ID)
// but must not differ from it. JSON callers (HTTP, plugins, connectors) get the request decoded into
// Req; compiled callers going through Invoke hand Req over in-process.
func (c Capability[Req, Res]) Provide(b *Broker, providerID string, spec module.CapabilitySpec, fn func(ctx context.Context, caller Caller, req Req) (Res, error)) error {
	if spec.ID == "" {
		spec.ID = c.ID
	}
	if spec.ID != c.ID {
		return fmt.Errorf("broker: spec id %q does not match descriptor %q", spec.ID, c.ID)
	}
	jsonHandler := func(ctx context.Context, caller Caller, input json.RawMessage) (any, error) {
		var req Req
		if len(input) > 0 && string(input) != "null" {
			if err := json.Unmarshal(input, &req); err != nil {
				return nil, fmt.Errorf("%s: invalid input: %w", c.ID, err)
			}
		}
		return fn(ctx, caller, req)
	}
	local := func(ctx context.Context, caller Caller, arg any) (any, error) {
		req, err := convertResult[Req](arg)
		if err != nil {
			return nil, fmt.Errorf("%s: invalid input: %w", c.ID, err)
		}
		return fn(ctx, caller, req)
	}
	return b.provide(providerID, spec, jsonHandler, local, true)
}

// Invoke calls the capability on behalf of the compiled module callerID.
func (c Capability[Req, Res]) Invoke(ctx context.Context, b *Broker, callerID string, req Req) (Res, error) {
	return Invoke[Req, Res](ctx, b, callerID, c.ID, req)
}

// Available reports whether the capability can be invoked right now.
func (c Capability[Req, Res]) Available(b *Broker) bool { return Available(b, c.ID) }

// Consume records consumerID as a dependent of the capability (topology; order independent).
func (c Capability[Req, Res]) Consume(b *Broker, consumerID string) {
	b.DeclareConsumer(consumerID, c.ID)
}

// convertResult turns a handler's return value (or a caller's argument) into T: directly when it
// already is a T or *T, otherwise through a JSON round trip.
func convertResult[T any](val any) (T, error) {
	var zero T
	switch v := val.(type) {
	case nil:
		return zero, nil
	case T:
		return v, nil
	case *T:
		if v == nil {
			return zero, nil
		}
		return *v, nil
	case json.RawMessage:
		if len(v) == 0 {
			return zero, nil
		}
		var out T
		err := json.Unmarshal(v, &out)
		return out, err
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return zero, err
	}
	var out T
	err = json.Unmarshal(raw, &out)
	return out, err
}
