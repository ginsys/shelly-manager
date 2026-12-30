package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gorilla/mux"
	"gorm.io/gorm"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/gate"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/metrics"
	"github.com/ginsys/shelly-manager/internal/notification"
	"github.com/ginsys/shelly-manager/internal/redact"
	dhcprouter "github.com/ginsys/shelly-manager/internal/router"
	"github.com/ginsys/shelly-manager/internal/security/apikey"
	"github.com/ginsys/shelly-manager/internal/service"
	"github.com/ginsys/shelly-manager/internal/shelly"
	"github.com/ginsys/shelly-manager/internal/version"
)

// Handler contains dependencies for API handlers
type Handler struct {
	DB                  database.DatabaseInterface
	Service             *service.ShellyService
	NotificationHandler *notification.Handler
	MetricsHandler      *metrics.Handler
	ConfigService       *configuration.Service
	ExportHandlers      *ExportHandlers
	ImportHandlers      *ImportHandlers
	logger              *logging.Logger
	// DHCPRouter is the router of the settings, nil where there is none.
	DHCPRouter *dhcprouter.Client
	// adminKey provides simple guard for sensitive endpoints until full auth is implemented. The export,
	// import and metrics handlers read the same key once ShareAdminKey has run, so a rotation switches
	// all of them at once.
	adminKey apikey.Key
	// AgentAPIKey is the second key, accepted next to the admin key on the provisioner agent
	// routes only. Empty means the agent routes accept the admin key alone.
	AgentAPIKey string
	// metricsKey and managed are security.metrics_api_key and security.managed_deployment; set once at start-up.
	metricsKey string
	managed    bool
	// noAdminAuth is security.admin_auth "none": there is no admin key; set once at start-up.
	noAdminAuth bool
	// agentPort is server.agent_port, the agent's own port; 0 is none. Set once at start-up.
	agentPort int
	// strictEnrolment is security.agent_enrolment "strict"; set once at start-up.
	strictEnrolment bool
	// driftSchedulerEnabled is whether this process runs the drift scheduler; set once at start-up.
	driftSchedulerEnabled bool
	// configuration is how the server is set up, noted once at start-up (SetConfiguration).
	configuration configurationAnswer
	// adminKeyChanged says the admin key was rotated since the start.
	adminKeyChanged atomic.Bool
	// Version/banner support
	serverStartedAt time.Time
	// gitSHA is the revision this binary was built from, or "" when the build carries none.
	gitSHA string
	// background tracks goroutines that handlers start after they answer, such as the cleanup
	// of expired discovered devices.
	background sync.WaitGroup
	// registryPurgedAt is when the provisioner registry purge last started, in Unix nanoseconds.
	registryPurgedAt atomic.Int64
	// gate is held by every request and background job while it uses the database.
	gate *gate.Gate
}

// WaitBackground blocks until the background work that handlers started has finished. Call it
// before closing the database the handlers use, so that work never reads a closed database.
func (h *Handler) WaitBackground() { h.background.Wait() }

// NewHandler creates a new API handler
func NewHandler(db database.DatabaseInterface, svc *service.ShellyService, notificationHandler *notification.Handler) *Handler {
	return NewHandlerWithLogger(db, svc, notificationHandler, nil, logging.GetDefault())
}

// NewHandlerWithLogger creates a new API handler with custom logger
func NewHandlerWithLogger(db database.DatabaseInterface, svc *service.ShellyService, notificationHandler *notification.Handler, metricsHandler *metrics.Handler, logger *logging.Logger) *Handler {
	// Create configuration service
	configService := configuration.NewService(db.GetDB(), logger)
	// The drift scheduler holds the same gate as the requests.
	configService.Gate = &gate.Gate{}

	return &Handler{
		gate:                configService.Gate,
		DB:                  db,
		Service:             svc,
		NotificationHandler: notificationHandler,
		MetricsHandler:      metricsHandler,
		ConfigService:       configService,
		logger:              logger,
		serverStartedAt:     time.Now(),
		gitSHA:              buildRevision(),
	}
}

// SetAdminAPIKey sets the in-memory admin key for guarding sensitive operations.
func (h *Handler) SetAdminAPIKey(key string) { h.adminKey.Set(key) }

// AdminAPIKey returns the current admin key, or "" when none is set.
func (h *Handler) AdminAPIKey() string { return h.adminKey.Get() }

// ShareAdminKey makes the export, import and metrics handlers read this handler's admin key, so one
// change of it, RotateAdminKey, switches all of them at once. Call it when the handlers are
// assembled, after they are attached; their own earlier keys are dropped.
func (h *Handler) ShareAdminKey() {
	if h.ExportHandlers != nil {
		h.ExportHandlers.adminKey.Share(&h.adminKey)
	}
	if h.ImportHandlers != nil {
		h.ImportHandlers.adminKey.Share(&h.adminKey)
	}
	if h.MetricsHandler != nil {
		h.MetricsHandler.ShareAdminKey(&h.adminKey)
	}
}

// SetAgentAPIKey sets the in-memory key the provisioner agents send. It opens the agent routes and
// nothing else.
func (h *Handler) SetAgentAPIKey(key string) { h.AgentAPIKey = key }

// SetMetricsAPIKey sets the key of the Prometheus address. Call it before the routes are set up.
func (h *Handler) SetMetricsAPIKey(key string) { h.metricsKey = key }

// SetManagedDeployment says the installation is managed from outside. Call it before the routes are set up.
func (h *Handler) SetManagedDeployment(managed bool) { h.managed = managed }

// SetNoAdminAuth says the installation runs without an admin key. Call it before the routes are set up.
func (h *Handler) SetNoAdminAuth(none bool) { h.noAdminAuth = none }

// SetAgentPort says on which port the agent's requests are answered; 0 is none. Call it before the
// routes are set up.
func (h *Handler) SetAgentPort(port int) { h.agentPort = port }

// SetAgentEnrolment sets who may enrol a provisioner agent: "strict" lets in only an approved agent (no keyless
// register, and the token of a row that is not approved authorizes nothing), any other value leaves enrolment
// open as it was. The config check has refused any other value at start-up.
func (h *Handler) SetAgentEnrolment(mode string) { h.strictEnrolment = mode == config.EnrolmentStrict }

// fixedWhenManaged guards a route that changes, on this one server, what a managed deployment sets for
// all of them: there it answers 403, after the admin key, with where to make the change.
func (h *Handler) fixedWhenManaged(next http.HandlerFunc, where string) http.HandlerFunc {
	if !h.managed {
		return next
	}
	return h.adminOnly(func(w http.ResponseWriter, r *http.Request) {
		h.responseWriter().WriteError(w, r, http.StatusForbidden, apiresp.ErrCodeManagedDeployment,
			"This installation is managed from outside (security.managed_deployment): "+where, nil)
	})
}

// metricsKeyOnly guards the Prometheus address. With a metrics key set only that key opens it, neither
// the admin key nor the agent key. With none it is open, and closed in a managed deployment. The codes
// differ from UNAUTHORIZED, on which the web UI asks for the admin key.
func (h *Handler) metricsKeyOnly(next http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case h.metricsKey != "" && !apikey.Authorized(r, h.metricsKey):
			h.responseWriter().WriteError(w, r, http.StatusUnauthorized, apiresp.ErrCodeMetricsKeyRequired,
				"This address answers only with the metrics key (security.metrics_api_key), which the web page does not hold", nil)
		case h.metricsKey == "" && h.managed:
			h.responseWriter().WriteError(w, r, http.StatusForbidden, apiresp.ErrCodeManagedDeployment,
				"This address is closed in a managed deployment until a metrics key is set (security.metrics_api_key)", nil)
		default:
			next.ServeHTTP(w, r)
		}
	}
}

// requireAdmin checks Authorization or X-API-Key against the admin key.
func (h *Handler) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !h.holdsAdminKey(r) {
		h.responseWriter().WriteError(w, r, http.StatusUnauthorized, apiresp.ErrCodeUnauthorized, "Admin authorization required", nil)
		return false
	}
	return true
}

