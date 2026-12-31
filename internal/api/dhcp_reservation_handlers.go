package api

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/gorilla/mux"
	"gorm.io/gorm"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	dhcprouter "github.com/ginsys/shelly-manager/internal/router"
)

// deviceReservationRouteName is the route that holds the gate itself: it waits for the router, and a put
// back must not wait for that.
const deviceReservationRouteName = "device-reservation"

// reservationValues are the three values of a reservation that a person sees.
type reservationValues struct {
	IP          string `json:"ip"`
	Hostname    string `json:"hostname"`
	Description string `json:"description"`
}

type reservationElsewhere struct {
	Network string `json:"network"`
	IP      string `json:"ip"`
}

// reservationState is what the page of a device shows of its reservation.
type reservationState struct {
	Configured bool `json:"configured"`
	// Blocked says why nothing can be saved, and is empty where something can.
	Blocked          string                 `json:"blocked"`
	Reservation      *reservationValues     `json:"reservation"`
	Proposal         *reservationValues     `json:"proposal"`
	Elsewhere        []reservationElsewhere `json:"elsewhere"`
	HostnameUnusable bool                   `json:"hostname_unusable"`
	DeviceAddress    string                 `json:"device_address"`
	// InEffect is "yes" or "unknown", and Used "yes", "no" or "unknown"; both only with a reservation.
	InEffect   string `json:"in_effect,omitempty"`
	Used       string `json:"used,omitempty"`
	RangeStart string `json:"range_start,omitempty"`
	RangeEnd   string `json:"range_end,omitempty"`
}

// blockedNoMAC says that the device list has no hardware address to reserve for.
const blockedNoMAC = "no_mac"

// GetDeviceReservation handles GET /api/v1/devices/{id}/reservation. It reads the router and writes nothing.
func (h *Handler) GetDeviceReservation(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(mux.Vars(r)["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}
	device, ok := h.reservationDevice(w, r, uint(id))
	if !ok {
		return
	}
	if h.DHCPRouter == nil {
		h.responseWriter().WriteSuccess(w, r, reservationState{Elsewhere: []reservationElsewhere{}})
		return
	}
	if device.MAC == nil {
		h.responseWriter().WriteSuccess(w, r, noMACState(device))
		return
	}

	state, result, err := h.DHCPRouter.DeviceState(r.Context(), device)
	if err != nil {
		h.writeRouterFailure(w, r, result, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, stateAnswer(state))
}

// noMACState is the state of a device that has no hardware address to reserve for.
func noMACState(device dhcprouter.Device) reservationState {
	return reservationState{Configured: true, Blocked: blockedNoMAC, DeviceAddress: addressText(device.Address),
		Elsewhere: []reservationElsewhere{}}
}

// stateAnswer is what the router holds for one device, as the page of the device reads it.
func stateAnswer(state dhcprouter.State) reservationState {
	answer := reservationState{Configured: true, Elsewhere: []reservationElsewhere{}}
	answer.Blocked = string(state.Block)
	answer.HostnameUnusable = state.HostnameUnusable
	answer.DeviceAddress = addressText(state.Address)
	answer.RangeStart, answer.RangeEnd = addressText(state.First), addressText(state.Last)
	if state.Proposal != nil {
		answer.Proposal = valuesOf(*state.Proposal)
	}
	for _, other := range state.Elsewhere {
		answer.Elsewhere = append(answer.Elsewhere, reservationElsewhere{Network: other.Network, IP: addressText(other.IP)})
	}
	if state.Reservation != nil {
		answer.Reservation = valuesOf(*state.Reservation)
		answer.InEffect, answer.Used = "unknown", "unknown"
		if state.InEffect {
			answer.InEffect = "yes"
		}
		if state.Uses != nil {
			answer.Used = "no"
			if *state.Uses {
				answer.Used = "yes"
			}
		}
	}
	return answer
}

// reservationDevice reads what a reservation is made from, holding the gate for that only. It has answered
// the request where ok is false.
func (h *Handler) reservationDevice(w http.ResponseWriter, r *http.Request, id uint) (dhcprouter.Device, bool) {
	leave, entered := h.gate.Enter()
	if !entered {
		h.writeBusyPutBack(w, r)
		return dhcprouter.Device{}, false
	}
	var others []database.Device
	stored, err := h.DB.GetDevice(id)
	if err == nil {
		others, err = h.DB.GetDevices()
	}
	leave()
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		h.responseWriter().WriteError(w, r, http.StatusNotFound, apiresp.ErrCodeDeviceNotFound, "Device not found", nil)
		return dhcprouter.Device{}, false
	case err != nil:
		h.logger.WithFields(map[string]any{"component": "router", "error": err.Error()}).Error("Failed to get the device")
		h.responseWriter().WriteInternalError(w, r, err)
		return dhcprouter.Device{}, false
	}
	return routerDevice(*stored, others), true
}

// routerDevice is what a reservation is made from, for the entry stored of the device list others.
func routerDevice(stored database.Device, others []database.Device) dhcprouter.Device {
	device := dhcprouter.Device{
		Address: deviceIPv4(stored.IP),
		Name:    stored.Name, Description: stored.Description,
		Hostname: stored.Hostname, FirstHostname: stored.FirstHostname,
		Model: stored.Type,
	}
	// The router keeps Ethernet addresses only, of six bytes.
	if mac, err := net.ParseMAC(configuration.ColonMAC(stored.MAC)); err == nil && len(mac) == 6 {
		device.MAC = mac
	}
	for _, other := range others {
		if address := deviceIPv4(other.IP); other.ID != stored.ID && address.IsValid() {
			device.Others = append(device.Others, address)
		}
	}
	return device
}

// deviceIPv4 is the IPv4 address of an entry of the device list, which can carry a port, and the zero Addr
// where the entry is a host name or another kind of address.
func deviceIPv4(entry string) netip.Addr {
	if host, _, err := net.SplitHostPort(entry); err == nil {
		entry = host
	}
	if address, err := netip.ParseAddr(entry); err == nil && address.Unmap().Is4() {
		return address.Unmap()
	}
	return netip.Addr{}
}

func valuesOf(r dhcprouter.Reservation) *reservationValues {
	return &reservationValues{IP: addressText(r.IP), Hostname: r.Hostname, Description: r.Description}
}

// addressText is the address as text, "" where there is none.
func addressText(address netip.Addr) string {
	if !address.IsValid() {
		return ""
	}
	return address.String()
}

// writeRouterFailure answers that the router could not be read. The log gets what went wrong.
func (h *Handler) writeRouterFailure(w http.ResponseWriter, r *http.Request, result dhcprouter.Result, err error) {
	h.logger.WithFields(map[string]any{
		"component": "router",
		"result":    string(result),
		"error":     err.Error(),
	}).Warn("Could not read the router")
	code, message := apiresp.ErrCodeRouterReadFailed, "Could not read the router"
	if result == dhcprouter.NoAnswer {
		code, message = apiresp.ErrCodeRouterNoAnswer, "The router does not answer"
	}
	h.responseWriter().WriteError(w, r, http.StatusBadGateway, code, message, nil)
}
