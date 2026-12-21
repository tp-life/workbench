package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/store"
)

// ConflictView is the UI-safe representation of a SyncConflict with all secrets redacted.
type ConflictView struct {
	ID               string     `json:"id"`
	Module           string     `json:"module"`
	EntityType       string     `json:"entity_type"`
	EntityID         string     `json:"entity_id"`
	CopyID           string     `json:"copy_id,omitempty"`
	Kind             string     `json:"kind"`
	Winner           string     `json:"winner"`
	Summary          string     `json:"summary"`
	LocalHLC         string     `json:"local_hlc,omitempty"`
	RemoteHLC        string     `json:"remote_hlc,omitempty"`
	LocalAt          *time.Time `json:"local_at,omitempty"`
	RemoteAt         *time.Time `json:"remote_at,omitempty"`
	RemoteDeviceName string     `json:"remote_device_name,omitempty"`
	LocalDeleted     bool       `json:"local_deleted,omitempty"`
	RemoteDeleted    bool       `json:"remote_deleted,omitempty"`
	LocalPreview     any        `json:"local_preview,omitempty"`
	RemotePreview    any        `json:"remote_preview,omitempty"`
	CurrentPreview   any        `json:"current_preview,omitempty"`
	CanResolve       bool       `json:"can_resolve"`
	Resolved         bool       `json:"resolved"`
	Resolution       string     `json:"resolution,omitempty"`
	ResolvedAt       *time.Time `json:"resolved_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}

func (e *Engine) buildConflictView(ctx context.Context, c store.SyncConflict, includeCurrent bool) ConflictView {
	v := ConflictView{
		ID:               c.ID,
		Module:           c.Module,
		EntityType:       c.EntityType,
		EntityID:         c.EntityID,
		CopyID:           c.CopyID,
		Kind:             c.Kind,
		Winner:           c.Winner,
		Summary:          c.Summary,
		LocalHLC:         c.LocalHLC,
		RemoteHLC:        c.RemoteHLC,
		RemoteDeviceName: c.RemoteDeviceName,
		LocalDeleted:     c.Kind == "delete_vs_edit" && strings.TrimSpace(c.LocalPayload) == "",
		RemoteDeleted:    c.Kind == "delete_vs_edit" && strings.TrimSpace(c.RemotePayload) == "",
		LocalPreview:     RedactPayloadForUI(c.LocalPayload),
		RemotePreview:    RedactPayloadForUI(c.RemotePayload),
		Resolved:         c.Resolved,
		Resolution:       c.Resolution,
		ResolvedAt:       c.ResolvedAt,
		CreatedAt:        c.CreatedAt,
	}
	if t := HLCTime(c.LocalHLC); !t.IsZero() {
		v.LocalAt = &t
	}
	if t := HLCTime(c.RemoteHLC); !t.IsZero() {
		v.RemoteAt = &t
	}

	e.mu.Lock()
	adapter := e.adapters[c.Module]
	e.mu.Unlock()
	if adapter != nil {
		if _, ok := adapter.(ConflictResolver); ok && (c.LocalPayload != "" || c.RemotePayload != "" || c.Kind == "delete_vs_edit") {
			v.CanResolve = true
		}
		if includeCurrent {
			if cfg, err := e.settings.GetSyncSettings(); err == nil {
				if rec, err := adapter.ExportEntity(ctx, c.EntityType, c.EntityID, ExportOpts{
					IncludeCredentials: false, // always redact secrets for UI
					DeviceID:           cfg.DeviceID,
					DeviceName:         cfg.DeviceName,
				}); err == nil && rec != nil {
					v.CurrentPreview = RedactPayloadForUI(string(rec.Payload))
				}
			}
		}
	}
	return v
}

// ListConflictsForUI lists conflict items with redacted previews for the Conflict Center.
func (e *Engine) ListConflictsForUI(ctx context.Context, onlyOpen bool, module string) ([]ConflictView, error) {
	list, err := e.ledger.ListSyncConflictsFiltered(onlyOpen, module)
	if err != nil {
		return nil, err
	}
	out := make([]ConflictView, 0, len(list))
	for _, c := range list {
		out = append(out, e.buildConflictView(ctx, c, false))
	}
	return out, nil
}

// GetConflictDetailForUI returns one conflict with redacted local, remote, and live current previews.
func (e *Engine) GetConflictDetailForUI(ctx context.Context, id string) (*ConflictView, error) {
	c, err := e.ledger.GetSyncConflict(id)
	if err != nil {
		return nil, err
	}
	v := e.buildConflictView(ctx, *c, true)
	return &v, nil
}

// ResolveConflict executes a real user conflict resolution action (keep_local, use_remote, keep_both, dismiss),
// writes the chosen entity state back to SQLite (emitting sync changes so all peers converge),
// and marks the conflict record resolved.
func (e *Engine) ResolveConflict(ctx context.Context, id, action string, deleteCopy bool) (map[string]any, error) {
	action = strings.TrimSpace(strings.ToLower(action))
	if action == "" {
		action = "dismiss"
	}
	switch action {
	case "keep_local", "use_remote", "keep_both", "dismiss":
	default:
		return nil, fmt.Errorf("不支持的冲突处理方式: %q", action)
	}

	c, err := e.ledger.GetSyncConflict(id)
	if err != nil {
		return nil, err
	}

	cfg, err := e.settings.GetSyncSettings()
	if err != nil {
		return nil, err
	}
	applyOpts := ApplyOpts{
		IncludeCredentials: cfg.SyncCredentials,
		LocalDeviceID:      cfg.DeviceID,
		LocalDeviceName:    cfg.DeviceName,
		ApplyMode:          cfg.ApplyMode(c.Module),
		Clock:              e.clock,
	}

	e.mu.Lock()
	adapter := e.adapters[c.Module]
	e.mu.Unlock()

	mutated := false
	switch action {
	case "keep_local":
		resolver, ok := adapter.(ConflictResolver)
		if !ok {
			return nil, errors.New("该模块暂不支持自动回写本机快照")
		}
		isDel := c.Kind == "delete_vs_edit" && strings.TrimSpace(c.LocalPayload) == ""
		if !isDel && strings.TrimSpace(c.LocalPayload) == "" {
			return nil, errors.New("该冲突记录不包含本机快照")
		}
		if err := resolver.ApplyConflictPayload(ctx, c.EntityType, c.EntityID, json.RawMessage(c.LocalPayload), isDel, applyOpts); err != nil {
			return nil, fmt.Errorf("应用本机版本失败: %w", err)
		}
		mutated = true
		if deleteCopy && c.CopyID != "" {
			if d, ok := adapter.(ConflictCopyDiscarder); ok {
				_ = d.DiscardConflictCopy(ctx, c.CopyID, cfg.DeviceName)
			}
		}

	case "use_remote":
		resolver, ok := adapter.(ConflictResolver)
		if !ok {
			return nil, errors.New("该模块暂不支持自动应用远端快照")
		}
		isDel := c.Kind == "delete_vs_edit" && strings.TrimSpace(c.RemotePayload) == ""
		if !isDel && strings.TrimSpace(c.RemotePayload) == "" {
			return nil, errors.New("该冲突记录不包含远端快照")
		}
		if err := resolver.ApplyConflictPayload(ctx, c.EntityType, c.EntityID, json.RawMessage(c.RemotePayload), isDel, applyOpts); err != nil {
			return nil, fmt.Errorf("应用远端版本失败: %w", err)
		}
		mutated = true
		if deleteCopy && c.CopyID != "" {
			if d, ok := adapter.(ConflictCopyDiscarder); ok {
				_ = d.DiscardConflictCopy(ctx, c.CopyID, cfg.DeviceName)
			}
		}

	case "keep_both", "dismiss":
		// Keep current materialized state (e.g. main note + conflict copy) and close the ticket.
	}

	if err := e.ledger.ResolveSyncConflictWithAction(id, action); err != nil {
		return nil, err
	}
	if mutated {
		e.emitModuleChanged(c.Module)
	}
	return map[string]any{
		"ok":        true,
		"id":        id,
		"action":    action,
		"mutated":   mutated,
		"module":    c.Module,
		"entity_id": c.EntityID,
	}, nil
}