// requireAgentOrAdmin is requireAdmin for the routes the provisioner agent calls: it accepts the agent
// key as well. With no admin key set the route stays open, as every guarded route does; an unset agent
// key adds no credential. On the agent's port only the agent key passes.
func (h *Handler) requireAgentOrAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !h.holdsAdminKey(r) && !apikey.Authorized(r, h.AgentAPIKey) {
		h.responseWriter().WriteError(w, r, http.StatusUnauthorized, apiresp.ErrCodeUnauthorized, "Authorization required", nil)
		return false
	}
	return true
}

// RotateAdminKey updates the in-memory admin key used by API/WS/export/import handlers, all at once
// (they read one shared key, see ShareAdminKey).
// Body: {"new_key": "..."}
func (h *Handler) RotateAdminKey(w http.ResponseWriter, r *http.Request) {
	// Require current admin privileges
	if !h.requireAdmin(w, r) {
		return
	}
	// Parse new key
	var body struct {
		NewKey string `json:"new_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid JSON request body")
		return
	}
	if strings.TrimSpace(body.NewKey) == "" {
		h.responseWriter().WriteValidationError(w, r, "new_key is required")
		return
	}
	// Header handling drops trailing whitespace, and leading whitespace in
	// X-API-Key, so such a key cannot be presented reliably. Refuse it; never
	// trim, so the stored key is the one the operator typed.
	if body.NewKey != strings.TrimSpace(body.NewKey) {
		h.responseWriter().WriteValidationError(w, r, "new_key must not start or end with whitespace")
		return
	}

	if h.metricsKey != "" && body.NewKey == h.metricsKey {
		h.responseWriter().WriteValidationError(w, r, "new_key must differ from security.metrics_api_key")
		return
	}

	// The start refuses these two to be equal beside an agent port (config.ValidateAgentPort).
	if h.agentPort != 0 && body.NewKey == h.AgentAPIKey {
		h.responseWriter().WriteValidationError(w, r, "new_key must differ from security.agent_api_key")
		return
	}

	// One store switches every handler that shares the key (ShareAdminKey).
	h.adminKey.Set(body.NewKey)
	h.adminKeyChanged.Store(true)

	if h.logger != nil {
		h.logger.WithFields(map[string]any{
			"component":  "admin",
			"action":     "rotate_admin_key",
			"request_id": r.Context().Value("request_id"),
		}).Info("Admin API key rotated")
	}

	h.responseWriter().WriteSuccess(w, r, map[string]any{"rotated": true})
}

// writeJSON writes a JSON response and logs any encoding errors
func (h *Handler) writeJSON(w http.ResponseWriter, data interface{}) {
	body, err := json.Marshal(data)
	if err != nil {
		if h.logger != nil {
			h.logger.Error("Failed to marshal JSON response", "error", err)
		}
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	body = append(body, '\n')
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if _, writeErr := w.Write(body); writeErr != nil && h.logger != nil {
		h.logger.Error("Failed to write JSON response", "error", writeErr)
	}
}

// responseWriter returns a standardized API response writer
func (h *Handler) responseWriter() *apiresp.ResponseWriter {
	return apiresp.NewResponseWriter(h.logger)
}

// Healthz returns basic liveness: process is up and DB reachable.
func (h *Handler) Healthz(w http.ResponseWriter, r *http.Request) {
	type health struct {
		Status string `json:"status"`
	}
	// Basic DB check via lightweight query
	one := 0
	dbErr := h.DB.GetDB().Raw("SELECT 1").Scan(&one).Error
	status := "ok"
	if dbErr != nil || one != 1 {
		status = "degraded"
	}
	resp := health{Status: status}
	h.writeJSON(w, resp)
}

// Livez answers that the server runs. It asks no database: a liveness probe that fails with the
// database would restart a server that a restart cannot help. /readyz reports the database.
func (h *Handler) Livez(w http.ResponseWriter, _ *http.Request) {
	h.writeJSON(w, map[string]string{"status": "ok"})
}

// FastHealthz - Optimized health endpoint for test mode
func (h *Handler) FastHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	// Minimal JSON response for speed
	response := fmt.Sprintf(`{"status":"ok","timestamp":"%s","mode":"test"}`,
		time.Now().Format(time.RFC3339))
	if _, err := w.Write([]byte(response)); err != nil {
		// Log error but don't change response status as headers already sent
		h.logger.Error("Failed to write FastHealthz response", "error", err)
	}
}

// Version returns minimal API version/build info for UI mismatch banner. git_sha is the revision
// the server binary was built from; it is empty when the build carries none, and the UI then
// shows no banner. version is the application version the binary was stamped with ("dev" if none).
func (h *Handler) Version(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{
		"version":           version.Version,
		"api_version":       "dev",
		"server_started_at": h.serverStartedAt.Format(time.RFC3339),
		"git_sha":           h.gitSHA,
		// Says whether the page asks for an admin key at all.
		"admin_auth": config.AdminAuthKey,
	}
	if h.noAdminAuth {
		resp["admin_auth"] = config.AdminAuthNone
	}
	// Without an admin key, anybody could approve an agent, so the agent needs its own port.
	resp["provisioning_open"] = !h.noAdminAuth || h.agentPort != 0
	// Try to include database provider info if available
	if mgr, ok := h.DB.(interface{ GetProviderInfo() (string, string) }); ok {
		name, ver := mgr.GetProviderInfo()
		resp["database_provider_name"] = name
		resp["database_provider_version"] = ver
	}
	h.writeJSON(w, apiresp.Success(resp))
}

// Readyz returns readiness: the database answers and admits this server.
func (h *Handler) Readyz(w http.ResponseWriter, r *http.Request) {
	if err := h.DB.Ready(r.Context()); err != nil {
		h.logger.WithFields(map[string]any{"error": err.Error()}).Warn("Not ready: database")
		h.responseWriter().WriteError(w, r, http.StatusServiceUnavailable, apiresp.ErrCodeServiceUnavailable, "Dependency not ready (database)", nil)
		return
	}
	h.responseWriter().WriteSuccess(w, r, map[string]any{"ready": true})
}

// GetDevices handles GET /api/v1/devices
func (h *Handler) GetDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := h.DB.GetDevices()
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	// Pagination params (optional). If page_size not provided, return all items as single page.
	total := len(devices)
	pageSize := apiresp.GetQueryParamInt(r, "page_size", 0)
	page := apiresp.GetQueryParamInt(r, "page", 1)
	start, end := 0, total
	if pageSize > 0 {
		if page < 1 {
			page = 1
		}
		start = (page - 1) * pageSize
		if start > total {
			start = total
		}
		end = start + pageSize
		if end > total {
			end = total
		}
	} else {
		// Single-page default
		page = 1
		pageSize = total
	}

	pageDevices := devices
	if start != 0 || end != total {
		pageDevices = devices[start:end]
	}
	// Failures before readings: a reading stored in between then leaves an old failure beside the new
	// word, never a cleared failure beside an old "In sync".
	// A server built without the device service runs no check, so it has no failures to add.
	var failures map[uint]database.SearchProblem
	if h.Service != nil {
		if failures, err = h.Service.CheckFailures(pageDevices); err != nil {
			h.responseWriter().WriteInternalError(w, r, err)
			return
		}
	}
	// Only the devices of this answer are compared with their stored readings, before the
	// secrets are masked.
	checks, err := h.settingsChecks(pageDevices)
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	// The saved secrets inside Settings, Overrides and DesiredConfig never leave the API.
	answer := make([]listedDevice, len(pageDevices))
	for i, d := range pageDevices {
		answer[i] = listedDevice{Device: maskDeviceSecrets(d), SettingsCheck: checks[d.ID]}
		if failed, ok := failures[d.ID]; ok {
			answer[i].CheckFailed = &checkFailed{At: time.UnixMilli(failed.At).UTC(), Reason: failed.Reason}
		}
	}

	// Build pagination meta
	totalPages := 1
	if pageSize > 0 {
		if total%pageSize == 0 {
			totalPages = total / pageSize
		} else {
			totalPages = (total / pageSize) + 1
		}
		if total == 0 {
			totalPages = 1
		}
	}
	meta := &apiresp.Metadata{
		Page: &apiresp.PaginationMeta{
			Page:       page,
			PageSize:   pageSize,
			TotalPages: totalPages,
			HasNext:    page < totalPages,
			HasPrev:    page > 1,
		},
		Count:      intPtr(len(pageDevices)),
		TotalCount: intPtr(total),
	}

	h.responseWriter().WriteSuccessWithMeta(w, r, map[string]interface{}{"devices": answer}, meta)
}

// listedDevice is a device of the list, with what its stored reading shows of the saved settings.
type listedDevice struct {
	database.Device
	SettingsCheck *configuration.SettingsCheck `json:"settings_check,omitempty"`
	CheckFailed   *checkFailed                 `json:"check_failed,omitempty"`
}

// checkFailed says that the last check of a device could not read it, and that nothing has read it
// since.
type checkFailed struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

// settingsChecks compares the devices with their stored readings. It contacts none of them.
func (h *Handler) settingsChecks(devices []database.Device) (map[uint]*configuration.SettingsCheck, error) {
	return h.ConfigService.CheckKeptReadings(listedForComparison(devices))
}

// listedForComparison gives what a comparison with the stored readings needs of each device.
func listedForComparison(devices []database.Device) []configuration.ListedDevice {
	listed := make([]configuration.ListedDevice, len(devices))
	for i, d := range devices {
		listed[i] = configuration.ListedDevice{
			ID: d.ID, Type: d.Type, Settings: d.Settings, DesiredConfig: d.DesiredConfig,
			ConfigApplied: d.ConfigApplied, SettingsSentAt: d.SettingsSentAt,
		}
	}
	return listed
}

// badDeviceAddress answers an address that configuration.ValidDeviceAddress refuses. It does not
// repeat the address.
const badDeviceAddress = "ip must be an IPv4 address, a host name or a bracketed IPv6 address, each with an optional :port"

// descriptionLimit is the most characters a description of a device can have.
const descriptionLimit = 500

// badDescription says why a description cannot be stored, or nothing where it can.
func badDescription(text string) string {
	if utf8.RuneCountInString(text) > descriptionLimit {
		return fmt.Sprintf("The description can be at most %d characters.", descriptionLimit)
	}
	if strings.ContainsRune(text, 0) {
		return "The description must not contain a NUL character."
	}
	return ""
}

// AddDevice handles POST /api/v1/devices
func (h *Handler) AddDevice(w http.ResponseWriter, r *http.Request) {
	var device database.Device
	if err := json.NewDecoder(r.Body).Decode(&device); err != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid JSON request body")
		return
	}

	// A mask in the body has nothing stored to take its place: it is dropped, never stored.
	// With nothing stored no entry can be ambiguous, but a text that repeats a member name is refused.
	if err := restoreDeviceSecrets(&device, nil); err != nil {
		h.responseWriter().WriteValidationError(w, r, err.Error())
		return
	}

	// Checked before the settings, because their validation asks the device at this address.
	if !configuration.ValidDeviceAddress(device.IP) {
		h.responseWriter().WriteValidationError(w, r, badDeviceAddress)
		return
	}

	// Validate and normalize device settings
	if err := h.validateDeviceSettings(&device, func() (any, bool) { return h.probeGeneration(r.Context(), device.IP), true }); err != nil {
		h.responseWriter().WriteValidationError(w, r, fmt.Sprintf("Invalid device settings: %v", err))
		return
	}

	if bad := badDescription(device.Description); bad != "" {
		h.responseWriter().WriteValidationError(w, r, bad)
		return
	}

	// Nothing was sent to a device that is only being added, and nothing was read from it.
	device.ConfigApplied = false
	device.Hostname = ""

	// A device that nothing has seen yet is dated by the add, as an import dates a new one. MySQL
	// rejects a zero datetime with error 1292 (ginsys/shelly-manager#957).
	if device.LastSeen.IsZero() {
		device.LastSeen = time.Now()
	}

	if err := h.DB.AddDevice(&device); err != nil {
		// Enhanced error logging for debugging test issues
		h.logger.WithFields(map[string]any{
			"error":       err.Error(),
			"device_ip":   device.IP,
			"device_mac":  device.MAC,
			"device_type": device.Type,
			"settings":    maskJSONText(device.Settings),
			"component":   "api",
			"operation":   "add_device",
			"request_id":  r.Context().Value("request_id"),
		}).Error("AddDevice operation failed with detailed context")

		// A unique constraint violation is a conflict. The database seals driver text,
		// so the violation is read by type and the column is no longer known.
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict, "Device with this IP or MAC address already exists", nil)
			return
		}

		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	h.responseWriter().WriteCreated(w, r, maskDeviceSecrets(device))
}

// GetDevice handles GET /api/v1/devices/{id}
func (h *Handler) GetDevice(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	device, err := h.DB.GetDevice(uint(id))
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			h.responseWriter().WriteNotFoundError(w, r, "Device")
		} else {
			h.responseWriter().WriteInternalError(w, r, err)
		}
		return
	}

	h.responseWriter().WriteSuccess(w, r, maskDeviceSecrets(*device))
}

// sentField says that a request body sends a field. null counts as not sent, as it does for the
// decode into the device.
type sentField bool

// UnmarshalJSON implements json.Unmarshaler.
func (f *sentField) UnmarshalJSON(data []byte) error {
	if string(data) != "null" {
		*f = true
	}
	return nil
}

// sentDeviceFields are the fields of a device that a PUT writes, under the JSON names of
// database.Device.
type sentDeviceFields struct {
	IP          sentField `json:"ip"`
	MAC         sentField `json:"mac"`
	Type        sentField `json:"type"`
	Name        sentField `json:"name"`
	Description sentField `json:"description"`
	Firmware    sentField `json:"firmware"`
	Status      sentField `json:"status"`
	LastSeen    sentField `json:"last_seen"`
	Settings    sentField `json:"settings"`
	CreatedAt   sentField `json:"created_at"`
}

// unsent names the columns of the fields that the body does not send.
func (f sentDeviceFields) unsent() []string {
	var columns []string
	for _, field := range []struct {
		column string
		sent   sentField
	}{
		{"ip", f.IP}, {"mac", f.MAC}, {"type", f.Type}, {"name", f.Name}, {"description", f.Description}, {"firmware", f.Firmware},
		{"status", f.Status}, {"last_seen", f.LastSeen}, {"settings", f.Settings}, {"created_at", f.CreatedAt},
	} {
		if !field.sent {
			columns = append(columns, field.column)
		}
	}
	return columns
}

// sameSettings says that two settings texts are the same text or the same JSON document.
func sameSettings(a, b string) bool {
	if a == b {
		return true
	}
	docA, okA := decodeDocument(a)
	docB, okB := decodeDocument(b)
	return okA && okB && reflect.DeepEqual(docA, docB)
}

// UpdateDevice handles PUT /api/v1/devices/{id}
func (h *Handler) UpdateDevice(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Check if device exists
	existingDevice, err := h.DB.GetDevice(uint(id))
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			h.responseWriter().WriteNotFoundError(w, r, "Device")
		} else {
			h.responseWriter().WriteInternalError(w, r, err)
		}
		return
	}

	// Only the fields that the body sends are written. One that it leaves out, or sends as null,
	// keeps what the row holds at the save, whoever wrote it (ginsys/shelly-manager#957). A field
	// that it sends, also as an empty text, is taken as sent. The body is decoded over the stored
	// values, for the checks and the answer below. The three times are not prefilled: the version
	// check reads the updated_at that the client sent, and the save keeps a stored created_at and
	// last_seen where the body gives a zero one.
	updatedDevice := database.Device{
		IP:       existingDevice.IP,
		MAC:      existingDevice.MAC,
		Type:     existingDevice.Type,
		Name:     existingDevice.Name,
		Firmware: existingDevice.Firmware,
		Status:   existingDevice.Status,
		Settings: existingDevice.Settings,
	}
	// The first JSON value of the body is read once and decoded twice.
	var body json.RawMessage
	var sent sentDeviceFields
	err = json.NewDecoder(r.Body).Decode(&body)
	if err == nil {
		err = json.Unmarshal(body, &updatedDevice)
	}
	if err == nil {
		err = json.Unmarshal(body, &sent)
	}
	if err != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid JSON request body")
		return
	}

	if sent.Description {
		if bad := badDescription(updatedDevice.Description); bad != "" {
			h.responseWriter().WriteValidationError(w, r, bad)
			return
		}
	}

	// A zero last_seen keeps the stored one. It is not written at all: a status read can land right
	// before the save, and it does not move updated_at.
	if updatedDevice.LastSeen.IsZero() {
		sent.LastSeen = false
	}

	// Settings that the body leaves out are not read, so a stored text that nothing can read does
	// not refuse the save.
	keptSettings := updatedDevice.Settings == existingDevice.Settings
	if keptSettings {
		updatedDevice.Settings = ""
	}

	// The client read the device with its secrets masked: a mask that comes back takes the stored
	// value, so the mask is never saved over a secret.
	if err := restoreDeviceSecrets(&updatedDevice, existingDevice); err != nil {
		h.responseWriter().WriteValidationError(w, r, err.Error())
		return
	}

	// Validate and normalize device settings. Settings that come back as they were read are no
	// change and are not written: the same text, or the same document, since a restored mask is
	// encoded anew.
	if keptSettings || sameSettings(updatedDevice.Settings, existingDevice.Settings) {
		updatedDevice.Settings = existingDevice.Settings
		sent.Settings = false
	} else if err := h.validateDeviceSettings(&updatedDevice, func() (any, bool) { return storedGen(existingDevice) }); err != nil {
		h.responseWriter().WriteValidationError(w, r, fmt.Sprintf("Invalid device settings: %v", err))
		return
	}

	// A MAC that comes back as it is stored is not written either. A row that the upgrade left in a
	// typed form would otherwise take the form that another row holds, and be refused.
	if updatedDevice.MAC == existingDevice.MAC {
		sent.MAC = false
	}

	// Update existing device with new data
	updatedDevice.ID = existingDevice.ID
	// The write keeps a login that was saved after the read above, unless the request changes it.
	if err := h.Service.UpdateDeviceKeepingLogin(existingDevice, &updatedDevice, sent.unsent()...); err != nil {
		if errors.Is(err, service.ErrBadDeviceAddress) {
			h.responseWriter().WriteValidationError(w, r, badDeviceAddress)
			return
		}
		if errors.Is(err, service.ErrDeviceChanged) {
			h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict,
				"The device changed after you read it. Reload it and try again.", nil)
			return
		}
		// The device was deleted after the read above.
		if errors.Is(err, gorm.ErrRecordNotFound) {
			h.responseWriter().WriteNotFoundError(w, r, "Device")
			return
		}
		h.logger.WithFields(map[string]any{
			"error":      err.Error(),
			"device_id":  updatedDevice.ID,
			"device_ip":  updatedDevice.IP,
			"device_mac": updatedDevice.MAC,
			"component":  "api",
			"operation":  "update_device",
			"request_id": r.Context().Value("request_id"),
		}).Error("UpdateDevice operation failed with detailed context")

		if errors.Is(err, gorm.ErrDuplicatedKey) {
			h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict, "Device with this IP or MAC address already exists", nil)
			return
		}

		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	h.responseWriter().WriteSuccess(w, r, maskDeviceSecrets(updatedDevice))
}

// DeleteDevice handles DELETE /api/v1/devices/{id}
func (h *Handler) DeleteDevice(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	if err := h.DB.DeleteDevice(uint(id)); err != nil {
		// If device doesn't exist, still return 204 (idempotent delete)
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			h.responseWriter().WriteInternalError(w, r, err)
			return
		}
	}

	h.responseWriter().WriteNoContent(w, r)
}

func intPtr(i int) *int { return &i }

// GetProvisioningStatus handles GET /api/v1/provisioning/status
func (h *Handler) GetProvisioningStatus(w http.ResponseWriter, r *http.Request) {
	status := map[string]interface{}{
		"status":         "idle",
		"devices":        []string{},
		"last_run":       nil,
		"next_run":       nil,
		"auto_provision": false,
	}

	h.responseWriter().WriteSuccess(w, r, status)
}

// ProvisionDevices handles POST /api/v1/provisioning/provision
func (h *Handler) ProvisionDevices(w http.ResponseWriter, r *http.Request) {
	response := map[string]interface{}{
		"status":  "provisioning_started",
		"message": "Device provisioning has been initiated",
	}

	h.responseWriter().WriteSuccess(w, r, response)
}

// TestDHCPRouter handles GET /api/v1/dhcp/router/test. The answer holds the result and nothing else: what
// went wrong in detail, which can name the router's address, goes to the log.
func (h *Handler) TestDHCPRouter(w http.ResponseWriter, r *http.Request) {
	result, err := h.DHCPRouter.Test(r.Context())
	if err != nil {
		h.logger.WithFields(map[string]any{
			"component": "router",
			"result":    string(result),
			"error":     err.Error(),
		}).Warn("Router test failed")
	}
	h.responseWriter().WriteSuccess(w, r, map[string]dhcprouter.Result{"result": result})
}

// deviceReservation is what the router reserves for one device.
type deviceReservation struct {
	DeviceID uint   `json:"device_id"`
	IP       string `json:"ip"`
	Hostname string `json:"hostname"`
	// The differs fields are false where one of the two sides is not known.
	AddressDiffers  bool `json:"address_differs"`
	HostnameDiffers bool `json:"hostname_differs"`
}

// GetDHCPReservations handles GET /api/v1/dhcp/reservations. It names the devices that the router of
// the settings reserves an address for. A router that cannot be read is an error, never an empty list.
func (h *Handler) GetDHCPReservations(w http.ResponseWriter, r *http.Request) {
	answer := struct {
		Configured   bool                `json:"configured"`
		Reservations []deviceReservation `json:"reservations"`
	}{Reservations: []deviceReservation{}}
	if h.DHCPRouter == nil {
		h.responseWriter().WriteSuccess(w, r, answer)
		return
	}
	answer.Configured = true

	// The router first: no read of the database stays open while the router takes its time.
	rows, result, err := h.DHCPRouter.Reservations(r.Context())
	if err != nil {
		h.writeRouterFailure(w, r, result, err)
		return
	}
	devices, err := h.DB.GetDevices()
	if err != nil {
		h.logger.WithFields(map[string]any{"component": "router", "error": err.Error()}).Error("Failed to get devices")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	// The router can hold two rows for one hardware address, in two subnet rows of the set network. Its
	// first one is shown.
	byMAC := map[string]dhcprouter.Reservation{}
	for _, row := range rows {
		mac := configuration.StoredMAC(row.MAC)
		if _, seen := byMAC[mac]; !seen {
			byMAC[mac] = row
		}
	}
	for _, device := range devices {
		row, ok := byMAC[configuration.StoredMAC(device.MAC)]
		if !ok {
			continue
		}
		// The address of a device can carry a port, or be a host name, which says nothing about it.
		host := device.IP
		if withoutPort, _, splitErr := net.SplitHostPort(host); splitErr == nil {
			host = withoutPort
		}
		// The zero address of a host name is not IPv4.
		address, _ := netip.ParseAddr(host)
		answer.Reservations = append(answer.Reservations, deviceReservation{
			DeviceID:        device.ID,
			IP:              row.IP.String(),
			Hostname:        row.Hostname,
			AddressDiffers:  address.Unmap().Is4() && address.Unmap() != row.IP,
			HostnameDiffers: device.Hostname != "" && row.Hostname != "" && !strings.EqualFold(device.Hostname, row.Hostname),
		})
	}
	h.responseWriter().WriteSuccess(w, r, answer)
}

// ControlDevice handles POST /api/v1/devices/{id}/control
func (h *Handler) ControlDevice(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Parse request body
	var req struct {
		Action string                 `json:"action"`
		Params map[string]interface{} `json:"params"`
		Force  bool                   `json:"force"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid JSON request body")
		return
	}

	// Validate action
	if req.Action == "" {
		h.responseWriter().WriteValidationError(w, r, "Action is required")
		return
	}

	// Pass force flag into params
	if req.Force {
		if req.Params == nil {
			req.Params = make(map[string]interface{})
		}
		req.Params["force"] = true
	}

	// Execute control command
	if err := h.Service.ControlDevice(uint(id), req.Action, req.Params); err != nil {
		if errors.Is(err, service.ErrDeviceOffline) {
			h.responseWriter().WriteError(w, r, http.StatusServiceUnavailable, apiresp.ErrCodeDeviceOffline,
				"Device is offline. Set \"force\": true to attempt anyway.", nil)
			return
		}
		if errors.Is(err, service.ErrInvalidChannel) {
			h.responseWriter().WriteValidationError(w, r, map[string]string{"channel": err.Error()})
			return
		}
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"action":    req.Action,
			"error":     err.Error(),
		}).Error("Device control failed")
		h.writeDeviceReadError(w, r, err)
		return
	}

	h.responseWriter().WriteSuccess(w, r, map[string]interface{}{
		"status":    "success",
		"device_id": id,
		"action":    req.Action,
	})
}

