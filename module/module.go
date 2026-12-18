// Package module defines the unified contract between the Workbench Host Kernel and all feature
// modules (compiled Go modules, frontend ESM plugins, and external connectors).
package module

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

var ErrModuleDisabled = errors.New("module_disabled")

const (
	KindBuiltin   = "builtin"
	KindPlugin    = "plugin"
	KindConnector = "connector"
	KindSystem    = "system"
)

// Module is a top-level feature registered into a Workbench application.
type Module interface {
	ID() string
	Mount(r chi.Router)
	Close() error
}

// Lifecycle is optionally implemented by modules with pausable background workers.
type Lifecycle interface {
	Start()
	Stop()
}

// Migration describes one idempotent or sequential SQLite schema step owned by a module.
// Module tables must be prefixed with "<module_id>_" to guarantee zero cross-module collisions.
type Migration struct {
	Version int
	UpSQL   string
	UpFunc  func(tx *sql.Tx) error
}

// Migrator is optionally implemented by compiled Go modules that maintain their own SQLite tables.
// The kernel tracks each module's applied version independently in _module_schema_versions.
type Migrator interface {
	Migrations() []Migration
}

// HomeBlockSpec declaratively registers a workbench home block owned by a module, eliminating
// dual-end manual registration in main.go and HomeModule.tsx.
type HomeBlockSpec struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	FeatureID   string `json:"feature_id,omitempty"`
	Priority    int    `json:"priority"`     // lower appears earlier on default home grid
	DefaultSpan int    `json:"default_span"` // 3 | 4 | 6 | 8 | 12 (defaults to 6)
	DefaultSide bool   `json:"default_side,omitempty"`
	Lead        bool   `json:"lead,omitempty"`
}

// HomeContributor is optionally implemented by modules that place summary or custom blocks on Home.
type HomeContributor interface {
	HomeBlocks() []HomeBlockSpec
}

// CapabilitySpec declares a data query or action exposed to other modules through the Broker.
type CapabilitySpec struct {
	ID              string `json:"id"`                         // "<module>.<action>.v<N>"
	Title           string `json:"title"`
	Description     string `json:"description,omitempty"`
	Effect          string `json:"effect,omitempty"`           // "read" | "write" | "privileged"
	Visibility      string `json:"visibility,omitempty"`       // "public" | "compiled_only"
	PermissionLabel string `json:"permission_label,omitempty"`
}

// SlotSpec declares a typed extension slot where other modules may contribute actions or cards.
type SlotSpec struct {
	ID          string `json:"id"`   // e.g. "bookmarks.item.actions"
	Title       string `json:"title"`
	Kind        string `json:"kind"` // "action" | "slash-command" | "data-source" | "card"
	Description string `json:"description,omitempty"`
}

// ConsumedCapability declares an upstream capability dependency.
type ConsumedCapability struct {
	ID       string `json:"id"`
	Optional bool   `json:"optional,omitempty"`
}

// SettingField declares a schema-driven module setting rendered in the Unified Settings Center.
type SettingField struct {
	Key         string          `json:"key"`
	Type        string          `json:"type"` // text | secret | number | boolean | select
	Label       string          `json:"label"`
	Description string          `json:"description,omitempty"`
	Default     any             `json:"default,omitempty"`
	Options     []SettingOption `json:"options,omitempty"`
}

type SettingOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// SlotContribution registers an item into another module's SlotSpec.
type SlotContribution struct {
	Target string `json:"target"`
	ID     string `json:"id"`
	Label  string `json:"label"`
	Icon   string `json:"icon,omitempty"`
}

// PageSpec describes a primary sidebar rail entry.
type PageSpec struct {
	Title string `json:"title"`
	Icon  string `json:"icon,omitempty"`
	Sub   string `json:"sub,omitempty"`
	Group string `json:"group,omitempty"`
}

