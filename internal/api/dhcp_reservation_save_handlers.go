package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/gorilla/mux"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	dhcprouter "github.com/ginsys/shelly-manager/internal/router"
)

// The routes that write to the router hold no gate while they wait for it.
const (
	deviceReservationSaveRouteName = "device-reservation-save"
	dhcpApplyRouteName             = "dhcp-router-apply"
)

// dhcpApplyDeadline is the request deadline of the apply: the router takes up to 60 seconds to restart the
// service, and is read before and after.
const dhcpApplyDeadline = 2 * time.Minute

const noRouter = "The server has no router"

// reservationSave is the body of a save.
type reservationSave struct {
	// Shown is the reservation that the person was shown, null where there was none. It may not be left out.
	Shown  json.RawMessage    `json:"shown"`
	Wanted *reservationValues `json:"wanted"`
}

// shownValues is a reservation as a client says it was read: all three values, each of them as text.
type shownValues struct {
	IP, Hostname, Description *string
}

// reservationSaved says how a save ended.
type reservationSaved struct {
	// Saved is "yes", "no" or "unknown".
	Saved string `json:"saved"`
	// Why is empty where it is saved, else "refused", "key_refused", "no_right" or "failed".
	Why string `json:"why"`
	// RouterText is why the router turned the values down, in its words.
	RouterText string `json:"router_text"`
	// State is what the router holds after it, null where it could not be read again.
	State *reservationState `json:"state"`
}

// SaveDeviceReservation handles PUT /api/v1/devices/{id}/reservation. It reads the router again, writes
// only where that is still what the person was shown, and reads it once more. Nothing is put into effect,
// and nothing is sent a second time.
func (h *Handler) SaveDeviceReservation(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(mux.Vars(r)["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}
	var body reservationSave
	var was *shownValues
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Wanted == nil || json.Unmarshal(body.Shown, &was) != nil ||
		was != nil && (was.IP == nil || was.Hostname == nil || was.Description == nil) {
		h.responseWriter().WriteValidationError(w, r, "Send shown and wanted")
		return
	}
	wanted, ok := parseValues(*body.Wanted)
	if !ok {
		h.responseWriter().WriteValidationError(w, r, "Not an IPv4 address")
		return
	}
	var shown *dhcprouter.Values
	if was != nil {
		// A reservation can be one without an address.
		values, parsed := parseValues(reservationValues{IP: *was.IP, Hostname: *was.Hostname, Description: *was.Description})
		if !parsed && *was.IP != "" {
			h.responseWriter().WriteValidationError(w, r, "Not an IPv4 address")
			return
		}
		shown = &values
	}
	device, ok := h.reservationDevice(w, r, uint(id))
	if !ok {
		return
	}
	if h.DHCPRouter == nil {
		h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict, noRouter, nil)
		return
	}
	if device.MAC == nil {
		h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeReservationChanged,
			"The device has no hardware address", noMACState(device))
		return
	}

	// A person who closes the page leaves no write half done.
	ctx := context.WithoutCancel(r.Context())
	before, result, err := h.DHCPRouter.DeviceState(ctx, device)
	if err != nil {
		h.writeRouterFailure(w, r, result, err)
		return
	}
	switch err := h.DHCPRouter.CheckSave(before, shown, wanted); {
	case errors.Is(err, dhcprouter.ErrAddress):
		h.responseWriter().WriteValidationError(w, r, err.Error())
		return
	case err != nil:
		h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeReservationChanged,
			"Nothing was saved: "+err.Error(), stateAnswer(before))
		return
	}

	refused, result, saveErr := h.DHCPRouter.Save(ctx, before, device, wanted)
	after, _, readErr := h.DHCPRouter.DeviceState(ctx, device)
	answer := reservationSaved{Saved: "unknown", Why: "failed", RouterText: refused}
	if readErr == nil {
		state := stateAnswer(after)
		answer.State = &state
	}
	switch {
	case saveErr == nil && refused == "":
		answer.Saved, answer.Why = "yes", ""
	case errors.Is(saveErr, dhcprouter.ErrNoID):
		answer.Saved, answer.Why = "no", "failed"
	case refused != "":
		answer.Saved, answer.Why = "no", "refused"
	case result == dhcprouter.KeyRefused || result == dhcprouter.NoRight:
		answer.Saved, answer.Why = "no", string(result)
	case readErr == nil && after.Reservation.Holds(wanted):
		// Else it stays unknown: a write that got no answer can still be on its way.
		answer.Saved, answer.Why = "yes", ""
	}
	fields := map[string]any{"component": "router", "device_id": id, "saved": answer.Saved}
	if saveErr != nil {
		fields["error"] = saveErr.Error()
	}
	h.logger.WithFields(fields).Info("Wrote a reservation to the router")
	h.responseWriter().WriteSuccess(w, r, answer)
}

// ApplyDHCPRouter handles POST /api/v1/dhcp/router/apply: it puts what is saved on the router into effect.
func (h *Handler) ApplyDHCPRouter(w http.ResponseWriter, r *http.Request) {
	if h.DHCPRouter == nil {
		h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict, noRouter, nil)
		return
	}
	outcome, result, err := h.DHCPRouter.Apply(r.Context())
	switch {
	case errors.Is(err, dhcprouter.ErrApplying):
		h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict, err.Error(), nil)
		return
	case outcome.Block != "":
		h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeReservationChanged,
			"Nothing was sent: the router's Kea takes no settings", map[string]string{"blocked": string(outcome.Block)})
		return
	case outcome.Applied == "":
		h.writeRouterFailure(w, r, result, err)
		return
	}
	fields := map[string]any{"component": "router", "applied": outcome.Applied, "service": outcome.Service}
	if err != nil {
		fields["error"] = err.Error()
	}
	h.logger.WithFields(fields).Info("Put the router's saved settings into effect")
	h.responseWriter().WriteSuccess(w, r,
		map[string]string{"applied": outcome.Applied, "why": outcome.Why, "service": outcome.Service})
}

// parseValues reads the values of a body; ok is false where the address is no IPv4 address.
func parseValues(v reservationValues) (dhcprouter.Values, bool) {
	ip, err := netip.ParseAddr(v.IP)
	ok := err == nil && ip.Is4()
	if !ok {
		ip = netip.Addr{}
	}
	return dhcprouter.Values{IP: ip, Hostname: v.Hostname, Description: v.Description}, ok
}