// GetDeviceStatus handles GET /api/v1/devices/{id}/status
func (h *Handler) GetDeviceStatus(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Get device status
	status, err := h.Service.GetDeviceStatus(uint(id))
	if err != nil {
		if errors.Is(err, service.ErrDeviceOffline) {
			h.responseWriter().WriteError(w, r, http.StatusServiceUnavailable, apiresp.ErrCodeDeviceOffline, "Device is offline", nil)
			return
		}
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to get device status")
		h.writeDeviceReadError(w, r, err)
		return
	}

	h.responseWriter().WriteSuccess(w, r, status)
}

// GetDeviceEnergy handles GET /api/v1/devices/{id}/energy
func (h *Handler) GetDeviceEnergy(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Get channel from query params (default to 0)
	channel := 0
	if ch := r.URL.Query().Get("channel"); ch != "" {
		if c, parseErr := strconv.Atoi(ch); parseErr == nil {
			channel = c
		}
	}

	// Get energy data
	energy, err := h.Service.GetDeviceEnergy(uint(id), channel)
	if err != nil {
		if errors.Is(err, service.ErrDeviceOffline) {
			h.responseWriter().WriteError(w, r, http.StatusServiceUnavailable, apiresp.ErrCodeDeviceOffline, "Device is offline", nil)
			return
		}
		if errors.Is(err, shelly.ErrOperationNotSupported) {
			// A normal answer of a device without a meter, so it is no error of the manager.
			h.logger.WithFields(map[string]any{
				"device_id": id,
				"channel":   channel,
				"error":     err.Error(),
			}).Debug("Device gives no power reading")
			h.responseWriter().WriteExpectedError(w, r, http.StatusNotFound, apiresp.ErrCodeNotFound,
				fmt.Sprintf("The device gives no power reading on channel %d.", channel), nil)
			return
		}
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"channel":   channel,
			"error":     err.Error(),
		}).Error("Failed to get energy data")
		h.writeDeviceReadError(w, r, err)
		return
	}

	h.responseWriter().WriteSuccess(w, r, energy)
}

