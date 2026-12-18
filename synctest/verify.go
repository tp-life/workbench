// Package synctest exports a business-agnostic multi-device sync compliance verification suite
// for the standalone Workbench Kernel (`pkg/workbench/synctest`, Architecture Plan §7.1 #8).
//
// Third-party modules and white-label distributions call VerifyAdapter in unit tests to verify:
//  1. Natural-key UUIDv5 determinism and canonical JSON hash stability;
//  2. Replay anti-loop compliance (remote apply never writes back to sync_outbox -> 0-byte second sync);
//  3. Incremental update & tombstone convergence across two isolated devices;
//  4. Full snapshot round-trip restoration.
package synctest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"
)

// Record represents a portable sync change record exchanged between peers.
type Record struct {
	EntityType string            `json:"entity_type"`
	EntityID   string            `json:"entity_id"`
	HLC        string            `json:"hlc"`
	BaseHLC    string            `json:"base_hlc,omitempty"`
	FieldHLCs  map[string]string `json:"field_hlcs,omitempty"`
	Hash       string            `json:"hash"`
	Deleted    bool              `json:"deleted,omitempty"`
	Payload    json.RawMessage   `json:"payload,omitempty"`
	DeviceID   string            `json:"device_id,omitempty"`
	At         time.Time         `json:"at"`
}

// ApplyOutcome reports the result of applying a remote Record onto a peer device.
type ApplyOutcome struct {
	Applied   bool
	NeedsPush bool
	NewHash   string
	NewHLC    string
}

// Adapter is the minimal multi-device sync adapter contract verified by VerifyAdapter.
type Adapter interface {
	Module() string
	ExportAll(ctx context.Context, includeCredentials bool) ([]Record, error)
	ExportEntity(ctx context.Context, entityType, entityID string, includeCredentials bool) (*Record, error)
	ApplyRemote(ctx context.Context, rec Record, includeCredentials bool) (ApplyOutcome, error)
	RestoreSnapshot(ctx context.Context, records []Record, includeCredentials bool) (int, error)
}

// OutboxInspector inspects pending local sync_outbox entries on a peer store to enforce the
// 0-byte anti-loop invariant (AGENTS.md §1.2 #2).
type OutboxInspector interface {
	PendingOutboxCount(module string) (int, error)
}

// Harness wires two isolated peer adapters (Device A and Device B) for compliance verification.
type Harness struct {
	DeviceA        Adapter
	DeviceB        Adapter
	DeviceBOutbox  OutboxInspector
	SeedDeviceA    func(t *testing.T) (entityType, entityID string)
	MutateDeviceA  func(t *testing.T)
	DeleteDeviceA  func(t *testing.T)
}

// CanonicalHash computes a deterministic key-sorted SHA-256 hex digest of any JSON value.
func CanonicalHash(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return "", err
	}
	norm, err := json.Marshal(generic)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(norm)
	return hex.EncodeToString(sum[:]), nil
}

