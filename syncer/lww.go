package syncer

import (
	"encoding/json"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/store"
)

// TruncTimePtr normalizes a non-nil timestamp pointer to UTC second precision so canonical sync
// hashes converge identically across SQLite/JSON round-trips.
func TruncTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC().Truncate(time.Second)
	return &u
}

// LWWEntitySpec configures ApplyStandardLWW for a single entity record.
type LWWEntitySpec struct {
	Module             string
	EntityType         string
	Rec                ChangeRecord
	Base               *store.SyncState
	Opts               ApplyOpts
	LoadLocal          func() (exists bool, hash string, raw json.RawMessage, label string, err error)
	RemoteLabel        func() string
	ApplyRemote        func() (applied bool, err error)
	DeleteLocal        func() error
	DeleteLocalApplied func() (applied bool, err error)
	DeferWhenUnapplied bool
}

// ApplyStandardLWW executes unified three-way HLC LWW + Edit-Wins-over-Delete + Conflict Center backup.
func ApplyStandardLWW(sp LWWEntitySpec) (ApplyResult, error) {
	exists, localHash, localRaw, localLabel, err := sp.LoadLocal()
	if err != nil {
		return ApplyResult{}, err
	}
	dec := DecideEntity(DecideInput{
		Rec:           sp.Rec,
		Base:          sp.Base,
		LocalExists:   exists,
		LocalHash:     localHash,
		LocalDeviceID: sp.Opts.LocalDeviceID,
	})

	pickLabel := func() string {
		if localLabel != "" {
			return localLabel
		}
		if sp.RemoteLabel != nil {
			if rl := sp.RemoteLabel(); rl != "" {
				return rl
			}
		}
		return sp.EntityType + "/" + sp.Rec.EntityID
	}

	switch dec.Kind {
	case DecisionSkip:
		return ApplyResult{Applied: false}, nil

	case DecisionConverge:
		h := sp.Rec.Hash
		if sp.Rec.Deleted {
			h = "deleted"
		}
		return ApplyResult{Applied: true, NewHash: h, NewHLC: dec.BestHLC}, nil

	case DecisionDeleteLocal:
		if sp.DeleteLocalApplied != nil {
			applied, err := sp.DeleteLocalApplied()
			if err != nil {
				return ApplyResult{}, err
			}
			if !applied {
				return ApplyResult{Applied: false, Deferred: sp.DeferWhenUnapplied}, nil
			}
		} else if sp.DeleteLocal != nil {
			if err := sp.DeleteLocal(); err != nil {
				return ApplyResult{}, err
			}
		}
		return ApplyResult{Applied: true, NewHash: "deleted", NewHLC: sp.Rec.HLC, NotifyChange: true}, nil

	case DecisionKeepLocal:
		var conf *store.SyncConflict
		if dec.Conflict {
			var remRaw json.RawMessage
			if !sp.Rec.Deleted {
				remRaw = sp.Rec.Payload
			}
			conf = NewConflictRecord(ConflictBuildParams{
				Module:           sp.Module,
				EntityType:       sp.EntityType,
				EntityID:         sp.Rec.EntityID,
				Kind:             dec.ConflictKind,
				Winner:           "local",
				Label:            pickLabel(),
				LocalPayload:     localRaw,
				RemotePayload:    remRaw,
				LocalHLC:         dec.LocalHLC,
				RemoteHLC:        sp.Rec.HLC,
				RemoteDeviceName: sp.Rec.DeviceName,
			})
		}
		baseHash := sp.Rec.Hash
		if sp.Rec.Deleted {
			baseHash = "deleted"
		}
		return ApplyResult{
			Applied:   false,
			NeedsPush: true,
			NewHash:   baseHash,
			NewHLC:    sp.Rec.HLC,
			Conflict:  conf,
		}, nil

	case DecisionApplyRemote:
		applied, err := sp.ApplyRemote()
		if err != nil {
			return ApplyResult{}, err
		}
		if !applied {
			return ApplyResult{Applied: false, Deferred: sp.DeferWhenUnapplied}, nil
		}
		var conf *store.SyncConflict
		if dec.Conflict {
			conf = NewConflictRecord(ConflictBuildParams{
				Module:           sp.Module,
				EntityType:       sp.EntityType,
				EntityID:         sp.Rec.EntityID,
				Kind:             dec.ConflictKind,
				Winner:           "remote",
				Label:            pickLabel(),
				LocalPayload:     localRaw,
				RemotePayload:    sp.Rec.Payload,
				LocalHLC:         dec.LocalHLC,
				RemoteHLC:        sp.Rec.HLC,
				RemoteDeviceName: sp.Rec.DeviceName,
			})
		}
		return ApplyResult{
			Applied:      true,
			NewHash:      sp.Rec.Hash,
			NewHLC:       sp.Rec.HLC,
			Conflict:     conf,
			NotifyChange: true,
		}, nil
	}
	return ApplyResult{Applied: false}, nil
}

// MarshalAndHash marshals v to JSON and computes its canonical SHA-256 sync hash.
func MarshalAndHash(v any) (json.RawMessage, string) {
	raw, _ := json.Marshal(v)
	h, _ := CanonicalHash(v)
	return raw, h
}
