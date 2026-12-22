package connectors

import (
	_ "embed"
	"net/http"
	"strconv"
)

//go:embed assets/dashbord-embed-sdk.js
var embedSDKBytes []byte

// EmbedSDKPath is the public static path serving the zero-dependency iframe postMessage bridge SDK.
const EmbedSDKPath = "/sdk/dashbord-embed-sdk.js"

// IsEmbedSDKPath reports whether an HTTP path requests the public iframe bridge SDK.
// Because sandboxed iframes run under an opaque origin ("Origin: null") without panel cookies,
// the origin guard allows GET/HEAD/OPTIONS on this static script (which carries zero secrets).
func IsEmbedSDKPath(p string) bool { return p == EmbedSDKPath }

// ServeEmbedSDK writes `/sdk/dashbord-embed-sdk.js` with cross-origin script headers so opaque-origin
// sandboxed iframes (`sandbox="allow-scripts ..."`, without `allow-same-origin`) can load it cleanly.
func ServeEmbedSDK(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "application/javascript; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Cache-Control", "public, max-age=300")
	if r.Method == http.MethodOptions {
		h.Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(embedSDKBytes)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(embedSDKBytes)
	}
}