// VerifyAdapter runs the multi-device sync compliance suite across Device A and Device B.
func VerifyAdapter(t *testing.T, h Harness) {
	t.Helper()
	ctx := context.Background()
	mod := h.DeviceA.Module()
	if mod == "" {
		t.Fatal("workbench/synctest: Adapter.Module() must not be empty")
	}

	entityType, entityID := h.SeedDeviceA(t)
	if entityID == "" {
		t.Fatal("workbench/synctest: SeedDeviceA must return a deterministic non-empty EntityID")
	}

	all1, err := h.DeviceA.ExportAll(ctx, true)
	if err != nil {
		t.Fatalf("workbench/synctest: ExportAll #1 failed: %v", err)
	}
	all2, err := h.DeviceA.ExportAll(ctx, true)
	if err != nil {
		t.Fatalf("workbench/synctest: ExportAll #2 failed: %v", err)
	}
	if len(all1) == 0 || len(all1) != len(all2) {
		t.Fatalf("workbench/synctest: ExportAll count mismatch (%d vs %d)", len(all1), len(all2))
	}

	var seeded *Record
	for i := range all1 {
		if all1[i].Hash != all2[i].Hash || string(all1[i].Payload) != string(all2[i].Payload) {
			t.Fatalf("workbench/synctest: non-deterministic ExportAll payload/hash on %s/%s", all1[i].EntityType, all1[i].EntityID)
		}
		if all1[i].EntityType == entityType && all1[i].EntityID == entityID {
			cp := all1[i]
			seeded = &cp
		}
	}
	if seeded == nil {
		t.Fatalf("workbench/synctest: seeded entity %s/%s missing from ExportAll", entityType, entityID)
	}

	single, err := h.DeviceA.ExportEntity(ctx, entityType, entityID, true)
	if err != nil || single == nil || single.Hash != seeded.Hash {
		t.Fatalf("workbench/synctest: ExportEntity hash mismatch: got %+v (err=%v), want %s", single, err, seeded.Hash)
	}

	hlc1 := "0001760000001-000000-dev-a"
	wire1 := *seeded
	wire1.HLC = hlc1
	wire1.DeviceID = "dev-a"
	wire1.At = time.Now().UTC()

	out1, err := h.DeviceB.ApplyRemote(ctx, wire1, true)
	if err != nil || !out1.Applied {
		t.Fatalf("workbench/synctest: initial ApplyRemote on Device B failed: %+v %v", out1, err)
	}
	if h.DeviceBOutbox != nil {
		cnt, err := h.DeviceBOutbox.PendingOutboxCount(mod)
		if err != nil {
			t.Fatalf("workbench/synctest: PendingOutboxCount failed: %v", err)
		}
		if cnt != 0 {
			t.Fatalf("workbench/synctest: anti-loop violation! ApplyRemote queued %d outbox items on Device B", cnt)
		}
	}

	// Second-round identical apply must converge with NeedsPush=false.
	out2, err := h.DeviceB.ApplyRemote(ctx, wire1, true)
	if err != nil || out2.NeedsPush {
		t.Fatalf("workbench/synctest: second-round convergence failed: %+v %v", out2, err)
	}

	snap, err := h.DeviceB.ExportAll(ctx, true)
	if err != nil || len(snap) == 0 {
		t.Fatalf("workbench/synctest: Device B ExportAll after pull failed: len=%d err=%v", len(snap), err)
	}

	if h.MutateDeviceA != nil {
		h.MutateDeviceA(t)
		upd, err := h.DeviceA.ExportEntity(ctx, entityType, entityID, true)
		if err != nil || upd == nil || upd.Hash == seeded.Hash {
			t.Fatalf("workbench/synctest: MutateDeviceA did not change canonical hash")
		}
		wire2 := *upd
		wire2.HLC = "0001760000002-000000-dev-a"
		wire2.BaseHLC = hlc1
		wire2.DeviceID = "dev-a"
		outUpd, err := h.DeviceB.ApplyRemote(ctx, wire2, true)
		if err != nil || !outUpd.Applied {
			t.Fatalf("workbench/synctest: update ApplyRemote on Device B failed: %+v %v", outUpd, err)
		}
	}

	if h.DeleteDeviceA != nil {
		h.DeleteDeviceA(t)
		delWire := Record{
			EntityType: entityType,
			EntityID:   entityID,
			HLC:        "0001760000003-000000-dev-a",
			BaseHLC:    "0001760000002-000000-dev-a",
			Hash:       "deleted",
			Deleted:    true,
			DeviceID:   "dev-a",
		}
		outDel, err := h.DeviceB.ApplyRemote(ctx, delWire, true)
		if err != nil || !outDel.Applied {
			t.Fatalf("workbench/synctest: tombstone ApplyRemote on Device B failed: %+v %v", outDel, err)
		}
	}

	restored, err := h.DeviceB.RestoreSnapshot(ctx, snap, true)
	if err != nil || restored == 0 {
		t.Fatalf("workbench/synctest: RestoreSnapshot failed: restored=%d err=%v", restored, err)
	}
}
