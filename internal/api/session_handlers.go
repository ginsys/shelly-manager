package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gorilla/mux"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/provisioning"
	"github.com/ginsys/shelly-manager/internal/provisioning/named"
)

// The session that sets up every new device an agent sees (ginsys/shelly-manager#1121). The work it hands an
// agent is in database.ProvisionerStore.

// wifiMissesToWarn is how many scans in a row must not list the Wi-Fi before the session says so.
const wifiMissesToWarn = 3

type sessionDeviceView struct {
	ID      uint   `json:"id"`
	Network string `json:"network"`
	Model   string `json:"model"`
	MAC     string `json:"mac,omitempty"`
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	// DeviceID is the device of the list that the row is about.
	DeviceID uint `json:"deviceId,omitempty"`
	// TypedRemoved says that something was chosen for the device and dropped before it had it.
	TypedRemoved bool `json:"typedRemoved,omitempty"`
	// Reservation says what became of the address that the session reserves for a new device.
	Reservation string `json:"reservation,omitempty"`
	// DHCPDown says that the DHCP service of the router did not run after the work: a page shows such a row
	// as a warning, without reading the sentence.
	DHCPDown bool `json:"dhcpDown,omitempty"`
}

type sessionView struct {
	ID           uint                `json:"id"`
	TemplateName string              `json:"templateName"`
	WiFiName     string              `json:"wifiName"`
	LoginSet     bool                `json:"loginSet"`
	Asks         bool                `json:"asks"`
	Reserve      bool                `json:"reserve"`
	AgentID      string              `json:"agentId,omitempty"`
	Running      bool                `json:"running"`
	StartedAt    time.Time           `json:"startedAt"`
	EndedAt      *time.Time          `json:"endedAt,omitempty"`
	EndReason    string              `json:"endReason,omitempty"`
	Warnings     []string            `json:"warnings"`
	Devices      []sessionDeviceView `json:"devices"`
}