// GetDeviceConfig handles GET /api/v1/devices/{id}/config
func (h *Handler) GetDeviceConfig(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Get device configuration
	config, err := h.Service.GetDeviceConfig(uint(id))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// A device that was never imported has no stored configuration.
		h.responseWriter().WriteNotFoundError(w, r, "Imported device configuration")
		return
	}
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to get device config")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	// The stored record keeps the real values; only the answer is masked.
	h.responseWriter().WriteSuccess(w, r, maskDeviceConfig(config))
}

// writeDeviceUnanswered answers a device that did not answer in time with 504 and the error's text,
// which names the device and its address (ginsys/shelly-manager#755), and reports whether it did. It
// matches the service's own DeviceUnansweredError and not the timeout itself, so only a call that the
// service wrapped as one reads "did not answer": the service says there whether a command left, and
// an apply, which it does not wrap, is never told so.
func (h *Handler) writeDeviceUnanswered(w http.ResponseWriter, r *http.Request, err error) bool {
	var unanswered *service.DeviceUnansweredError
	if !errors.As(err, &unanswered) {
		return false
	}
	h.logger.WithFields(map[string]any{
		"device_id": unanswered.DeviceID,
		"device_ip": unanswered.IP,
	}).Warn("Device did not answer")
	h.responseWriter().WriteError(w, r, http.StatusGatewayTimeout, apiresp.ErrCodeDeviceUnreachable, unanswered.Error(), nil)
	return true
}