// Manifest is the unified Manifest v2 descriptor reported by GET /api/modules.
type Manifest struct {
	ManifestVersion  int                  `json:"manifest_version"`
	ID               string               `json:"id"`
	Title            string               `json:"title"`
	Description      string               `json:"description,omitempty"`
	Version          string               `json:"version,omitempty"`
	Kind             string               `json:"kind"`
	Icon             string               `json:"icon,omitempty"`
	Group            string               `json:"group,omitempty"`
	Enabled          bool                 `json:"enabled"`
	State            string               `json:"state,omitempty"`
	Message          string               `json:"message,omitempty"`
	MobileReady      bool                 `json:"mobile_ready,omitempty"`
	ActivationEvents []string             `json:"activation_events,omitempty"`
	Page             *PageSpec            `json:"page,omitempty"`
	HomeBlocks       []HomeBlockSpec      `json:"home_blocks,omitempty"`
	SettingsSchema   []SettingField       `json:"settings_schema,omitempty"`
	Capabilities     []CapabilitySpec     `json:"capabilities,omitempty"`
	Slots            []SlotSpec           `json:"slots,omitempty"`
	Consumes         []ConsumedCapability `json:"consumes,omitempty"`
	SlotItems        []SlotContribution   `json:"slot_items,omitempty"`
}

type Describer interface {
	Manifest() Manifest
}

func Describe(m Module) Manifest {
	man := Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           m.ID(),
		Kind:            KindBuiltin,
		Enabled:         true,
		State:           "ok",
	}
	if d, ok := m.(Describer); ok {
		custom := d.Manifest()
		if custom.ManifestVersion == 0 {
			custom.ManifestVersion = 2
		}
		if custom.ID == "" {
			custom.ID = m.ID()
		}
		if custom.Title == "" {
			custom.Title = custom.ID
		}
		if custom.Kind == "" {
			custom.Kind = KindBuiltin
		}
		if custom.State == "" {
			custom.State = "ok"
		}
		man = custom
	}
	if hc, ok := m.(HomeContributor); ok && len(man.HomeBlocks) == 0 {
		man.HomeBlocks = hc.HomeBlocks()
	}
	return man
}

type RootMounter interface {
	MountRoot(r chi.Router, auth func(http.Handler) http.Handler)
}

type UngatedMounter interface {
	MountUngated(r chi.Router)
}

// ---------------- Workbench Summary & Status Tones ----------------

type Tone string

const (
	ToneOK      Tone = "ok"
	ToneWarn    Tone = "warn"
	ToneError   Tone = "error"
	ToneInfo    Tone = "info"
	ToneMuted   Tone = "muted"
	ToneUnknown Tone = "unknown"
)

const MaxMetrics = 4

type Metric struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value string `json:"value"`
	Unit  string `json:"unit,omitempty"`
	Tone  Tone   `json:"tone,omitempty"`
}

type Link struct {
	Module string `json:"module"`
	Tab    string `json:"tab,omitempty"`
	Ref    string `json:"ref,omitempty"`
}

type Alert struct {
	ID       string `json:"id"`
	Severity Tone   `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	Link     *Link  `json:"link,omitempty"`
}

type Summary struct {
	ModuleID  string    `json:"module_id"`
	Title     string    `json:"title"`
	Kind      string    `json:"kind"`
	State     Tone      `json:"state"`
	Headline  string    `json:"headline,omitempty"`
	Metrics   []Metric  `json:"metrics"`
	Alerts    []Alert   `json:"alerts"`
	Error     string    `json:"error,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Summarizer interface {
	Summary(ctx context.Context) (Summary, error)
}

func StateFromAlerts(alerts []Alert) Tone {
	state := ToneOK
	for _, a := range alerts {
		switch a.Severity {
		case ToneError:
			return ToneError
		case ToneWarn:
			state = ToneWarn
		}
	}
	return state
}

func Collect(ctx context.Context, timeout time.Duration, s Summarizer) (Summary, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type res struct {
		sum Summary
		err error
	}
	ch := make(chan res, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- res{err: fmt.Errorf("summary panic: %v", r)}
			}
		}()
		sum, err := s.Summary(ctx)
		ch <- res{sum: sum, err: err}
	}()
	select {
	case out := <-ch:
		return out.sum, out.err
	case <-ctx.Done():
		return Summary{}, errors.New("summary timeout")
	}
}
