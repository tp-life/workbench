package plugins

import (
	"context"
	"net/http"

	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

// ConnectorHostResolver returns the identity a dynamic external connector uses on the host API:
// a synthetic plugin row carrying its ID, display name and approved permissions / hosts. It
// returns an HTTP status and error when the connector does not exist or is not enabled and
// trusted on this device.
type ConnectorHostResolver func(r *http.Request, id string) (*Plugin, int, error)

// MountConnectorHost mounts the host API for dynamic external connectors
// (/api/connector-host/v1/{id}/*). It reuses the plugin
// handlers, permission checks included, minus what belongs to installed plugins only: KV storage,
// declarative settings and host routes marked PluginsOnly (connectors keep their data upstream).
func (m *Module) MountConnectorHost(r chi.Router, resolve ConnectorHostResolver) {
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			id, err := urlParam(req, "id")
			if err != nil {
				httpx.WriteErr(w, http.StatusBadRequest, err)
				return
			}
			p, code, err := resolve(req, id)
			if err != nil {
				httpx.WriteErr(w, code, err)
				return
			}
			// Connectors reach their own upstream through /api/x/<id>; ctx.net.fetch keeps the
			// public-only SSRF guard.
			p.AllowLocalNetwork = false
			next.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), ctxKey{}, p)))
		})
	})

	r.Post("/fetch", m.hostFetch)
	r.Post("/fetch/stream", m.hostFetchStream)

	r.Post("/notify", need(m.hostNotify, PermNotify))
	r.Post("/tasks", need(m.hostTaskStart, PermTasks))
	r.Patch("/tasks/{taskId}", need(m.hostTaskUpdate, PermTasks))
	r.Post("/activity", need(m.hostActivity, PermActivity))

	r.Post("/ai/complete", need(m.hostAI, PermAIInvoke))

	r.Get("/capabilities", m.hostCapabilitiesList)
	r.Post("/capabilities/call", m.hostConnectorCapabilityCall)

	for _, rt := range m.hostRoutes {
		if !rt.PluginsOnly {
			r.Method(rt.Method, rt.Pattern, need(rt.Handler, rt.Perms...))
		}
	}
}

// ConnectorPermLabels lists the host permissions a connector manifest may declare (no storage:
// connectors keep their data in the external program).
func ConnectorPermLabels() map[string]string {
	out := map[string]string{}
	for k, v := range permLabelsCopy() {
		if k == PermStorage || k == PermStorageSecret {
			continue
		}
		out[k] = v
	}
	return out
}

// ReservedID reports whether id is a builtin module ID or a shell / management route.
func ReservedID(id string) bool { return isReserved(id) }

// ValidID reports whether id has the plugin / connector ID shape.
func ValidID(id string) bool { return idRe.MatchString(id) }

// SafeAPIPath reports whether p is an absolute URL path without traversal, query or scheme.
func SafeAPIPath(p string) bool {
	if p == "" || p[0] != '/' {
		return false
	}
	if p == "/" {
		return true
	}
	return SafeRelPath(p[1:])
}