// writeDeviceLoginRefused answers a device that rejected the stored login with 502 and the message
// that names the fix, and reports whether it did. It is not 401, which would read as the caller's
// own login to this API failing. It runs before writeDeviceUnanswered: a refused login whose
// identity read then timed out is still a refused login (ginsys/shelly-manager#759).
func (h *Handler) writeDeviceLoginRefused(w http.ResponseWriter, r *http.Request, err error) bool {
	if !shelly.IsAuthError(err) {
		return false
	}
	h.responseWriter().WriteError(w, r, http.StatusBadGateway, apiresp.ErrCodeExternalServiceError,
		"The device rejected the stored credentials; change them in the Device Login card on the device's page, or with PUT /api/v1/devices/{id}/config/auth", nil)
	return true
}

// writeDeviceReadError reports a failed read from a physical device. A device
// that rejects our login is an upstream problem the caller can act on (fix the
// stored credentials), so it gets 502 with a specific message instead of a
// generic 500. It is not 401, which would read as the caller's own login to
// this API failing. A device that is not the stored one (configuration.ErrDeviceIdentity) gets the
// 409 that control gives; no error carries both that and a refusal (service.loginRefusedBy keeps the
// identity error alone), so the order of the two checks is free. A device that did not answer gets
// 504 (writeDeviceUnanswered).
func (h *Handler) writeDeviceReadError(w http.ResponseWriter, r *http.Request, err error) {
	if h.writeDeviceLoginRefused(w, r, err) {
		return
	}
	if errors.Is(err, configuration.ErrDeviceIdentity) {
		h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict, err.Error(), nil)
		return
	}
	if h.writeDeviceUnanswered(w, r, err) {
		return
	}
	h.responseWriter().WriteInternalError(w, r, err)
}

// writeSettingsReadError reports a failed read of a device's settings into the manager, with the
// reason in the error's details, so a client reads one field and never the text. The codes are those
// of writeDeviceReadError. A failure that is no SettingsReadError is the manager's own; a base
// template that cannot be read is said as such, also by what starts a search or a check.
func (h *Handler) writeSettingsReadError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, service.ErrBaseLogin) {
		h.responseWriter().WriteError(w, r, http.StatusInternalServerError, apiresp.ErrCodeInternalServer,
			err.Error(), "base_template_unreadable")
		return
	}
	var read *service.SettingsReadError
	if !errors.As(err, &read) {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	status, code := http.StatusInternalServerError, apiresp.ErrCodeInternalServer
	switch {
	case errors.Is(err, configuration.ErrDeviceIdentity):
		status, code = http.StatusConflict, apiresp.ErrCodeConflict
	case read.Reason == database.ProblemNoAnswer:
		status, code = http.StatusGatewayTimeout, apiresp.ErrCodeDeviceUnreachable
	case read.Reason != database.ProblemReadFailed:
		status, code = http.StatusBadGateway, apiresp.ErrCodeExternalServiceError
	}
	h.responseWriter().WriteError(w, r, status, code, read.Error(), read.Reason)
}

// GetCurrentDeviceConfig handles GET /api/v1/devices/{id}/config/current
// Returns the current live device configuration directly from the device
func (h *Handler) GetCurrentDeviceConfig(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Read the current configuration from the device without storing it; POST
	// /config/import is the read that is kept.
	config, err := h.Service.ReadDeviceConfig(uint(id))
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to get current device config from device")
		h.writeDeviceReadError(w, r, err)
		return
	}

	h.responseWriter().WriteSuccess(w, r, maskDeviceConfig(config))
}

// GetCurrentDeviceConfigNormalized handles GET /api/v1/devices/{id}/config/current/normalized
// Returns the current live device configuration in normalized format for comparison
func (h *Handler) GetCurrentDeviceConfigNormalized(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Read the current configuration from the device without storing it.
	config, err := h.Service.ReadDeviceConfig(uint(id))
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to get current device config from device for normalization")
		h.writeDeviceReadError(w, r, err)
		return
	}

	// Parse the reading for normalization, with its secrets masked: the normalized form carries keys it
	// does not know as they are.
	var rawConfig map[string]interface{}
	if err := json.Unmarshal(maskDeviceConfig(config).Config, &rawConfig); err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to parse device config for normalization")
		h.responseWriter().WriteError(w, r, http.StatusInternalServerError, apiresp.ErrCodeInternalServer, "Failed to parse device configuration", nil)
		return
	}

	// Normalize the configuration
	normalizer := NewConfigNormalizer()
	normalized := normalizer.NormalizeRawConfig(rawConfig)

	h.responseWriter().WriteSuccess(w, r, map[string]interface{}{"configuration": normalized})
}

