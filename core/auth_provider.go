package core

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// AuthProvider replaces the kernel's built-in panel authentication (password hash in app_settings,
// in-memory sessions, /api/auth/{status,login,logout}) with the host's own. Scoped API tokens
// (Server.Tokens) are still checked by the kernel, between Admit and Authenticated.
type AuthProvider interface {
	// MountPublic mounts the unauthenticated auth routes on the root router, with full paths
	// (e.g. GET /api/auth/status, POST /api/auth/login).
	MountPublic(r chi.Router)
	// Mount mounts auth routes that need a signed-in panel, inside the /api router (relative paths,
	// e.g. PUT /settings/panel).
	Mount(r chi.Router)
	// Admit lets a request through /api without a panel credential, before scoped tokens are
	// checked: routes that authenticate in their own handler, or a narrowly scoped bearer.
	Admit(r *http.Request) bool
	// Authenticated reports whether r carries a valid panel credential (also used for root mounts).
	Authenticated(r *http.Request) bool
	// Deny answers an unauthenticated /api request.
	Deny(w http.ResponseWriter, r *http.Request)
	// PrepareSetup returns the one-time first-login token to log at startup, or "".
	PrepareSetup() string
}
