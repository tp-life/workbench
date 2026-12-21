package syncer

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/store"
)

// DecisionKind classifies how an adapter should handle an incoming remote ChangeRecord.
type DecisionKind int

const (
	// DecisionSkip ignores a stale or already-applied remote record without modifying local DB.
	DecisionSkip DecisionKind = iota
	// DecisionConverge records that local content already equals remote hash (converges HLC baseline only).
	DecisionConverge
	// DecisionApplyRemote applies remote cleanly (fast-forward or remote wins LWW).
	DecisionApplyRemote
	// DecisionDeleteLocal deletes the local entity cleanly (fast-forward remote deletion).
	DecisionDeleteLocal
	// DecisionKeepLocal keeps the local entity (local wins LWW or Edit-Wins over remote deletion).
	DecisionKeepLocal
	// DecisionMerge invokes adapter-specific merge logic (field-level merge, subtask merge, note copy).
	DecisionMerge
)

// DecideInput captures the three-way state needed to make a deterministic sync decision.
type DecideInput struct {
	Rec           ChangeRecord
	Base          *store.SyncState
	LocalExists   bool
	LocalHash     string
	LocalDeviceID string
	SupportsMerge bool
}

// Decision describes the deterministic outcome for one incoming remote ChangeRecord.
type Decision struct {
	Kind          DecisionKind
	Conflict      bool   // true when a real concurrent divergence occurred
	ConflictKind  string // edit_conflict | delete_vs_edit | field_conflict | note_copy
	Winner        string // local | remote | merged
	LocalHLC      string
	LocalModified bool
	BothPushed    bool
	BestHLC       string
}