// ImportDeviceConfig handles POST /api/v1/devices/{id}/config/import
func (h *Handler) ImportDeviceConfig(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Import configuration from device
	config, err := h.Service.ImportDeviceConfig(uint(id))
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to import device config")
		h.writeSettingsReadError(w, r, err)
		return
	}

	h.responseWriter().WriteSuccess(w, r, maskDeviceConfig(config))
}

// GetImportStatus handles GET /api/v1/devices/{id}/config/status
func (h *Handler) GetImportStatus(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Get import status for device
	status, err := h.Service.GetImportStatus(uint(id))
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to get import status")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	h.responseWriter().WriteSuccess(w, r, status)
}

// BulkImportConfigs handles POST /api/v1/config/bulk-import. It reads the live configuration of
// each named device into the manager, as POST /devices/{id}/config/import does for one device.
func (h *Handler) BulkImportConfigs(w http.ResponseWriter, r *http.Request) {
	// Admin before any parsing or device contact.
	if !h.requireAdmin(w, r) {
		return
	}
	selection, ok := h.decodeBulkRequest(w, r)
	if !ok {
		return
	}

	ctx, cancel := bulkReadContext(r)
	defer cancel()
	result := h.runBulkConfig(ctx, selection, "import", func(id uint) (uint, error) {
		config, err := h.Service.ImportDeviceConfig(id)
		if err != nil {
			return 0, err
		}
		return config.ID, nil
	})
	h.responseWriter().WriteSuccess(w, r, result)
}

// DetectConfigDrift handles GET /api/v1/devices/{id}/config/drift
func (h *Handler) DetectConfigDrift(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Detect configuration drift
	drift, err := h.Service.DetectConfigDrift(uint(id))
	if err != nil {
		if errors.Is(err, service.ErrDeviceOffline) {
			h.responseWriter().WriteError(w, r, http.StatusServiceUnavailable, apiresp.ErrCodeDeviceOffline, "Device is offline", nil)
			return
		}
		if errors.Is(err, configuration.ErrNoDesiredConfig) {
			h.logger.WithFields(map[string]any{
				"device_id": id,
			}).Warn("No desired configuration for drift detection")
			h.responseWriter().WriteError(w, r, http.StatusNotFound, apiresp.ErrCodeNotFound, err.Error(), nil)
			return
		}
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to detect config drift")
		h.writeDeviceReadError(w, r, err)
		return
	}

	if drift == nil {
		response := map[string]interface{}{
			"device_id": id,
			"drift":     false,
			"message":   "No configuration drift detected",
		}
		h.responseWriter().WriteSuccess(w, r, response)
		return
	}

	h.responseWriter().WriteSuccess(w, r, drift)
}

// BulkDetectConfigDrift handles POST /api/v1/config/bulk-drift-detect for the named devices.
func (h *Handler) BulkDetectConfigDrift(w http.ResponseWriter, r *http.Request) {
	// Admin before any parsing or device contact.
	if !h.requireAdmin(w, r) {
		return
	}
	selection, ok := h.decodeBulkRequest(w, r)
	if !ok {
		return
	}
	ctx, cancel := bulkReadContext(r)
	defer cancel()
	result, err := h.Service.BulkDetectConfigDrift(ctx, selection.IDs, selection.StopOnError)
	if err != nil {
		h.logger.WithFields(map[string]any{
			"error": err.Error(),
		}).Error("Failed to perform bulk drift detection")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, result)
}

// writeTemplateNameConflict maps a template name that is in use to a 409. A duplicated key can also be
// the id, and the database seals the driver text that would tell the two apart, so the database is asked
// whether a template other than id has the name. It compares as its unique index does.
// Reports whether the error was handled.
func (h *Handler) writeTemplateNameConflict(w http.ResponseWriter, r *http.Request, err error, name string, id uint) bool {
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		return false
	}
	var others int64
	lookup := h.DB.GetDB().Model(&configuration.ConfigTemplate{}).Where("name = ? AND id <> ?", name, id).Count(&others)
	if lookup.Error != nil || others == 0 {
		return false
	}
	h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict, "Template with this name already exists", nil)
	return true
}

