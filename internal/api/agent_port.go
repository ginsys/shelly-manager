package api

import (
	"context"
	"net/http"

	"github.com/gorilla/mux"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/security"
)

// The agent's own port (server.agent_port) answers the provisioner agent's requests and nothing else, and
// nobody who calls it is the administrator (holdsAdminKey). The first port then refuses those requests. So a
// server without an admin key can provision: who reaches the web pages cannot act as an agent, and who reaches
// the agent's port cannot approve one.

type agentPortKey struct{}

// onAgentPort reports whether the request arrived on the agent's port.
func onAgentPort(r *http.Request) bool {
	on, _ := r.Context().Value(agentPortKey{}).(bool)
	return on
}

func markAgentPort(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), agentPortKey{}, true)))
	})
}

// SetupAgentRoutes is the router of the agent's own port: the first port's protections around the agent's
// requests. It has no test mode.
func SetupAgentRoutes(handler *Handler, logger *logging.Logger, securityConfig *middleware.SecurityConfig, validationConfig *middleware.ValidationConfig) *mux.Router {
	// SkipClean: a path such as "//x" is not there either, rather than a redirect to its tidy form.
	r := mux.NewRouter().SkipClean(true)
	// The mark comes first: the step that refuses a request with no credential asks for it.
	r.Use(markAgentPort)
	if securityConfig != nil {
		r.Use(security.ClientIPMiddleware(securityConfig.UseProxyHeaders, securityConfig.TrustedProxies))
	}
	// Every other path and method is not there.
	r.NotFoundHandler = http.NotFoundHandler()
	r.MethodNotAllowedHandler = http.NotFoundHandler()

	protected := r.PathPrefix("/").Subrouter()
	protect(protected, handler, logger, securityConfig, validationConfig)
	registerAgentRequests(protected.PathPrefix("/api/v1").Subrouter(), handler, handler.agentOrAdmin)
	return r
}

// registerAgentRequests registers the six requests the provisioner agent makes, each behind wrap: the one
// list of them for both ports.
func registerAgentRequests(api *mux.Router, handler *Handler, wrap func(http.HandlerFunc) http.HandlerFunc) {
	api.HandleFunc("/provisioner/agents/register", wrap(handler.RegisterAgent)).Methods("POST")
	api.HandleFunc("/provisioner/agents/"+agentIDVar+"/tasks", wrap(handler.PollTasks)).Methods("GET")
	api.HandleFunc("/provisioner/tasks/{id}/status", wrap(handler.UpdateTaskStatus)).Methods("PUT")
	api.HandleFunc("/provisioner/agents/"+agentIDVar+"/session-scan", wrap(handler.ReportSessionScan)).Methods("POST")
	api.HandleFunc("/provisioner/discovered-devices", wrap(handler.ReportDiscoveredDevices)).Methods("POST")
	api.HandleFunc("/provisioner/health", wrap(handler.ProvisionerHealthCheck)).Methods("GET")
}

// onItsOwnPort answers an agent request on the first port of a server whose agent has its own.
func (h *Handler) onItsOwnPort(http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.responseWriter().WriteError(w, r, http.StatusForbidden, apiresp.ErrCodeForbidden,
			"The Wi-Fi agent has its own port on this server (server.agent_port): point the agent (api.url) at that port", nil)
	}
}
