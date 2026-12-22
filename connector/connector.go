// Package connector holds the types shared by every external-tool integration of a Workbench host:
// health states, the local service a tool runs as, and the probed runtime of that service.
//
// The host supplies how services are probed and controlled (RuntimeProbe / ServiceController);
// this package carries no process management of its own.
package connector

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Health states.
const (
	StateOK       = "ok"
	StateError    = "error"
	StateUnknown  = "unknown"
	StateDisabled = "disabled"
)

// Runtime states of the tool process (independent of whether the integration is enabled).
const (
	RuntimeRunning      = "running"
	RuntimeStopped      = "stopped"
	RuntimeFailed       = "failed"
	RuntimeNotInstalled = "not_installed"
	RuntimeUnknown      = "unknown"
)

// ServiceRef points at the local service that runs the tool so its page can start/stop it and show
// logs through the host's local services manager.
type ServiceRef struct {
	Kind  string `json:"kind"`  // systemd | launchd | brew | docker
	Scope string `json:"scope"` // system | user
	Ref   string `json:"ref"`   // unit / label / formula / container
	Name  string `json:"name"`  // display name
}

// Status is the result of a health check.
type Status struct {
	State        string    `json:"state"`
	Message      string    `json:"message,omitempty"`
	Version      string    `json:"version,omitempty"`
	Capabilities []string  `json:"capabilities,omitempty"`
	CheckedAt    time.Time `json:"checked_at"`
}

// Has reports whether the connected tool advertised capability c.
func (s Status) Has(c string) bool {
	for _, x := range s.Capabilities {
		if x == c {
			return true
		}
	}
	return false
}

// ServiceRuntime is the probed state of one declared service.
type ServiceRuntime struct {
	ServiceRef
	State string `json:"state"`
	// Managed is true when the service is in the host's local services list; ServiceID is its ID there.
	Managed   bool   `json:"managed"`
	ServiceID string `json:"service_id,omitempty"`
	Message   string `json:"message,omitempty"`
}

// Runtime is the combined state of every service an integration declares.
type Runtime struct {
	State    string           `json:"state"`
	Services []ServiceRuntime `json:"services"`
}

// RuntimeProbe reports the state of a local service. Probes must be read-only.
type RuntimeProbe func(ctx context.Context, ref ServiceRef) ServiceRuntime

// ServiceController starts, stops or restarts a local service (action: start | stop | restart).
type ServiceController func(ctx context.Context, ref ServiceRef, action string) (ServiceRuntime, error)

// CombineRuntime folds service states: the tool counts as running only when every service runs;
// otherwise the worst state wins (failed > not_installed > stopped > unknown).
func CombineRuntime(svcs []ServiceRuntime) string {
	if len(svcs) == 0 {
		return RuntimeUnknown
	}
	rank := map[string]int{RuntimeRunning: 0, RuntimeUnknown: 1, RuntimeStopped: 2, RuntimeNotInstalled: 3, RuntimeFailed: 4}
	worst := RuntimeRunning
	for _, s := range svcs {
		r, ok := rank[s.State]
		if !ok {
			r = rank[RuntimeUnknown]
			s.State = RuntimeUnknown
		}
		if r > rank[worst] {
			worst = s.State
		}
	}
	return worst
}

// NormalizeBaseURL accepts "host:port" or a full http(s) URL and returns it without a trailing
// slash, query or fragment.
func NormalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("地址不能为空")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("地址格式不正确: %s", raw)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery, u.Fragment = "", ""
	return u.String(), nil
}
