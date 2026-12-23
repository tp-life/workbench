// Package host defines the platform-service context a Workbench App hands to every module that
// registers itself (Registrar). A module takes what it needs from the context — broker, event bus,
// AI, tokens, proxy resolver, encrypted blob channel, … — instead of the host wiring each field
// by hand, and talks to other modules only through broker capabilities and extension points.
package host

import (
	"context"

	"github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/apitokens"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/features"
	"github.com/tp-life/workbench/objstore"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// Context is the per-module view of the host's platform services. Every accessor is safe to call
// during Register; services the host runs without (AI with WithoutAI, features without a catalog)
// return nil, and callers must cope.
type Context interface {
	// ModuleID is the ID of the module this context was issued to (its broker caller identity).
	ModuleID() string

	Broker() *broker.Broker
	Bus() *events.Bus
	// Store is the kernel store: a module reads and writes only its own "<module>_" tables.
	Store() *store.Store
	AI() *ai.Service
	Features() *features.Registry
	Capabilities() *features.Capabilities
	Tokens() *apitokens.Service
	DataDir() string

	// ModuleEnabled reports whether module id is switched on on this device (through its
	// FeatureBinder parent, if any).
	ModuleEnabled(id string) bool
	// ProxyResolver returns the outbound proxy URL to use ("" for direct); never nil.
	ProxyResolver() func(context.Context) (string, error)
	// BlobChannel opens moduleID's encrypted file-body channel on the sync bucket ("" = this
	// module). It fails with a readable reason when sync is not configured, enabled or selected.
	BlobChannel(ctx context.Context, moduleID string) (*syncer.SealedBlobStore, error)
	// BlobChannelHint explains without network access why BlobChannel would fail ("" = it should open).
	BlobChannelHint(moduleID string) string
	// ObjectStore returns an S3-compatible client (routed through the host proxy resolver).
	ObjectStore(cfg objstore.Config) (*objstore.Client, error)
	// DeviceInfo identifies this device for multi-device features (sync device ID and name).
	DeviceInfo() (id, name string)
	// Go runs fn on a goroutine owned by this module, recovering and logging a panic.
	Go(name string, fn func())
}

// Registrar is implemented by modules that register themselves with the host. App.Register calls
// Register with the module's Context before collecting its manifest, sync adapter and home blocks,
// so the module can wire its services and register its capabilities there.
type Registrar interface {
	Register(h Context) error
}
