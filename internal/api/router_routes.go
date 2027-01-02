package api

import (
	"net/http"

	"github.com/gorilla/mux"
)

// agentIDVar is the agent id in a path. An agent id may hold a "/", so the per-agent routes take the id as
// everything between the fixed parts of the path; each ends in its own literal, so the greedy match stays
// unambiguous. (?s) lets the id hold a newline, which an id that starts with "provisioner-" may.
const agentIDVar = "{id:(?s).+}"

// adminOnly wraps a handler so it answers only a request that carries the admin key, when one is
// set. With no key set the route stays open, as with every handler that calls requireAdmin.
// Guarding a route here, in the table, means a new handler cannot forget the call.
func (h *Handler) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.requireAdmin(w, r) {
			return
		}
		next(w, r)
	}
}

// agentOrAdmin is adminOnly for the six routes the provisioner agent calls: they also accept the
// agent key. Every other route, the other provisioner routes included, takes the admin key alone.
func (h *Handler) agentOrAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.requireAgentOrAdmin(w, r) {
			return
		}
		next(w, r)
	}
}

// registerAPIRoutes registers the production /api/v1 table on api.
// handler must be non-nil. Optional notification, metrics, export, and import
// routes follow the handler fields, same as before this was shared.
func registerAPIRoutes(api *mux.Router, handler *Handler) {
	// Handle CORS preflight for any API path with a generic OPTIONS responder.
	// This ensures cross-origin clients receive proper CORS headers instead of 404.
	api.PathPrefix("/").Methods("OPTIONS").Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The CORS middleware already set headers; just return 200 OK.
		w.WriteHeader(http.StatusOK)
	}))

	// Version info for the UI, whose client prefixes every call with /api/v1. The root
	// GET /version stays for health tooling.
	api.HandleFunc("/version", handler.Version).Methods("GET").Name(versionRouteName)

	// admin guards a route with the admin key when one is set. A route that does not use it is open
	// by design or checks the key in its own handler; route_guards_test.go walks the table and
	// fails on any other.
	admin := handler.adminOnly

	// Admin routes (guarded by simple admin key if configured)
	api.HandleFunc("/admin/rotate-admin-key", handler.fixedWhenManaged(handler.RotateAdminKey,
		"change the admin key where the server gets it (SHELLY_SECURITY_ADMIN_API_KEY or its _FILE; in Kubernetes its Secret) and restart the server")).Methods("POST")
	api.HandleFunc("/admin/configuration", admin(handler.GetConfiguration)).Methods("GET")
	api.HandleFunc("/admin/settings", admin(handler.GetPageSettings)).Methods("GET")
	api.HandleFunc("/admin/settings/{name}", admin(handler.SetPageSetting)).Methods("PUT")
	api.HandleFunc("/admin/settings/{name}", admin(handler.ResetPageSetting)).Methods("DELETE")

	// The places whose password is gone, until somebody types it again.
	api.HandleFunc("/passwords-to-enter", admin(handler.GetPasswordsToEnter)).Methods("GET")

	// Device routes
	api.HandleFunc("/devices", admin(handler.GetDevices)).Methods("GET")
	api.HandleFunc("/devices", admin(handler.AddDevice)).Methods("POST")
	// Before the route of one device, which would take the word for an id.
	api.HandleFunc("/devices/differences", admin(handler.GetDeviceDifferences)).Methods("GET")
	api.HandleFunc("/devices/{id}", admin(handler.GetDevice)).Methods("GET")
	api.HandleFunc("/devices/{id}", admin(handler.UpdateDevice)).Methods("PUT")
	api.HandleFunc("/devices/{id}", admin(handler.DeleteDevice)).Methods("DELETE")
	api.HandleFunc("/devices/{id}/reservation", admin(handler.GetDeviceReservation)).Methods("GET").
		Name(deviceReservationRouteName)
	api.HandleFunc("/devices/{id}/reservation", admin(handler.SaveDeviceReservation)).Methods("PUT").
		Name(deviceReservationSaveRouteName)
	api.HandleFunc("/dhcp/router/apply", admin(handler.ApplyDHCPRouter)).Methods("POST").Name(dhcpApplyRouteName)

	// Device control routes
	api.HandleFunc("/devices/{id}/control", admin(handler.ControlDevice)).Methods("POST")
	api.HandleFunc("/devices/{id}/status", admin(handler.GetDeviceStatus)).Methods("GET")
	api.HandleFunc("/devices/{id}/energy", admin(handler.GetDeviceEnergy)).Methods("GET")
	api.HandleFunc("/devices/{id}/firmware", admin(handler.GetDeviceFirmware)).Methods("GET")
	api.HandleFunc("/devices/{id}/firmware/update", admin(handler.StartFirmwareUpdate)).Methods("POST")

	// Device configuration routes
	api.HandleFunc("/devices/{id}/config", admin(handler.GetDeviceConfig)).Methods("GET")
	api.HandleFunc("/devices/{id}/config", admin(handler.UpdateDeviceConfig)).Methods("PUT")
	api.HandleFunc("/devices/{id}/config/current", admin(handler.GetCurrentDeviceConfig)).Methods("GET")
	api.HandleFunc("/devices/{id}/config/current/normalized", admin(handler.GetCurrentDeviceConfigNormalized)).Methods("GET")
	api.HandleFunc("/devices/{id}/config/typed/normalized", admin(handler.GetTypedDeviceConfigNormalized)).Methods("GET")
	api.HandleFunc("/devices/{id}/config/import", admin(handler.ImportDeviceConfig)).Methods("POST")
	api.HandleFunc("/devices/{id}/config/status", admin(handler.GetImportStatus)).Methods("GET")
	api.HandleFunc("/devices/{id}/config/drift", admin(handler.DetectConfigDrift)).Methods("GET")
	api.HandleFunc("/devices/{id}/config/apply-template", admin(handler.ApplyConfigTemplate)).Methods("POST")
	api.HandleFunc("/devices/{id}/config/history", admin(handler.GetConfigHistory)).Methods("GET")

	// Device login route (the device login card uses it)
	api.HandleFunc("/devices/{id}/config/auth", admin(handler.UpdateDeviceAuth)).Methods("PUT")

	// Typed configuration routes
	api.HandleFunc("/devices/{id}/config/typed", admin(handler.GetTypedDeviceConfig)).Methods("GET")
	api.HandleFunc("/devices/{id}/config/typed", admin(handler.UpdateTypedDeviceConfig)).Methods("PUT")
	api.HandleFunc("/devices/{id}/capabilities", admin(handler.GetDeviceCapabilities)).Methods("GET")
	api.HandleFunc("/config/validate-typed", admin(handler.ValidateTypedConfig)).Methods("POST")
	api.HandleFunc("/config/convert-to-typed", admin(handler.ConvertConfigToTyped)).Methods("POST")
	api.HandleFunc("/config/convert-to-raw", admin(handler.ConvertTypedToRaw)).Methods("POST")
	api.HandleFunc("/config/schema", admin(handler.GetConfigurationSchema)).Methods("GET")
	api.HandleFunc("/config/template-fit", admin(handler.GetTemplateFit)).Methods("GET")
	api.HandleFunc("/config/device-types", handler.GetDeviceTypes).Methods("GET")
	api.HandleFunc("/config/bulk-validate", admin(handler.BulkValidateConfigs)).Methods("POST")
	api.HandleFunc("/config/common-settings", admin(handler.CommonSettings)).Methods("POST")

	// Bulk configuration operations
	api.HandleFunc("/config/bulk-import", handler.BulkImportConfigs).Methods("POST")
	api.HandleFunc("/config/bulk-drift-detect", handler.BulkDetectConfigDrift).Methods("POST")
	api.HandleFunc("/config/bulk-drift-detect-enhanced", handler.EnhancedBulkDetectConfigDrift).Methods("POST")
	api.HandleFunc("/config/bulk-download", handler.BulkDownloadConfigs).Methods("POST")
	api.HandleFunc("/config/bulk-apply", handler.BulkApplyConfigs).Methods("POST").Name(bulkApplyRouteName)

	// The scheduled check of all devices
	api.HandleFunc("/config/drift-check", admin(handler.GetDriftCheck)).Methods("GET")
	api.HandleFunc("/config/drift-check", admin(handler.SetDriftCheck)).Methods("PUT")
	api.HandleFunc("/config/drift-check/runs", admin(handler.GetDriftCheckRuns)).Methods("GET")
	api.HandleFunc("/config/drift-check/runs/{runId}", admin(handler.GetDriftCheckRun)).Methods("GET")

	// Comprehensive drift reporting routes
	api.HandleFunc("/config/drift-reports", admin(handler.GetDriftReports)).Methods("GET")
	api.HandleFunc("/config/drift-trends", admin(handler.GetDriftTrends)).Methods("GET")
	api.HandleFunc("/config/drift-trends/{id}/resolve", admin(handler.MarkTrendResolved)).Methods("POST")

	// Device-specific drift reporting
	api.HandleFunc("/devices/{id}/drift-report", admin(handler.GenerateDeviceDriftReport)).Methods("POST")

	// New template management routes (pointer-based config system)
	api.HandleFunc("/config/templates/new", admin(handler.GetNewConfigTemplates)).Methods("GET")
	api.HandleFunc("/config/templates/new", admin(handler.CreateNewConfigTemplate)).Methods("POST")
	api.HandleFunc("/config/templates/new/{id}", admin(handler.GetNewConfigTemplate)).Methods("GET")
	api.HandleFunc("/config/templates/new/{id}", admin(handler.UpdateNewConfigTemplate)).Methods("PUT")
	api.HandleFunc("/config/templates/new/{id}", admin(handler.DeleteNewConfigTemplate)).Methods("DELETE")
	api.HandleFunc("/config/templates/new/{id}/base", admin(handler.MarkBaseTemplate)).Methods("PUT")
	api.HandleFunc("/config/templates/new/{id}/base", admin(handler.UnmarkBaseTemplate)).Methods("DELETE")

	// Device template assignment routes
	api.HandleFunc("/devices/{id}/templates/new", admin(handler.GetDeviceNewTemplates)).Methods("GET")
	api.HandleFunc("/devices/{id}/templates/new", admin(handler.SetDeviceNewTemplates)).Methods("PUT")
	api.HandleFunc("/devices/{id}/templates/new/{templateId}", admin(handler.AddDeviceNewTemplate)).Methods("POST")
	api.HandleFunc("/devices/{id}/templates/new/{templateId}", admin(handler.RemoveDeviceNewTemplate)).Methods("DELETE")

	// Device tag routes
	api.HandleFunc("/devices/{id}/tags/new", admin(handler.GetDeviceNewTags)).Methods("GET")
	api.HandleFunc("/devices/{id}/tags/new", admin(handler.AddDeviceNewTag)).Methods("POST")
	api.HandleFunc("/devices/{id}/tags/new/{tag}", admin(handler.RemoveDeviceNewTag)).Methods("DELETE")
	api.HandleFunc("/tags/new", admin(handler.ListAllNewTags)).Methods("GET")
	api.HandleFunc("/tags/new/{tag}/devices", admin(handler.GetDevicesByNewTag)).Methods("GET")

	// Device override routes
	api.HandleFunc("/devices/{id}/overrides/new", admin(handler.GetDeviceNewOverrides)).Methods("GET")
	api.HandleFunc("/devices/{id}/overrides/new", admin(handler.SetDeviceNewOverrides)).Methods("PUT")
	api.HandleFunc("/devices/{id}/overrides/new", admin(handler.PatchDeviceNewOverrides)).Methods("PATCH")
	api.HandleFunc("/devices/{id}/overrides/new", admin(handler.DeleteDeviceNewOverrides)).Methods("DELETE")

	// Desired config and apply routes. Apply also checks the key in its own handler.
	api.HandleFunc("/devices/{id}/desired-config", admin(handler.GetDeviceDesiredConfig)).Methods("GET")
	api.HandleFunc("/devices/{id}/desired-config/history", admin(handler.GetDeviceDesiredHistory)).Methods("GET")
	api.HandleFunc("/devices/{id}/config/new/rollback", admin(handler.RollbackDeviceDesiredConfig)).Methods("POST")
	api.HandleFunc("/devices/{id}/config/new/apply", handler.ApplyDeviceNewConfig).Methods("POST").Name(configApplyRouteName)
	api.HandleFunc("/devices/{id}/config/new/status", admin(handler.GetDeviceNewConfigStatus)).Methods("GET")
	api.HandleFunc("/devices/{id}/wait", admin(handler.GetDeviceWait)).Methods("GET")
	api.HandleFunc("/devices/{id}/wait", admin(handler.StartDeviceWait)).Methods("POST")
	api.HandleFunc("/devices/{id}/wait", admin(handler.StopDeviceWait)).Methods("DELETE")
	api.HandleFunc("/devices/{id}/config/new/verify", admin(handler.VerifyDeviceNewConfig)).Methods("POST")

	// Notification routes
	if handler != nil && handler.NotificationHandler != nil {
		// The reads return each channel's stored configuration (webhook URLs, headers, secrets),
		// so every notification route needs the key.
		api.HandleFunc("/notifications/channels", admin(handler.NotificationHandler.CreateChannel)).Methods("POST")
		api.HandleFunc("/notifications/channels", admin(handler.NotificationHandler.GetChannels)).Methods("GET")
		api.HandleFunc("/notifications/channels/{id}", admin(handler.NotificationHandler.GetChannel)).Methods("GET")
		api.HandleFunc("/notifications/channels/{id}", admin(handler.NotificationHandler.UpdateChannel)).Methods("PUT")
		api.HandleFunc("/notifications/channels/{id}", admin(handler.NotificationHandler.DeleteChannel)).Methods("DELETE")
		api.HandleFunc("/notifications/channels/{id}/test", admin(handler.NotificationHandler.TestChannel)).Methods("POST")
		api.HandleFunc("/notifications/rules", admin(handler.NotificationHandler.CreateRule)).Methods("POST")
		api.HandleFunc("/notifications/rules", admin(handler.NotificationHandler.GetRules)).Methods("GET")
		api.HandleFunc("/notifications/rules/{id}", admin(handler.NotificationHandler.DeleteRule)).Methods("DELETE")
		api.HandleFunc("/notifications/history", admin(handler.NotificationHandler.GetHistory)).Methods("GET")
	}

	// Metrics routes (non-WebSocket) — under /api/v1 so the frontend's axios baseURL works
	if handler.MetricsHandler != nil {
		metricsAPI := api.PathPrefix("/metrics").Subrouter()

		// Admin-key policy for /metrics/* (enforced per-handler via requireAdmin,
		// which is a no-op when no admin key is configured):
		//   Gated (mutating): /enable /disable /collect /test-alert
		//   Gated (data reads, consistent with /health /system /...): /status /dashboard
		//     plus /health /system /devices /drift /notifications /resolution /security
		//   /prometheus: never the admin key. It takes security.metrics_api_key alone; with none set it
		//     is open, and closed in a managed deployment (metricsKeyOnly).
		//   The /metrics/ws real-time stream opens with a one-time key from /ws-key, gated here.

		// Control endpoints
		metricsAPI.HandleFunc("/status", handler.MetricsHandler.GetMetricsStatus).Methods("GET")
		const whereMetrics = "set metrics.enabled (SHELLY_METRICS_ENABLED) in the server's configuration and restart the server"
		metricsAPI.HandleFunc("/enable", handler.fixedWhenManaged(handler.MetricsHandler.EnableMetrics, whereMetrics)).Methods("POST")
		metricsAPI.HandleFunc("/disable", handler.fixedWhenManaged(handler.MetricsHandler.DisableMetrics, whereMetrics)).Methods("POST")
		metricsAPI.HandleFunc("/collect", handler.MetricsHandler.CollectMetrics).Methods("POST")

		// Dashboard endpoints
		metricsAPI.HandleFunc("/dashboard", handler.MetricsHandler.GetDashboardMetrics).Methods("GET")
		metricsAPI.HandleFunc("/test-alert", handler.MetricsHandler.SendTestAlert).Methods("POST")
		metricsAPI.HandleFunc("/ws-key", handler.MetricsHandler.IssueWebSocketKey).Methods("POST")

		// Health and summary endpoints (admin-key protected if configured)
		metricsAPI.HandleFunc("/health", handler.MetricsHandler.GetHealth).Methods("GET")
		metricsAPI.HandleFunc("/system", handler.MetricsHandler.GetSystemMetrics).Methods("GET")
		metricsAPI.HandleFunc("/devices", handler.MetricsHandler.GetDevicesMetrics).Methods("GET")
		metricsAPI.HandleFunc("/drift", handler.MetricsHandler.GetDriftSummary).Methods("GET")
		metricsAPI.HandleFunc("/notifications", handler.MetricsHandler.GetNotificationSummary).Methods("GET")
		metricsAPI.HandleFunc("/resolution", handler.MetricsHandler.GetResolutionSummary).Methods("GET")

		// Prometheus endpoint
		metricsAPI.Handle("/prometheus", handler.metricsKeyOnly(handler.MetricsHandler.PrometheusHandler())).Methods("GET")
	}

	// Discovery route
	api.HandleFunc("/devices/check", admin(handler.CheckDevicesHandler)).Methods("POST")
	api.HandleFunc("/discover", admin(handler.DiscoverHandler)).Methods("POST")
	api.HandleFunc("/discover", admin(handler.GetDeviceSearch)).Methods("GET")
	api.HandleFunc("/discover/automatic", admin(handler.SetSearchByItself)).Methods("PUT")

	// Provisioning routes
	api.HandleFunc("/provisioning/status", admin(handler.GetProvisioningStatus)).Methods("GET")
	api.HandleFunc("/provisioning/provision", admin(handler.ProvisionDevices)).Methods("POST")

	// UI-facing provisioning task/agent routes (admin-key auth)
	api.HandleFunc("/provisioning/tasks", handler.ListProvisioningTasksUI).Methods("GET")
	api.HandleFunc("/provisioning/tasks", handler.CreateProvisioningTaskUI).Methods("POST")
	api.HandleFunc("/provisioning/tasks/{id}", handler.GetProvisioningTaskUI).Methods("GET")
	api.HandleFunc("/provisioning/tasks/{id}/cancel", handler.CancelProvisioningTaskUI).Methods("POST")
	api.HandleFunc("/provisioning/session", handler.GetProvisioningSession).Methods("GET")
	api.HandleFunc("/provisioning/session", handler.StartProvisioningSession).Methods("POST")
	api.HandleFunc("/provisioning/session/ask", handler.StartAskingProvisioningSession).Methods("POST")
	api.HandleFunc("/provisioning/session/stop", handler.StopProvisioningSession).Methods("POST")
	api.HandleFunc("/provisioning/session/devices/{id}/set-up", handler.SetUpSessionDevice).Methods("POST")
	api.HandleFunc("/provisioning/session/devices/{id}/set-up-with", handler.SetUpSessionDeviceWith).Methods("POST")
	api.HandleFunc("/provisioning/session/devices/{id}/skip", handler.SkipSessionDevice).Methods("POST")
	api.HandleFunc("/provisioning/session/devices/{id}/set-up-again", handler.SetUpSessionDeviceAgain).Methods("POST")
	api.HandleFunc("/provisioning/session/devices/{id}/look-again", handler.LookForSessionDeviceAgain).Methods("POST")
	api.HandleFunc("/provisioning/agents", handler.ListProvisioningAgentsUI).Methods("GET")
	api.HandleFunc("/provisioning/agents/"+agentIDVar+"/status", handler.GetProvisioningAgentStatusUI).Methods("GET")

	// Provisioner agent management routes. The agent calls six of them (register, poll, task status,
	// session scan, report discovered devices, health; registerAgentRequests) with its own key or the admin key; the rest
	// create tasks and list what the agents reported, so they take the admin key alone. The shared agent key
	// is enough for register and health. Poll, task status, scan and report act for one agent, so their handlers
	// also need the token issued at registration (X-Agent-Token); the admin key needs none, except for a
	// scan. With an agent port, the six are answered there and refused here.
	agent := handler.agentOrAdmin
	if handler.agentPort != 0 {
		agent = handler.onItsOwnPort
	}
	registerAgentRequests(api, handler, agent)
	api.HandleFunc("/provisioner/agents", admin(handler.GetProvisionerAgents)).Methods("GET")
	api.HandleFunc("/provisioner/agents/"+agentIDVar, admin(handler.DeleteProvisionerAgent)).Methods("DELETE")
	api.HandleFunc("/provisioner/agents/"+agentIDVar+"/approve", admin(handler.ApproveProvisionerAgent)).Methods("POST")
	api.HandleFunc("/provisioner/agents/"+agentIDVar+"/reject", admin(handler.RejectProvisionerAgent)).Methods("POST")
	api.HandleFunc("/provisioner/enrolments", admin(handler.PreapproveProvisionerAgent)).Methods("POST")
	api.HandleFunc("/provisioner/tasks", admin(handler.CreateProvisioningTask)).Methods("POST")
	api.HandleFunc("/provisioner/tasks", admin(handler.GetProvisioningTasks)).Methods("GET")
	api.HandleFunc("/provisioner/discovered-devices", admin(handler.GetDiscoveredDevices)).Methods("GET")

	// DHCP routes
	api.HandleFunc("/dhcp/reservations", admin(handler.GetDHCPReservations)).Methods("GET")
	api.HandleFunc("/dhcp/router/test", admin(handler.TestDHCPRouter)).Methods("GET")

	// Export/Import routes (if handlers are configured)
	if handler.ExportHandlers != nil {
		handler.ExportHandlers.AddExportRoutes(api)
	}
	if handler.ImportHandlers != nil {
		handler.ImportHandlers.AddImportRoutes(api)
	}
}
