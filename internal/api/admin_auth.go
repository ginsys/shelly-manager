package api

import (
	"net/http"
	"strings"

	"github.com/gorilla/mux"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
)

// keylessGuard takes the place of the admin key on the /api/v1 routes of an installation with
// security.admin_auth "none". Unless the agent has its own port, it closes the routes of the Wi-Fi agent,
// which could give out the Wi-Fi password or approve an agent. It closes the rotation of a key that does not
// exist. It also refuses a request that another website made a browser send, unless that origin is listed.
// A request with neither Sec-Fetch-Site nor Origin, such as one from a script, passes.
func (h *Handler) keylessGuard(origins []string) mux.MiddlewareFunc {
	protection := http.NewCrossOriginProtection()
	for _, origin := range origins {
		// The start refused an entry that is not one origin (config.ValidateAdminAuth).
		_ = protection.AddTrustedOrigin(origin)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			refuse := func(message string) {
				h.responseWriter().WriteError(w, r, http.StatusForbidden, apiresp.ErrCodeForbidden, message, nil)
			}
			switch path := r.URL.Path; {
			case h.agentPort == 0 && (strings.HasPrefix(path, "/api/v1/provisioner/") || strings.HasPrefix(path, "/api/v1/provisioning/")):
				refuse("The Wi-Fi agent is switched off: this server runs without an admin key (security.admin_auth none), " +
					"so anybody who reaches it could approve an agent. Set an admin key to use it.")
				return
			case path == "/api/v1/admin/rotate-admin-key":
				refuse("This server runs without an admin key (security.admin_auth none). To use one, set it in the " +
					"server's configuration and restart the server.")
				return
			// These two stay reachable from a link on another site.
			case r.Method == http.MethodGet && (path == "/api/v1/version" || path == "/api/v1/metrics/prometheus"):
			default:
				// Some GET routes make a device act, so each request is checked as one that changes something.
				probe := r.WithContext(r.Context())
				probe.Method = http.MethodPost
				if protection.Check(probe) != nil {
					refuse("Refused: this request came from another website. If it came from this server's own page, " +
						"a proxy changed the Host header: keep Host, or list the page's address in security.cors.allowed_origins.")
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