// DecideEntity performs unified three-way conflict detection and Edit-Wins delete resolution:
//  1. Content already equal -> DecisionConverge (zero write, zero conflict).
//  2. Three-way hash guard: if local exists and localHash == base.BaseHash (not deleted),
//     local has NO real changes even if LocalDirty was erroneously set -> clean fast-forward.
//  3. Delete-vs-Edit concurrency -> Edit ALWAYS wins (either keeps local edit over remote delete,
//     or resurrects remote edit over local offline delete), emitting a delete_vs_edit conflict record.
//  4. Edit-vs-Edit concurrency -> DecisionMerge (if SupportsMerge) or HLC LWW with conflict audit trail.
func DecideEntity(in DecideInput) Decision {
	rec := in.Rec
	base := in.Base
	localHLC := EffectiveLocalHLC(base, in.LocalDeviceID)

	bestHLC := rec.HLC
	if base != nil && CompareHLC(base.BaseHLC, bestHLC) > 0 {
		bestHLC = base.BaseHLC
	}
	if localHLC != "" && CompareHLC(localHLC, bestHLC) > 0 {
		bestHLC = localHLC
	}

	// 1. Both deleted or remote non-deleted matches local canonical hash exactly -> already converged.
	if rec.Deleted && !in.LocalExists {
		if base != nil && base.Deleted && !base.LocalDirty && CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
			return Decision{Kind: DecisionSkip, LocalHLC: localHLC, BestHLC: bestHLC}
		}
		return Decision{Kind: DecisionConverge, LocalHLC: localHLC, BestHLC: bestHLC}
	}
	if !rec.Deleted && in.LocalExists && in.LocalHash != "" && in.LocalHash == rec.Hash {
		return Decision{Kind: DecisionConverge, LocalHLC: localHLC, BestHLC: bestHLC}
	}

	// 2. Three-way determination of whether local has unpushed substantive modifications.
	var localModified bool
	var localOfflineDeleted bool
	if in.LocalExists {
		switch {
		case base == nil:
			localModified = false
		case base.Deleted:
			localModified = true
		case base.BaseHash != "":
			localModified = in.LocalHash != base.BaseHash
		default:
			localModified = base.LocalDirty
		}
	} else {
		if base != nil && base.Deleted && base.LocalDirty {
			localOfflineDeleted = true
		} else if base != nil && !base.Deleted && base.BaseHash != "" {
			localOfflineDeleted = true
		}
	}

	// 3. Check both-pushed concurrent edit (both peers already pushed independently from older ancestor).
	bothPushed := !localModified && !localOfflineDeleted &&
		base != nil && base.BaseHLC != "" && rec.BaseHLC != "" &&
		rec.BaseHLC != base.BaseHLC && base.BaseHLC != rec.HLC

	// 4. Clean non-concurrent path (fast-forward or stale remote skip).
	if !localModified && !localOfflineDeleted && !bothPushed {
		if base != nil && base.BaseHLC != "" && CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
			return Decision{Kind: DecisionSkip, LocalHLC: localHLC, BestHLC: bestHLC}
		}
		if rec.Deleted {
			return Decision{Kind: DecisionDeleteLocal, LocalHLC: localHLC, BestHLC: rec.HLC}
		}
		return Decision{Kind: DecisionApplyRemote, LocalHLC: localHLC, BestHLC: rec.HLC}
	}

	// 5. Concurrent Delete-vs-Edit -> Edit ALWAYS wins!
	if rec.Deleted && in.LocalExists {
		return Decision{
			Kind:          DecisionKeepLocal,
			Conflict:      true,
			ConflictKind:  "delete_vs_edit",
			Winner:        "local",
			LocalHLC:      localHLC,
			LocalModified: localModified,
			BothPushed:    bothPushed,
			BestHLC:       bestHLC,
		}
	}
	if !rec.Deleted && localOfflineDeleted {
		if base != nil && base.BaseHLC != "" && CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
			return Decision{Kind: DecisionSkip, LocalHLC: localHLC, BestHLC: bestHLC}
		}
		return Decision{
			Kind:         DecisionApplyRemote,
			Conflict:     true,
			ConflictKind: "delete_vs_edit",
			Winner:       "remote",
			LocalHLC:     localHLC,
			BestHLC:      bestHLC,
		}
	}

	// 6. Concurrent Edit-vs-Edit (both sides have living versions that diverge).
	if in.SupportsMerge {
		return Decision{
			Kind:          DecisionMerge,
			Conflict:      true,
			ConflictKind:  "field_conflict",
			Winner:        "merged",
			LocalHLC:      localHLC,
			LocalModified: localModified,
			BothPushed:    bothPushed,
			BestHLC:       bestHLC,
		}
	}

	// Standard LWW by true HLC + conflict backup audit trail.
	if localHLC == "" || CompareHLC(rec.HLC, localHLC) >= 0 {
		return Decision{
			Kind:          DecisionApplyRemote,
			Conflict:      true,
			ConflictKind:  "edit_conflict",
			Winner:        "remote",
			LocalHLC:      localHLC,
			LocalModified: localModified,
			BothPushed:    bothPushed,
			BestHLC:       rec.HLC,
		}
	}
	return Decision{
		Kind:          DecisionKeepLocal,
		Conflict:      true,
		ConflictKind:  "edit_conflict",
		Winner:        "local",
		LocalHLC:      localHLC,
		LocalModified: localModified,
		BothPushed:    bothPushed,
		BestHLC:       bestHLC,
	}
}

// ConflictBuildParams supplies context to construct a deterministic SyncConflict record.
type ConflictBuildParams struct {
	Module           string
	EntityType       string
	EntityID         string
	CopyID           string
	Kind             string // edit_conflict | delete_vs_edit | field_conflict | note_copy
	Winner           string // local | remote | merged
	Label            string // human-readable entity name (e.g. title / name)
	LocalPayload     json.RawMessage
	RemotePayload    json.RawMessage
	LocalHLC         string
	RemoteHLC        string
	RemoteDeviceName string
}