// ApplyConfigTemplate handles POST /api/v1/devices/{id}/config/apply-template
func (h *Handler) ApplyConfigTemplate(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	var req struct {
		TemplateID uint                   `json:"template_id"`
		Variables  map[string]interface{} `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid JSON request body")
		return
	}

	if err := h.Service.ApplyConfigTemplate(uint(id), req.TemplateID, req.Variables); err != nil {
		if errors.Is(err, configuration.ErrTemplateNotFound) {
			h.responseWriter().WriteNotFoundError(w, r, "Template")
			return
		}
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			h.responseWriter().WriteNotFoundError(w, r, "Device")
			return
		}
		var refused *configuration.ServerSettingError
		if errors.As(err, &refused) {
			h.responseWriter().WriteError(w, r, http.StatusUnprocessableEntity, apiresp.ErrCodeValidationFailed, refused.Error(), nil)
			return
		}
		h.logger.WithFields(map[string]any{
			"device_id":   id,
			"template_id": req.TemplateID,
			"error":       err.Error(),
		}).Error("Failed to apply config template")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	response := map[string]interface{}{
		"status":      "success",
		"device_id":   id,
		"template_id": req.TemplateID,
		"message":     "Template applied to device",
	}

	h.responseWriter().WriteSuccess(w, r, response)
}

// GetConfigHistory handles GET /api/v1/devices/{id}/config/history
func (h *Handler) GetConfigHistory(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Get limit from query params (default to 50)
	limit := 50
	if l := r.URL.Query().Get("limit"); l != "" {
		if lim, parseErr := strconv.Atoi(l); parseErr == nil && lim > 0 {
			limit = lim
		}
	}

	// One row more than asked tells what was stored before the oldest row of the answer.
	history, err := h.Service.ConfigSvc.GetConfigHistory(uint(id), limit+1)
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to get config history")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	// The stored rows keep the real values; only the answer is masked.
	h.responseWriter().WriteSuccess(w, r, h.historyEntries(uint(id), history, limit))
}

// UpdateDeviceConfig handles PUT /api/v1/devices/{id}/config
func (h *Handler) UpdateDeviceConfig(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Parse request body
	var configUpdate map[string]interface{}
	if decodeErr := json.NewDecoder(r.Body).Decode(&configUpdate); decodeErr != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid JSON in request body")
		return
	}

	// A client that read the config sends the mask back: a masked secret takes the stored value,
	// and the mask is never stored. A missing stored config is left to the service to report.
	if stored, getErr := h.Service.GetDeviceConfig(uint(id)); getErr == nil {
		old, _ := decodeDocument(string(stored.Config))
		if restoreErr := redact.RestoreTreeInner(configUpdate, old, nil); restoreErr != nil {
			h.responseWriter().WriteValidationError(w, r, restoreErr.Error())
			return
		}
	}

	// Update device configuration
	err = h.Service.UpdateDeviceConfig(uint(id), configUpdate)
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to update device config")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	// Return updated config
	config, err := h.Service.GetDeviceConfig(uint(id))
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	h.responseWriter().WriteSuccess(w, r, maskDeviceConfig(config))
}

// UpdateDeviceAuth handles PUT /api/v1/devices/{id}/config/auth
func (h *Handler) UpdateDeviceAuth(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Parse authentication configuration
	var authConfig struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if decodeErr := json.NewDecoder(r.Body).Decode(&authConfig); decodeErr != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid auth configuration JSON")
		return
	}

	// A client that read the device sends the mask back as the password: it keeps the stored one,
	// and the mask is never stored. With none stored there is nothing to keep.
	if authConfig.Password == secretMask {
		device, getErr := h.DB.GetDevice(uint(id))
		if getErr != nil {
			if errors.Is(getErr, gorm.ErrRecordNotFound) {
				h.responseWriter().WriteNotFoundError(w, r, "Device")
			} else {
				h.responseWriter().WriteInternalError(w, r, getErr)
			}
			return
		}
		authConfig.Password = storedAuthPassword(device.Settings)
	}

	// Both client builders need a user and a password, so a user without a password would be
	// stored as enabled auth that is never used. An empty user is how auth is turned off.
	if authConfig.Username != "" && authConfig.Password == "" {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeValidationFailed,
			"A device login needs a password; send an empty username to turn device auth off", nil)
		return
	}

	// Update device authentication
	err = h.Service.UpdateDeviceAuth(uint(id), authConfig.Username, authConfig.Password)
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to update device auth")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	h.responseWriter().WriteSuccess(w, r, map[string]string{"status": "success"})
}

// GetDriftSchedules handles GET /api/v1/config/drift-schedules
func (h *Handler) GetDriftSchedules(w http.ResponseWriter, r *http.Request) {
	schedules, err := h.Service.GetDriftSchedules()
	if err != nil {
		h.logger.WithFields(map[string]any{
			"error": err.Error(),
		}).Error("Failed to get drift schedules")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, schedules)
}

// decodeScheduleBody reads a schedule write body into `into`. An unknown field is refused, so a filter key
// no column has (device_type) fails at write time and not as a failed run later.
func (h *Handler) decodeScheduleBody(w http.ResponseWriter, r *http.Request, into any) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid JSON request body: "+err.Error())
		return false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) { // one JSON value, nothing after it
		h.responseWriter().WriteValidationError(w, r, "Invalid JSON request body: unexpected text after the JSON value")
		return false
	}
	return true
}

// writeScheduleError answers the failure of a schedule write: a refused input is a 400, a missing
// schedule a 404, anything else a 500.
func (h *Handler) writeScheduleError(w http.ResponseWriter, r *http.Request, what string, id uint, err error) {
	switch {
	case errors.Is(err, configuration.ErrInvalidDriftSchedule):
		h.responseWriter().WriteValidationError(w, r, err.Error())
	case errors.Is(err, gorm.ErrRecordNotFound):
		h.responseWriter().WriteNotFoundError(w, r, "Schedule")
	default:
		h.logger.WithFields(map[string]any{"schedule_id": id, "error": err.Error()}).Error(what)
		h.responseWriter().WriteInternalError(w, r, err)
	}
}

// scheduleID reads the {id} of a schedule route, answering 400 when it is not a number.
func (h *Handler) scheduleID(w http.ResponseWriter, r *http.Request) (uint, bool) {
	id, err := strconv.ParseUint(mux.Vars(r)["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid schedule ID", nil)
		return 0, false
	}
	return uint(id), true
}

// CreateDriftSchedule handles POST /api/v1/config/drift-schedules.
func (h *Handler) CreateDriftSchedule(w http.ResponseWriter, r *http.Request) {
	var in configuration.ScheduleInput
	if !h.decodeScheduleBody(w, r, &in) {
		return
	}
	schedule, err := h.Service.CreateDriftSchedule(in)
	if err != nil {
		h.writeScheduleError(w, r, "Failed to create drift schedule", 0, err)
		return
	}
	h.responseWriter().WriteCreated(w, r, schedule)
}

// GetDriftSchedule handles GET /api/v1/config/drift-schedules/{id}
func (h *Handler) GetDriftSchedule(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid schedule ID", nil)
		return
	}

	schedule, err := h.Service.GetDriftSchedule(uint(id))
	if err != nil {
		// The service wraps the GORM error with %w, so match with errors.Is;
		// a bare == comparison would miss it and mask a missing row as a 500.
		if errors.Is(err, gorm.ErrRecordNotFound) {
			h.responseWriter().WriteNotFoundError(w, r, "Schedule")
			return
		}
		h.logger.WithFields(map[string]any{
			"schedule_id": id,
			"error":       err.Error(),
		}).Error("Failed to get drift schedule")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, schedule)
}

// UpdateDriftSchedule handles PUT /api/v1/config/drift-schedules/{id}.
//
// The body carries the `revision` the caller read. A missing one is 400, so no caller can skip the check,
// and a revision other than the stored one is 409 with the current schedule in `error.details`.
func (h *Handler) UpdateDriftSchedule(w http.ResponseWriter, r *http.Request) {
	id, ok := h.scheduleID(w, r)
	if !ok {
		return
	}
	var in struct {
		configuration.ScheduleInput
		Revision *int `json:"revision"`
	}
	if !h.decodeScheduleBody(w, r, &in) {
		return
	}
	if in.Revision == nil {
		h.responseWriter().WriteValidationError(w, r, "revision is required: send the revision you read")
		return
	}
	schedule, err := h.Service.UpdateDriftSchedule(id, *in.Revision, in.ScheduleInput)
	if errors.Is(err, configuration.ErrStaleDriftSchedule) {
		current, getErr := h.Service.GetDriftSchedule(id)
		if getErr != nil {
			h.writeScheduleError(w, r, "Failed to read the drift schedule", id, getErr)
			return
		}
		h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict, err.Error(), current)
		return
	}
	if err != nil {
		h.writeScheduleError(w, r, "Failed to update drift schedule", id, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, schedule)
}

// DeleteDriftSchedule handles DELETE /api/v1/config/drift-schedules/{id}
func (h *Handler) DeleteDriftSchedule(w http.ResponseWriter, r *http.Request) {
	id, ok := h.scheduleID(w, r)
	if !ok {
		return
	}
	if err := h.Service.DeleteDriftSchedule(id); err != nil {
		h.writeScheduleError(w, r, "Failed to delete drift schedule", id, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, map[string]string{"status": "deleted"})
}

// ToggleDriftSchedule handles POST /api/v1/config/drift-schedules/{id}/toggle.
func (h *Handler) ToggleDriftSchedule(w http.ResponseWriter, r *http.Request) {
	id, ok := h.scheduleID(w, r)
	if !ok {
		return
	}
	schedule, err := h.Service.ToggleDriftSchedule(id)
	if err != nil {
		h.writeScheduleError(w, r, "Failed to toggle drift schedule", id, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, schedule)
}

// Run list bounds: the scheduler keeps 100 runs per schedule, so a larger limit asks for nothing more.
const (
	driftRunsDefaultLimit = 20
	driftRunsMaxLimit     = 100
)

// GetDriftScheduleRuns handles GET /api/v1/config/drift-schedules/{id}/runs?limit=N: the newest runs
// first, without their results.
func (h *Handler) GetDriftScheduleRuns(w http.ResponseWriter, r *http.Request) {
	id, ok := h.scheduleID(w, r)
	if !ok {
		return
	}
	limit := driftRunsDefaultLimit
	if r.URL.Query().Has("limit") { // an empty value is a bad limit, not an absent one
		n, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil || n < 1 || n > driftRunsMaxLimit {
			h.responseWriter().WriteValidationError(w, r, fmt.Sprintf("limit must be a whole number from 1 to %d", driftRunsMaxLimit))
			return
		}
		limit = n
	}
	runs, err := h.Service.GetDriftScheduleRuns(id, limit)
	if err != nil {
		h.writeScheduleError(w, r, "Failed to get drift schedule runs", id, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, runs)
}

// SetDriftSchedulerEnabled tells the handler whether this process runs the drift scheduler
// (drift.scheduler_enabled). A handler never told answers false.
func (h *Handler) SetDriftSchedulerEnabled(enabled bool) { h.driftSchedulerEnabled = enabled }

// GetDriftSchedulerStatus handles GET /api/v1/config/drift-scheduler. It reports the configuration of
// the replica that answers, so replicas configured differently answer differently.
func (h *Handler) GetDriftSchedulerStatus(w http.ResponseWriter, r *http.Request) {
	h.responseWriter().WriteSuccess(w, r, map[string]bool{"enabled": h.driftSchedulerEnabled})
}

// GetDriftReports handles GET /api/v1/config/drift-reports
func (h *Handler) GetDriftReports(w http.ResponseWriter, r *http.Request) {
	// Parse query parameters
	reportType := r.URL.Query().Get("type")
	deviceIDStr := r.URL.Query().Get("device_id")
	limitStr := r.URL.Query().Get("limit")

	var deviceID *uint
	if deviceIDStr != "" {
		if id, err := strconv.ParseUint(deviceIDStr, 10, 32); err == nil {
			deviceIDUint := uint(id)
			deviceID = &deviceIDUint
		}
	}

	limit := 50 // Default limit
	if limitStr != "" {
		if parsedLimit, parseErr := strconv.Atoi(limitStr); parseErr == nil && parsedLimit > 0 {
			limit = parsedLimit
		}
	}

	reports, err := h.Service.GetDriftReports(reportType, deviceID, limit)
	if err != nil {
		h.logger.WithFields(map[string]any{
			"report_type": reportType,
			"device_id":   deviceID,
			"error":       err.Error(),
		}).Error("Failed to get drift reports")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, reports)
}

// GenerateDeviceDriftReport handles POST /api/v1/devices/{id}/drift-report
func (h *Handler) GenerateDeviceDriftReport(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	report, err := h.Service.GenerateDeviceDriftReport(uint(id))
	if err != nil {
		if errors.Is(err, configuration.ErrNoDesiredConfig) {
			h.responseWriter().WriteError(w, r, http.StatusNotFound, apiresp.ErrCodeNotFound, err.Error(), nil)
			return
		}
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to generate device drift report")
		h.writeDeviceReadError(w, r, err)
		return
	}

	h.responseWriter().WriteCreated(w, r, report)
}

// GetDriftTrends handles GET /api/v1/config/drift-trends
func (h *Handler) GetDriftTrends(w http.ResponseWriter, r *http.Request) {
	// Parse query parameters
	deviceIDStr := r.URL.Query().Get("device_id")
	resolvedStr := r.URL.Query().Get("resolved")
	limitStr := r.URL.Query().Get("limit")

	var deviceID *uint
	if deviceIDStr != "" {
		if id, err := strconv.ParseUint(deviceIDStr, 10, 32); err == nil {
			deviceIDUint := uint(id)
			deviceID = &deviceIDUint
		}
	}

	var resolved *bool
	if resolvedStr != "" {
		if resolvedBool, err := strconv.ParseBool(resolvedStr); err == nil {
			resolved = &resolvedBool
		}
	}

	limit := 100 // Default limit
	if limitStr != "" {
		if parsedLimit, parseErr := strconv.Atoi(limitStr); parseErr == nil && parsedLimit > 0 {
			limit = parsedLimit
		}
	}

	trends, err := h.Service.GetDriftTrends(deviceID, resolved, limit)
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": deviceID,
			"resolved":  resolved,
			"error":     err.Error(),
		}).Error("Failed to get drift trends")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	h.responseWriter().WriteSuccess(w, r, trends)
}

// MarkTrendResolved handles POST /api/v1/config/drift-trends/{id}/resolve
func (h *Handler) MarkTrendResolved(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid trend ID", nil)
		return
	}

	err = h.Service.MarkTrendResolved(uint(id))
	if err != nil {
		h.logger.WithFields(map[string]any{
			"trend_id": id,
			"error":    err.Error(),
		}).Error("Failed to mark trend as resolved")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	h.responseWriter().WriteSuccess(w, r, map[string]string{"status": "resolved"})
}

// EnhancedBulkDetectConfigDrift handles POST /api/v1/config/bulk-drift-detect-enhanced for the
// named devices, and answers with the comprehensive report.
func (h *Handler) EnhancedBulkDetectConfigDrift(w http.ResponseWriter, r *http.Request) {
	// Admin before any parsing or device contact.
	if !h.requireAdmin(w, r) {
		return
	}
	selection, ok := h.decodeBulkRequest(w, r)
	if !ok {
		return
	}
	h.logger.Info("Starting enhanced bulk drift detection with comprehensive reporting")

	ctx, cancel := bulkReadContext(r)
	defer cancel()
	result, err := h.Service.BulkDetectConfigDrift(ctx, selection.IDs, selection.StopOnError)
	if err != nil {
		h.logger.WithFields(map[string]any{
			"error": err.Error(),
		}).Error("Failed to perform bulk drift detection")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	// The report leaves out the devices that were skipped, so a run that stopped at its time limit
	// answers the basic result, which names every device and why it was not read. No report of the
	// devices that did run is stored then. (A stop_on_error skip is the operator's own choice and
	// still answers the report.)
	if bulkReadTimeLimited(result) {
		h.responseWriter().WriteSuccess(w, r, result)
		return
	}

	// Generate comprehensive report
	report, err := h.Service.EnhanceBulkDriftResult(result, nil)
	if err != nil {
		h.logger.WithFields(map[string]any{
			"error": err.Error(),
		}).Warn("Failed to generate comprehensive report, returning basic result")

		// Fall back to basic result if reporting fails
		h.responseWriter().WriteSuccess(w, r, result)
		return
	}

	h.logger.WithFields(map[string]any{
		"report_id":       report.ID,
		"devices_drifted": result.Drifted,
		"critical_issues": report.Summary.CriticalIssues,
		"recommendations": len(report.Recommendations),
	}).Info("Enhanced bulk drift detection completed")

	h.responseWriter().WriteSuccess(w, r, report)
}

// detectGeneration is the generation probe of a create. It is a variable so that tests send nothing.
var detectGeneration = shelly.DetectGeneration

// validateDeviceSettings ensures device settings are valid JSON or sets defaults. Settings that carry
// no gen get the value fallbackGen returns, and none where that is nil or says it has none: a
// generation nobody gave is never guessed here (ginsys/shelly-manager#811). The func runs only for
// valid JSON with no gen, and its bool says whether the value is to be written, so that a stored
// JSON null can be carried like any other value.
func (h *Handler) validateDeviceSettings(device *database.Device, fallbackGen func() (any, bool)) error {
	// Empty settings are read as an empty document, so they take the same defaults.
	text := device.Settings
	if text == "" {
		text = "{}"
	}

	// Validate that settings is valid JSON
	var settings map[string]interface{}
	if err := json.Unmarshal([]byte(text), &settings); err != nil {
		return fmt.Errorf("settings must be valid JSON: %w", err)
	}
	// The text null is valid JSON and leaves no map to add to.
	if settings == nil {
		return errors.New("settings must be a JSON object")
	}

	// Ensure minimum required fields exist
	if _, exists := settings["model"]; !exists {
		settings["model"] = "Unknown"
	}
	if _, exists := settings["gen"]; !exists && fallbackGen != nil {
		if gen, ok := fallbackGen(); ok {
			settings["gen"] = gen
		}
	}
	if _, exists := settings["auth_enabled"]; !exists {
		settings["auth_enabled"] = false
	}

	// Re-serialize the normalized settings
	normalizedSettings, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("failed to normalize settings: %w", err)
	}
	device.Settings = string(normalizedSettings)

	return nil
}

// probeGeneration asks the device at ip which generation it is, for a create that was given none
// (ginsys/shelly-manager#811). The probe makes two requests and its client's timeout is per request, so
// its own 2 s deadline bounds both together. It does not follow the request's cancellation: a client
// that hangs up must not decide what is stored (ginsys/shelly-manager#820). A device that cannot be asked,
// or reports a generation below 1, stays Gen 1 as every manual add did before; the log says why.
func (h *Handler) probeGeneration(ctx context.Context, ip string) int {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	gen, err := detectGeneration(ctx, ip)
	if err == nil && gen < 1 {
		err = fmt.Errorf("generation %d: %w", gen, shelly.ErrInvalidGeneration)
	}
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_ip": ip,
			"reason":    probeFailureReason(err),
			"error":     err.Error(),
		}).Warn("Device generation not detected at create; storing gen 1")
		return 1
	}
	return gen
}

// probeFailureReason names the cause of a failed probe. An address that parses but does not resolve or
// route fails at the dial, so it reads as no answer.
func probeFailureReason(err error) string {
	var urlErr *url.Error
	switch {
	case errors.Is(err, shelly.ErrInvalidGeneration):
		return "the address answered but is not a Shelly device"
	case errors.As(err, &urlErr) && urlErr.Op == "parse":
		return "the address is not a valid URL host"
	default:
		return "the device did not answer"
	}
}

// storedGen is the gen of the stored settings of a device exactly as stored, whatever its JSON type
// (a stored null included), and false where the settings hold no gen: an update keeps it as it was and
// never reads it as a number.
func storedGen(device *database.Device) (any, bool) {
	var settings map[string]interface{}
	if json.Unmarshal([]byte(device.Settings), &settings) != nil {
		return nil, false
	}
	gen, ok := settings["gen"]
	return gen, ok
}