// sessionTemplate reads what a session takes from the template, or why it cannot use it. With a choice, the
// typed values are laid over the template and checked with it.
func (h *Handler) sessionTemplate(id uint, choice database.SessionChoice) (database.SessionTemplate, error) {
	out := database.SessionTemplate{ID: id}
	service := h.ConfigService.ConfigurationSvc
	template, err := service.GetTemplate(id)
	if errors.Is(err, configuration.ErrTemplateNotFound) {
		out.Refusal = "There is no such template."
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Name, out.Changed = template.Name, template.UpdatedAt
	typed := *template
	if typed.Config, err = withChoice(template.Config, choice); err != nil {
		return out, err
	}
	var config configuration.DeviceConfiguration
	// Only the apply service holds the login hooks, and without them no login setting fits.
	reasons := []string{"It could not be checked against every device."}
	if check := h.applyConfig(); check != nil {
		_, reasons = check.BaseCheck(&typed)
	}
	if loginTyped(choice) && json.Unmarshal(typed.Config, &config) == nil &&
		(config.Auth == nil || config.Auth.Password == nil || *config.Auth.Password == "") {
		reasons = []string{"Type a password for the login."}
	}
	if len(reasons) > 0 {
		out.Refusal = strings.Join(reasons, " ")
		return out, nil
	}
	config = configuration.DeviceConfiguration{}
	if err := json.Unmarshal(typed.Config, &config); err != nil {
		return out, err
	}
	if wifi := config.WiFi; wifi != nil && wifi.SSID != nil && wifi.Password != nil {
		out.WiFi, out.Password = *wifi.SSID, *wifi.Password
	}
	out.Login = config.Auth != nil && config.Auth.Password != nil && *config.Auth.Password != ""
	if out.Login && config.Auth.Username != nil {
		out.LoginUser, out.LoginPassword = *config.Auth.Username, *config.Auth.Password
	}
	// A lost value is none to give to a device. A typed one is laid over the template above. The rest of
	// the template is sent after the join, so a lost one there would stop a device half way. So would a
	// lost login of the base template, which the read after the join tries, whatever the template here.
	_, _, _, baseLoginErr := h.applyConfig().BaseLogin()
	if out.Refusal = seal.Refusal(cmp.Or(seal.Check("Wi-Fi name", out.WiFi), seal.Check("Wi-Fi password", out.Password),
		seal.Check("login user", out.LoginUser), seal.Check("login password", out.LoginPassword),
		seal.CheckJSON("base template", typed.Config), baseLoginErr)); out.Refusal != "" {
		return out, nil
	}
	// The rule of a task for one device, and here the network is never open.
	refusal := taskRefusal(provisioning.TaskNamedDevice, out.WiFi,
		map[string]interface{}{provisioning.TaskDeviceSSID: "-", "password": out.Password})
	// A value that a person typed is not the template's.
	passwordOf, nameOf := " of the template", " of the template"
	if choice.WiFiPassword != "" {
		passwordOf = ""
	}
	if choice.WiFiName != "" {
		nameOf = ""
	}
	switch length := utf8.RuneCountInString(out.Password); {
	case out.WiFi == "" || out.Password == "":
		out.Refusal = "The template has no Wi-Fi name and password."
	case refusal == "":
	case length < 8 || length > 63:
		out.Refusal = "The Wi-Fi password" + passwordOf + " must be 8 to 63 characters long."
	case len(out.WiFi) > 32:
		out.Refusal = "The Wi-Fi network name" + nameOf + " must be 1 to 32 bytes long."
	default:
		out.Refusal = "The template has no Wi-Fi name and password."
	}
	return out, nil
}

// noSessionHere says why no agent could work for a session on this server, or returns "".
func (h *Handler) noSessionHere() string {
	switch {
	case h.AgentAPIKey == "":
		return "This server has no agent key."
	case h.noAdminAuth && h.agentPort == 0:
		return "No agent can reach this server: set server.agent_port."
	case !h.noAdminAuth && h.adminKey.Get() == "":
		return "This server has no admin key."
	}
	return ""
}

// StartProvisioningSession handles POST /api/v1/provisioning/session
func (h *Handler) StartProvisioningSession(w http.ResponseWriter, r *http.Request) {
	h.startSession(w, r, false)
}

// StartAskingProvisioningSession handles POST /api/v1/provisioning/session/ask: a session in which each new
// device waits for a press on set-up. It is a route of its own because a server from before it refuses it, where
// it would drop a field of the other route in silence and set up every device.
func (h *Handler) StartAskingProvisioningSession(w http.ResponseWriter, r *http.Request) {
	h.startSession(w, r, true)
}

func (h *Handler) startSession(w http.ResponseWriter, r *http.Request, ask bool) {
	if !h.requireAdmin(w, r) {
		return
	}
	var req struct {
		TemplateID uint `json:"templateId"`
		// Reserve: each new device gets an address reserved on the router (ginsys/shelly-manager#1131).
		Reserve bool `json:"reserve"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		h.responseWriter().WriteValidationError(w, r, "Invalid JSON request body")
		return
	}
	if refusal := h.noSessionHere(); refusal != "" {
		h.responseWriter().WriteValidationError(w, r, refusal)
		return
	}
	if req.TemplateID == 0 {
		id, err := h.ConfigService.ConfigurationSvc.BaseTemplateID()
		if err != nil {
			h.responseWriter().WriteInternalError(w, r, err)
			return
		}
		if req.TemplateID = id; id == 0 {
			h.responseWriter().WriteValidationError(w, r, "No base template is marked: choose a template.")
			return
		}
	}
	template, err := h.sessionTemplate(req.TemplateID, database.SessionChoice{})
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	if template.Refusal != "" {
		h.responseWriter().WriteValidationError(w, r, template.Refusal)
		return
	}
	if req.Reserve && h.DHCPRouter == nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest,
			"The server has no router to reserve addresses on.", nil)
		return
	}
	if err := h.provisionerStore().StartSession(r.Context(), template, ask, req.Reserve, time.Now()); err != nil {
		h.writeSessionError(w, r, err)
		return
	}
	h.logger.WithFields(map[string]any{"template_id": template.ID, "component": "provisioning_ui"}).
		Info("Provisioning session started")
	h.writeSession(w, r, h.responseWriter().WriteCreated)
}

// GetProvisioningSession handles GET /api/v1/provisioning/session
func (h *Handler) GetProvisioningSession(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	h.writeSession(w, r, h.responseWriter().WriteSuccess)
}

// StopProvisioningSession handles POST /api/v1/provisioning/session/stop
func (h *Handler) StopProvisioningSession(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	if err := h.provisionerStore().StopSession(r.Context(), time.Now()); err != nil {
		h.writeSessionError(w, r, err)
		return
	}
	h.writeSession(w, r, h.responseWriter().WriteSuccess)
}

// SetUpSessionDeviceAgain handles POST /api/v1/provisioning/session/devices/{id}/set-up-again, for a device
// that failed, is not known or is in the list.
func (h *Handler) SetUpSessionDeviceAgain(w http.ResponseWriter, r *http.Request) {
	h.pressSessionDevice(w, r, h.provisionerStore().SetUpSessionDevice)
}

// SetUpSessionDevice handles POST /api/v1/provisioning/session/devices/{id}/set-up, for a device of a session
// that asks: one that waits for a press or was skipped.
func (h *Handler) SetUpSessionDevice(w http.ResponseWriter, r *http.Request) {
	h.pressSessionDevice(w, r, h.provisionerStore().AllowSessionDevice)
}

// SkipSessionDevice handles POST /api/v1/provisioning/session/devices/{id}/skip.
func (h *Handler) SkipSessionDevice(w http.ResponseWriter, r *http.Request) {
	h.pressSessionDevice(w, r, h.provisionerStore().SkipSessionDevice)
}

// pressSessionDevice is a press on one device of the running session.
func (h *Handler) pressSessionDevice(w http.ResponseWriter, r *http.Request,
	press func(context.Context, uint, time.Time) error,
) {
	if !h.requireAdmin(w, r) {
		return
	}
	id, err := strconv.ParseUint(mux.Vars(r)["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid device id")
		return
	}
	if err := press(r.Context(), uint(id), time.Now()); err != nil {
		h.writeSessionError(w, r, err)
		return
	}
	h.writeSession(w, r, h.responseWriter().WriteSuccess)
}

func (h *Handler) writeSessionError(w http.ResponseWriter, r *http.Request, err error) {
	message := ""
	switch {
	case errors.Is(err, database.ErrSessionRunning):
		message = "A session is running already."
	case errors.Is(err, database.ErrNoSession):
		message = "No session is running."
	case errors.Is(err, database.ErrSessionDevice):
		message = "This device cannot be set up again now."
	case errors.Is(err, database.ErrSessionNotAsking):
		message = "This device does not wait for your answer."
	case errors.Is(err, database.ErrSessionOlderServer):
		message = "An older server still runs and would set the device up with the template's values. " +
			"Try again when the update is over."
	case errors.Is(err, database.ErrSessionOlderServerReserve):
		message = "An older server still runs and could let a device go on before its address is reserved. " +
			"Try again when the update is over."
	default:
		h.writeProvisionerError(w, r, err)
		return
	}
	h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict, message, nil)
}

// writeSession answers with the running session or the last one, or with null.
func (h *Handler) writeSession(w http.ResponseWriter, r *http.Request,
	write func(http.ResponseWriter, *http.Request, interface{}),
) {
	session, devices, err := h.provisionerStore().ReadSession(r.Context(), time.Now())
	if err != nil {
		h.writeProvisionerError(w, r, err)
		return
	}
	setUp, err := h.provisionerStore().SetUpDevices(r.Context())
	if err != nil {
		h.writeProvisionerError(w, r, err)
		return
	}
	answer := map[string]interface{}{"session": nil, "devicesSetUp": setUp, "canReserve": h.DHCPRouter != nil}
	if refusal := h.noSessionHere(); refusal != "" {
		answer["cannotStart"] = refusal
	}
	if session == nil || session.Running == nil {
		// Before a start: what is wrong with the agents. A running session carries it in its warnings.
		if warning, _ := h.agentWarning(r.Context(), "", time.Now()); warning != "" {
			answer["agentWarning"] = warning
		}
	}
	if session == nil {
		write(w, r, answer)
		return
	}
	out := sessionView{
		ID: session.ID, TemplateName: session.TemplateName, WiFiName: session.WiFiName, LoginSet: session.LoginSet,
		AgentID: session.AgentID, Running: session.Running != nil, StartedAt: session.StartedAt,
		Asks:    session.AskTemplateID != 0,
		Reserve: session.Reserve,
		EndedAt: session.EndedAt, EndReason: session.EndReason, Warnings: []string{},
		Devices: make([]sessionDeviceView, 0, len(devices)),
	}
	if out.Running {
		out.Warnings = h.sessionWarnings(r.Context(), session, time.Now())
	}
	waits := false
	// What a row says of its address depends on the clock only while the work is under way.
	var reserveNow time.Time
	for _, d := range devices {
		if d.Reserving() {
			if reserveNow, err = h.reservationNow(); err != nil {
				h.writeProvisionerError(w, r, err)
				return
			}
			break
		}
	}
	for _, d := range devices {
		view := sessionDeviceView{
			ID: d.ID, Network: d.Network, Model: d.Model, MAC: d.MAC, State: d.State, Reason: d.Reason,
			DeviceID: d.DeviceID, TypedRemoved: d.ChoiceRemoved(), Reservation: reservationText(d, reserveNow),
			DHCPDown: saysDHCPDown(d.Reserve),
		}
		if d.State == database.SessionAllowed {
			view.State = database.SessionWaiting
		}
		// A device whose setup is not known to have worked is searched for like the others.
		if d.State == database.SessionNotKnown && d.JoinSince > 0 {
			view.State = database.SessionDone
		}
		// The row keeps that it was not known, for Try again after it was not seen.
		if view.State == database.SessionDone || view.State == database.SessionSending {
			view.Reason = ""
		}
		waits = waits || view.State == database.SessionDone
		out.Devices = append(out.Devices, view)
	}
	if warning := h.noSearchByItself(); warning != "" && (out.Running || waits) {
		out.Warnings = append(out.Warnings, warning)
	}
	answer["session"] = out
	write(w, r, answer)
}

// agentWarning says why no agent can work for a session now, or "". holderSilent says that the agent named
// holder is not online. A list of agents that cannot be read warns of nothing.
func (h *Handler) agentWarning(ctx context.Context, holder string, now time.Time) (string, bool) {
	agents, err := h.provisionerStore().ListAgents(ctx)
	if err != nil {
		return "", false
	}
	online, able, holderSilent := false, false, holder != ""
	for i := range agents {
		state := agents[i].State()
		usable := state == database.EnrolmentApproved || (state == database.EnrolmentLegacy && !h.strictEnrolment)
		if !usable || now.Sub(agents[i].LastSeen) > agentOfflineAfter {
			continue
		}
		online = true
		able = able || slices.Contains(agents[i].Capabilities, named.CapabilitySession) &&
			slices.Contains(agents[i].Capabilities, named.CapabilityReportsDevice)
		if agents[i].AgentID == holder {
			holderSilent = false
		}
	}
	switch {
	case !online:
		return "No approved agent is online.", holderSilent
	case !able:
		return "The agent needs an update before it can run a session.", holderSilent
	}
	return "", holderSilent
}

// sessionWarnings says what keeps a running session from getting on.
func (h *Handler) sessionWarnings(ctx context.Context, session *database.ProvisioningSession, now time.Time) []string {
	warnings := []string{}
	warning, holderSilent := h.agentWarning(ctx, session.AgentID, now)
	if warning != "" {
		warnings = append(warnings, warning)
	}
	if holderSilent {
		warnings = append(warnings, "The agent of this session is silent.")
	}
	if session.ScanProblem != "" {
		warnings = append(warnings, "The agent cannot scan: "+session.ScanProblem)
	}
	// The agent reports no name with a space at an end, so its scans say nothing about such a name.
	if session.WiFiMissed >= wifiMissesToWarn && strings.TrimSpace(session.WiFiName) == session.WiFiName {
		warnings = append(warnings, "The agent does not see the Wi-Fi of the template. A hidden network is not seen either.")
	}
	return warnings
}

// pollSessionTemplate reads the template of the running session for a poll, before the store's transaction. A
// server that cannot start a session hands out no work of one either: with no agent key it asks no token of a
// poll, and the work holds a password.
func (h *Handler) pollSessionTemplate(ctx context.Context) (*database.SessionTemplate, error) {
	if h.noSessionHere() != "" {
		return nil, nil
	}
	session, err := h.provisionerStore().RunningSession(ctx)
	if err != nil || session == nil {
		return nil, err
	}
	template, err := h.sessionTemplate(session.Template(), database.SessionChoice{})
	if err != nil {
		return nil, err
	}
	template.Session = session.ID
	return &template, h.pollChoice(ctx, session, &template)
}

// ReportSessionScan handles POST /api/v1/provisioner/agents/{id}/session-scan
func (h *Handler) ReportSessionScan(w http.ResponseWriter, r *http.Request) {
	var report named.ScanReport
	if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid JSON request body")
		return
	}
	skipped, err := h.provisionerStore().ReportScan(r.Context(), h.provisionerActor(r), mux.Vars(r)["id"], report,
		time.Now())
	if errors.Is(err, database.ErrForbidden) {
		h.responseWriter().WriteError(w, r, http.StatusForbidden, apiresp.ErrCodeForbidden,
			"This report needs the agent's own current token.", nil)
		return
	}
	if err != nil {
		h.writeProvisionerError(w, r, err)
		return
	}
	for _, left := range skipped {
		h.logger.WithFields(map[string]any{"component": "api", "error": left.Error()}).
			Warn("A network of a session scan was not kept")
	}
	h.responseWriter().WriteSuccess(w, r, map[string]interface{}{})
}