// NewConflictRecord builds a deterministic SyncConflict entry for the Conflict Center.
func NewConflictRecord(p ConflictBuildParams) *store.SyncConflict {
	a, b := p.LocalHLC, p.RemoteHLC
	if CompareHLC(a, b) > 0 {
		a, b = b, a
	}
	id := DeterministicUUID5("sync-conflict", p.Module, p.EntityType, p.EntityID, a, b)
	dev := strings.TrimSpace(p.RemoteDeviceName)
	if dev == "" {
		dev = "另一设备"
	}
	label := strings.TrimSpace(p.Label)
	if label == "" {
		label = p.EntityType + "/" + p.EntityID
	}
	var summary string
	switch p.Kind {
	case "note_copy":
		if p.Winner == "local" {
			summary = fmt.Sprintf("笔记「%s」与「%s」存在并发修改，已保留较新的本机版本为主笔记，远端旧版已存为冲突副本", label, dev)
		} else {
			summary = fmt.Sprintf("笔记「%s」与「%s」存在并发修改，已采用较新的远端版本为主笔记，本机旧版已存为冲突副本", label, dev)
		}
	case "delete_vs_edit":
		if p.Winner == "local" {
			summary = fmt.Sprintf("「%s」删除了「%s」，但本机存在并发修改，已按编辑优先保留本机版本", dev, label)
		} else {
			summary = fmt.Sprintf("本机离线删除了「%s」，但「%s」存在并发修改，已按编辑优先恢复远端版本", label, dev)
		}
	case "field_conflict":
		summary = fmt.Sprintf("「%s」与「%s」存在并发修改，已按字段合并（冲突字段以较新版本为准，可对比恢复）", label, dev)
	default:
		if p.Winner == "local" {
			summary = fmt.Sprintf("「%s」与「%s」存在并发修改，已保留较新的本机版本（远端版本已留痕备份）", label, dev)
		} else {
			summary = fmt.Sprintf("「%s」与「%s」存在并发修改，已采用较新的远端版本（本机旧版已留痕备份）", label, dev)
		}
	}
	return &store.SyncConflict{
		ID:               id,
		Module:           p.Module,
		EntityType:       p.EntityType,
		EntityID:         p.EntityID,
		CopyID:           p.CopyID,
		Kind:             p.Kind,
		Winner:           p.Winner,
		Summary:          summary,
		LocalPayload:     string(p.LocalPayload),
		RemotePayload:    string(p.RemotePayload),
		LocalHLC:         p.LocalHLC,
		RemoteHLC:        p.RemoteHLC,
		RemoteDeviceName: dev,
		Resolved:         false,
		CreatedAt:        time.Now().UTC(),
	}
}

// sensitiveJSONKeys are redacted when returning conflict snapshots to the browser UI.
var sensitiveJSONKeys = map[string]bool{
	"password":         true,
	"key_content":      true,
	"sudo_password":    true,
	"private_key":      true,
	"passphrase":       true,
	"token":            true,
	"api_token":        true,
	"api_key":          true,
	"secret_key":       true,
	"secret":           true,
	"lock_data":        true,
	"lock_salt":        true,
	"default_env_vars": true,
}

// RedactPayloadForUI returns a UI-safe JSON object with secret/credential fields masked.
func RedactPayloadForUI(raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return nil
	}
	return redactValue(v)
}

func redactValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		isSecretRow, _ := x["secret"].(bool)
		for k, val := range x {
			lk := strings.ToLower(k)
			if lk == "value" && isSecretRow {
				if val != nil && val != "" {
					out[k] = "••••••••"
				} else {
					out[k] = ""
				}
				continue
			}
			if lk == "secret" {
				if s, ok := val.(string); ok {
					if s != "" {
						out[k] = "••••••••"
					} else {
						out[k] = ""
					}
					continue
				}
				out[k] = val
				continue
			}
			if sensitiveJSONKeys[lk] {
				switch t := val.(type) {
				case string:
					if t != "" {
						out[k] = "••••••••"
					} else {
						out[k] = ""
					}
				case []any:
					if len(t) > 0 {
						out[k] = fmt.Sprintf("••••••••（%d 项已脱敏）", len(t))
					} else {
						out[k] = []any{}
					}
				default:
					if val != nil {
						out[k] = "••••••••"
					}
				}
				continue
			}
			out[k] = redactValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = redactValue(item)
		}
		return out
	default:
		return v
	}
}
