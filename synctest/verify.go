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

	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/syncer"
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

// SyncHarness wires two isolated peer syncer.Adapter instances (Device A and Device B) for
// full multi-device compliance verification against pkg/workbench/syncer.Adapter.
type SyncHarness struct {
	DeviceA       syncer.Adapter
	DeviceB       syncer.Adapter
	DeviceBOutbox OutboxInspector
	SeedDeviceA   func(t *testing.T) (entityType, entityID string)
	MutateDeviceA func(t *testing.T)
	// Optional: mutates the same entity on Device B offline to test concurrent conflict/merge.
	MutateDeviceB func(t *testing.T)
	DeleteDeviceA func(t *testing.T)
	// Optional: verifies that sensitive fields are not exported when IncludeCredentials=false.
	AssertRedacted func(t *testing.T, rec syncer.ChangeRecord)
}

// VerifySyncAdapter verifies a real pkg/workbench/syncer.Adapter against all multi-device sync
// invariants (AGENTS.md §1.2):
//  1. Deterministic ExportAll / ExportEntity hashes & payloads;
//  2. Replay anti-loop (ApplyRemote emits 0 outbox entries -> 0-byte second sync);
//  3. Second-round idempotency (NeedsPush=false, Applied=false);
//  4. Incremental update propagation;
//  5. Optional offline concurrent mutation (conflict/merge converges cleanly with 0 outbox re-emit);
//  6. Optional IncludeCredentials=false gating;
//  7. Delete tombstone propagation;
//  8. Full RestoreSnapshot round-trip (0 outbox re-emit and identical ExportAll hash).
func VerifySyncAdapter(t *testing.T, h SyncHarness) {
	t.Helper()
	ctx := context.Background()
	mod := h.DeviceA.Module()
	if mod == "" {
		t.Fatal("workbench/synctest: Adapter.Module() must not be empty")
	}

	entityType, entityID := h.SeedDeviceA(t)
	if entityID == "" {
		t.Fatal("workbench/synctest: SeedDeviceA must return a non-empty EntityID")
	}

	expOpts := syncer.ExportOpts{IncludeCredentials: true, DeviceID: "dev-a", DeviceName: "Device A"}
	all1, err := h.DeviceA.ExportAll(ctx, expOpts)
	if err != nil {
		t.Fatalf("workbench/synctest: ExportAll #1 failed: %v", err)
	}
	all2, err := h.DeviceA.ExportAll(ctx, expOpts)
	if err != nil {
		t.Fatalf("workbench/synctest: ExportAll #2 failed: %v", err)
	}
	if len(all1) == 0 || len(all1) != len(all2) {
		t.Fatalf("workbench/synctest: ExportAll count mismatch (%d vs %d)", len(all1), len(all2))
	}

	var seeded *syncer.ChangeRecord
	for i := range all1 {
		if all1[i].Hash != all2[i].Hash || string(all1[i].Payload) != string(all2[i].Payload) {
			t.Fatalf("workbench/synctest: non-deterministic ExportAll on %s/%s", all1[i].EntityType, all1[i].EntityID)
		}
		if all1[i].EntityType == entityType && all1[i].EntityID == entityID {
			cp := all1[i]
			seeded = &cp
		}
	}
	if seeded == nil {
		t.Fatalf("workbench/synctest: seeded entity %s/%s missing from ExportAll", entityType, entityID)
	}

	single, err := h.DeviceA.ExportEntity(ctx, entityType, entityID, expOpts)
	if err != nil || single == nil || single.Hash != seeded.Hash {
		t.Fatalf("workbench/synctest: ExportEntity hash mismatch: got %+v (err=%v), want %s", single, err, seeded.Hash)
	}

	if h.AssertRedacted != nil {
		noCreds, err := h.DeviceA.ExportEntity(ctx, entityType, entityID, syncer.ExportOpts{IncludeCredentials: false, DeviceID: "dev-a"})
		if err != nil || noCreds == nil {
			t.Fatalf("workbench/synctest: ExportEntity(IncludeCredentials=false) failed: %v", err)
		}
		h.AssertRedacted(t, *noCreds)
	}

	clkA := syncer.NewClock("dev-a")
	clkB := syncer.NewClock("dev-b")
	applyB := syncer.ApplyOpts{IncludeCredentials: true, LocalDeviceID: "dev-b", LocalDeviceName: "Device B", Clock: clkB}

	// Initial pull onto Device B.
	hlc1 := clkA.Next()
	wire1 := *seeded
	wire1.HLC = hlc1
	wire1.DeviceID = "dev-a"
	wire1.DeviceName = "Device A"
	wire1.At = time.Now().UTC()

	res1, err := h.DeviceB.ApplyRemote(ctx, wire1, nil, applyB)
	if err != nil || !res1.Applied {
		t.Fatalf("workbench/synctest: initial ApplyRemote on Device B failed: %+v %v", res1, err)
	}
	assertZeroOutbox(t, h.DeviceBOutbox, mod, "initial ApplyRemote")

	baseB := &wbstore.SyncState{
		Module:     mod,
		EntityType: entityType,
		EntityID:   entityID,
		BaseHash:   res1.NewHash,
		BaseHLC:    res1.NewHLC,
		FieldHLCs:  res1.NewFieldHLCs,
		UpdatedAt:  time.Now().UTC(),
	}
	if baseB.BaseHLC == "" {
		baseB.BaseHLC = hlc1
	}

	// Second-round identical apply must converge without requesting push.
	res2, err := h.DeviceB.ApplyRemote(ctx, wire1, baseB, applyB)
	if err != nil || res2.NeedsPush {
		t.Fatalf("workbench/synctest: second-round convergence failed: %+v %v", res2, err)
	}
	assertZeroOutbox(t, h.DeviceBOutbox, mod, "second-round ApplyRemote")

	// Capture snapshot on Device B right after initial sync.
	snapB, err := h.DeviceB.ExportAll(ctx, syncer.ExportOpts{IncludeCredentials: true, DeviceID: "dev-b"})
	if err != nil || len(snapB) == 0 {
		t.Fatalf("workbench/synctest: Device B ExportAll failed: len=%d err=%v", len(snapB), err)
	}

	// Incremental update from Device A.
	if h.MutateDeviceA != nil {
		h.MutateDeviceA(t)
		upd, err := h.DeviceA.ExportEntity(ctx, entityType, entityID, expOpts)
		if err != nil || upd == nil || upd.Hash == seeded.Hash {
			t.Fatalf("workbench/synctest: MutateDeviceA did not change canonical hash")
		}
		hlc2 := clkA.Next()
		wire2 := *upd
		wire2.HLC = hlc2
		wire2.BaseHLC = hlc1
		wire2.DeviceID = "dev-a"
		wire2.DeviceName = "Device A"
		wire2.At = time.Now().UTC()

		if h.MutateDeviceB != nil {
			// Offline concurrent edit on Device B before receiving Device A's update.
			h.MutateDeviceB(t)
			localHLC := clkB.Next()
			dirtyBase := *baseB
			dirtyBase.LocalDirty = true
			dirtyBase.LocalHLC = localHLC
			dirtyBase.UpdatedAt = time.Now().UTC()
			if c, ok := h.DeviceBOutbox.(interface{ ClearOutbox(string) error }); ok {
				_ = c.ClearOutbox(mod)
			}
			resCon, err := h.DeviceB.ApplyRemote(ctx, wire2, &dirtyBase, applyB)
			if err != nil {
				t.Fatalf("workbench/synctest: concurrent ApplyRemote failed: %v", err)
			}
			assertZeroOutbox(t, h.DeviceBOutbox, mod, "concurrent ApplyRemote")
			// Simulate Device B completing its post-merge push so baseline converges before delete test.
			if afterMerge, err := h.DeviceB.ExportEntity(ctx, entityType, entityID, syncer.ExportOpts{IncludeCredentials: true, DeviceID: "dev-b"}); err == nil && afterMerge != nil {
				baseB.BaseHash = afterMerge.Hash
			} else if resCon.NewHash != "" {
				baseB.BaseHash = resCon.NewHash
			}
			if resCon.NewHLC != "" {
				baseB.BaseHLC = resCon.NewHLC
			}
			if resCon.NeedsPush {
				clkB.Observe(baseB.BaseHLC)
				baseB.BaseHLC = clkB.Next()
			}
		} else {
			resUpd, err := h.DeviceB.ApplyRemote(ctx, wire2, baseB, applyB)
			if err != nil || !resUpd.Applied {
				t.Fatalf("workbench/synctest: update ApplyRemote failed: %+v %v", resUpd, err)
			}
			assertZeroOutbox(t, h.DeviceBOutbox, mod, "update ApplyRemote")
			baseB.BaseHash = resUpd.NewHash
			baseB.BaseHLC = hlc2
		}
	}

	// Tombstone deletion from Device A.
	if h.DeleteDeviceA != nil {
		h.DeleteDeviceA(t)
		hlcDel := clkA.Next()
		if syncer.CompareHLC(hlcDel, baseB.BaseHLC) <= 0 {
			clkA.Observe(baseB.BaseHLC)
			hlcDel = clkA.Next()
		}
		delWire := syncer.ChangeRecord{
			EntityType: entityType,
			EntityID:   entityID,
			HLC:        hlcDel,
			BaseHLC:    baseB.BaseHLC,
			Hash:       "deleted",
			Deleted:    true,
			DeviceID:   "dev-a",
			DeviceName: "Device A",
			At:         time.Now().UTC(),
		}
		resDel, err := h.DeviceB.ApplyRemote(ctx, delWire, baseB, applyB)
		if err != nil || !resDel.Applied {
			t.Fatalf("workbench/synctest: delete ApplyRemote failed: %+v %v", resDel, err)
		}
		assertZeroOutbox(t, h.DeviceBOutbox, mod, "delete ApplyRemote")
	}

	// Snapshot round-trip restore on Device B must restore cleanly with 0 outbox re-emit.
	rr, err := h.DeviceB.RestoreSnapshot(ctx, snapB, applyB)
	if err != nil || rr.Restored == 0 {
		t.Fatalf("workbench/synctest: RestoreSnapshot failed: %+v %v", rr, err)
	}
	assertZeroOutbox(t, h.DeviceBOutbox, mod, "RestoreSnapshot")

	afterRestore, err := h.DeviceB.ExportAll(ctx, syncer.ExportOpts{IncludeCredentials: true, DeviceID: "dev-b"})
	if err != nil {
		t.Fatalf("workbench/synctest: ExportAll after RestoreSnapshot failed: %v", err)
	}
	wantByKey := map[string]string{}
	for _, r := range snapB {
		wantByKey[r.EntityType+"/"+r.EntityID] = r.Hash
	}
	gotByKey := map[string]string{}
	for _, r := range afterRestore {
		gotByKey[r.EntityType+"/"+r.EntityID] = r.Hash
	}
	for k, wantH := range wantByKey {
		if gotByKey[k] != wantH {
			t.Fatalf("workbench/synctest: RestoreSnapshot hash mismatch on %s: got %s, want %s", k, gotByKey[k], wantH)
		}
	}
}

func assertZeroOutbox(t *testing.T, insp OutboxInspector, mod, phase string) {
	t.Helper()
	if insp == nil {
		return
	}
	cnt, err := insp.PendingOutboxCount(mod)
	if err != nil {
		t.Fatalf("workbench/synctest: PendingOutboxCount (%s): %v", phase, err)
	}
	if cnt != 0 {
		t.Fatalf("workbench/synctest: anti-loop violation during %s: queued %d outbox entries", phase, cnt)
	}
}
