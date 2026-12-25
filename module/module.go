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

// ErrModuleDisabled is returned by cross-module sinks or Broker Gate 1 when the target module
// has been disabled on this device via the feature switch.
var ErrModuleDisabled = errors.New("module_disabled")

const (
	KindBuiltin   = "builtin"   // first-party compiled Go feature module
	KindPlugin    = "plugin"    // frontend ESM plugin
	KindConnector = "connector" // external process connector
	KindSystem    = "system"    // host infrastructure module
)

// Module is a top-level feature registered into a Workbench application.
type Module interface {
	ID() string
	Mount(r chi.Router)
	Close() error
}

// Starter is optionally implemented by resident modules that have background work to start
// when the App runs (and tear down in Close), without supporting pause/resume via Stop.
// Start must be idempotent.
type Starter interface {
	Start()
}

// Lifecycle is optionally implemented by modules with pausable background workers.
// Start and Stop must be idempotent and safe to call repeatedly without leaking goroutines.
type Lifecycle interface {
	Starter
	Stop()
}

// Migration describes one idempotent or sequential SQLite schema step owned by a module.
// Module tables must be prefixed with "<module_id>_" to guarantee zero cross-module collisions.
type Migration struct {
	Version int
	UpSQL   string
	UpFunc  func(tx *sql.Tx) error
	// CacheUpSQL is DDL for the module's regenerable cache tables (never synced, safe to drop). It
	// runs on the host's cache database (store.CacheDB, e.g. a separate cache.db) and on the main
	// database when the host has none. With a separate cache database it commits on its own before
	// UpSQL, so it must be safe to run again (CREATE … IF NOT EXISTS, DROP … IF EXISTS).
	CacheUpSQL string
	// LegacyTables names tables a migration may create outside the module's table namespace. Only
	// for modules extracted from the flagship whose tables predate the namespace rule (e.g. the
	// deploy module's hosts / deployments); new tables must use the module prefix.
	LegacyTables []string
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

// CapabilitySpec declares a versioned cross-module capability (<module>.<action>.v<N>) exposed via CapabilityBroker.
type CapabilitySpec struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Description     string `json:"description,omitempty"`
	Effect          string `json:"effect,omitempty"`            // "read" | "write" | "privileged"
	Visibility      string `json:"visibility,omitempty"`        // "public" | "compiled_only"
	RequiredHostCap string `json:"required_host_cap,omitempty"` // optional host capability gate
	PermissionLabel string `json:"permission_label,omitempty"`
}

// SlotSpec declares a typed extension slot where other modules or plugins may contribute actions,
// slash commands, data sources, or ShadowRoot-isolated cards.
type SlotSpec struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Kind        string `json:"kind"` // "action" | "slash-command" | "data-source" | "card"
	Description string `json:"description,omitempty"`
}

// ExtensionPointSpec declares a one-to-many aggregation point (<module>.<name>.v<N>) whose owner
// collects results from every enabled contributor through the Broker (broker.CollectExtensions).
type ExtensionPointSpec struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

// EventSpec declares an event type a module publishes on the event bus.
type EventSpec struct {
	Type        string `json:"type"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// FeatureBinder is optionally implemented by modules whose per-device switch is another module's
// feature (a sub-module that lives and dies with its parent). FeatureID returns that feature ID.
type FeatureBinder interface {
	FeatureID() string
}

// FeatureOf returns the feature switch that gates m: FeatureBinder's answer, else m's own ID.
func FeatureOf(m Module) string {
	if fb, ok := m.(FeatureBinder); ok {
		if id := fb.FeatureID(); id != "" {
			return id
		}
	}
	return m.ID()
}

// FeatureFollower is optionally implemented by modules whose background Lifecycle (Start / Stop)
// follows another feature's switch while their HTTP routes, Broker capabilities and manifest
// stay ungated (e.g. a shared infrastructure module whose periodic polling pauses with a feature,
// while sibling modules keep using its APIs). Compare FeatureBinder, which gates routes and
// capabilities too.
type FeatureFollower interface {
	LifecycleFeatureID() string
}

// LifecycleFeatureOf returns the feature switch governing m's Lifecycle (Start / Stop):
// FeatureFollower's answer if declared, else FeatureOf(m).
func LifecycleFeatureOf(m Module) string {
	if ff, ok := m.(FeatureFollower); ok {
		if id := ff.LifecycleFeatureID(); id != "" {
			return id
		}
	}
	return FeatureOf(m)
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
	Kind   string `json:"kind,omitempty"`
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
	ManifestVersion  int                  `json:"manifest_version,omitempty"`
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
	// ExtensionPoints are the aggregation points this module owns (registered on the Broker by
	// App.Register; contributors attach handlers in code).
	ExtensionPoints []ExtensionPointSpec `json:"extension_points,omitempty"`
	// Emits lists the event types this module publishes; Subscribes the ones it listens to. The
	// topology check reports subscriptions nobody emits.
	Emits      []EventSpec `json:"emits,omitempty"`
	Subscribes []string    `json:"subscribes,omitempty"`
}

// Describer is optionally implemented by modules to provide a richer manifest.
type Describer interface {
	Manifest() Manifest
}

// Describe returns m's manifest, falling back to a builtin default and populating HomeBlocks
// automatically when m implements HomeContributor.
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

// ManifestProvider is implemented by modules that host several UI modules (e.g. connector managers).
type ManifestProvider interface {
	Manifests() []Manifest
}

// RootMounter is implemented by modules serving routes outside /api (e.g. static plugin package files).
// auth is the panel's API authentication middleware and must guard every such route.
type RootMounter interface {
	MountRoot(r chi.Router, auth func(http.Handler) http.Handler)
}

// UngatedMounter is optionally implemented by modules that expose shared cross-module API routes
// that remain reachable even when the owning feature module is disabled.
type UngatedMounter interface {
	MountUngated(r chi.Router)
}

// APIHandlerAware is implemented by modules that re-dispatch requests to other modules' handlers.
type APIHandlerAware interface {
	SetAPIHandler(h http.Handler)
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
				ch <- res{err: fmt.Errorf("获取摘要异常: %v", r)}
			}
		}()
		sum, err := s.Summary(ctx)
		ch <- res{sum: sum, err: err}
	}()
	select {
	case out := <-ch:
		return out.sum, out.err
	case <-ctx.Done():
		return Summary{}, errors.New("获取摘要超时")
	}
}

// ---------------- Weekly Review Reporting Contract ----------------

// WeeklyMetric is one quantitative KPI compared between this week and last week.
type WeeklyMetric struct {
	Label      string `json:"label"`
	Current    int    `json:"current"`
	Previous   int    `json:"previous"`
	Unit       string `json:"unit,omitempty"`
	NoPrevious bool   `json:"no_previous,omitempty"`
}

// WeeklyListItem is one highlight row in a module's weekly review section.
type WeeklyListItem struct {
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
}

// WeeklySection is one module's structured contribution to the Weekly Review.
type WeeklySection struct {
	Module    string                      `json:"module"`
	Title     string                      `json:"title"`
	LocalOnly bool                        `json:"local_only,omitempty"`
	Error     string                      `json:"error,omitempty"`
	Metrics   []WeeklyMetric              `json:"metrics"`
	Lists     map[string][]WeeklyListItem `json:"lists,omitempty"`
}

// WeeklyReporter is optionally implemented by modules that contribute metrics to the weekly review.
type WeeklyReporter interface {
	WeeklyStats(ctx context.Context, from, to time.Time) (WeeklySection, error)
}
