package api

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	dhcprouter "github.com/ginsys/shelly-manager/internal/router"
)

// A session can reserve an address on the router for each new device (ginsys/shelly-manager#1131): after the
// agent said which device it has, and before it writes the Wi-Fi to it.

const (
	// The agent tries its report three times, 4 s each, with 2 and 4 s between: an answer is held this long.
	reserveHold = 3 * time.Second
	// reserveGoOnAfter is how long after the work began the agent is told to go on without its end. Where it
	// loses no try, its second answer falls 8 s after; where it loses the first, its third falls 10 s after.
	reserveGoOnAfter = 9 * time.Second
	reservePoll      = 250 * time.Millisecond
	// reserveWriteFor is how long after its claim a job still saves and waits for another apply of this
	// server. What can follow takes at most 92 s, and the claim counts for database.ReserveClaimLimit.
	reserveWriteFor = 3 * time.Minute
)

// reservations is how one server reserves addresses for the new devices of a session.
type reservations struct {
	// one is held from the first read of the router to the end of the save: one device can have two rows,
	// and both would read that it has no reservation.
	one sync.Mutex
	// now is the database's clock and pause waits; nil but in tests, as writeFor is zero.
	now      func() (time.Time, error)
	pause    func(time.Duration)
	writeFor time.Duration
}

func (h *Handler) reservationNow() (time.Time, error) {
	if h.reserving.now != nil {
		return h.reserving.now()
	}
	return database.ReservationTime(h.DB.GetDB())
}

// awaitReservation reserves an address for the device of the task, where its session does that, and says
// whether the agent is to go on. It waits a short time for the work: the agent reports again.
func (h *Handler) awaitReservation(ctx context.Context, taskID string) bool {
	store := h.provisionerStore()
	row, err := store.ReservationRow(ctx, taskID)
	if err != nil {
		return h.reservationUnread(err)
	}
	if row == nil {
		return true
	}
	if row.Reserve == "" && !h.startReservation(ctx, *row) {
		return false
	}
	start, err := h.reservationNow()
	if err != nil {
		return h.reservationUnread(err)
	}
	pause := time.Sleep
	if h.reserving.pause != nil {
		pause = h.reserving.pause
	}
	for ctx.Err() == nil {
		now, err := h.reservationNow()
		if err != nil {
			return h.reservationUnread(err)
		}
		read, err := store.ReadReservation(ctx, row.ID)
		if err != nil {
			return h.reservationUnread(err)
		}
		if !read.Reserving() {
			return true
		}
		if now.Sub(start) >= reserveHold {
			if now.UnixMilli()-read.ReserveSince < reserveGoOnAfter.Milliseconds() {
				return false
			}
			if err := store.LateReservation(ctx, row.ID, read.ReserveSince); err != nil {
				return h.reservationUnread(err)
			}
			return true
		}
		pause(reservePoll)
	}
	return false
}

// reservationUnread logs why the work could not be followed. The agent reports again.
func (h *Handler) reservationUnread(err error) bool {
	h.logger.WithFields(map[string]any{"component": "router", "error": err.Error()}).
		Warn("Could not follow the reservation of an address")
	return false
}

// startReservation claims the row and reserves for it in the background, inside the gate, so that no upload
// of a backup and no stop runs beside it. A row that another claimed is left to that one. False says that the
// work could not be started.
func (h *Handler) startReservation(ctx context.Context, row database.ProvisioningSessionDevice) bool {
	leave, entered := h.gate.Enter()
	if !entered {
		return false
	}
	ctx = context.WithoutCancel(ctx)
	store := h.provisionerStore()
	writeFor := reserveWriteFor
	if h.reserving.writeFor != 0 {
		writeFor = h.reserving.writeFor
	}
	// Taken before the claim is dated, so that the claim is never the younger of the two.
	until := time.Now().Add(writeFor)
	now, err := h.reservationNow()
	claimed := false
	if err == nil {
		claimed, err = store.ClaimReservation(ctx, row, now.UnixMilli())
	}
	if err != nil {
		leave()
		return h.reservationUnread(err)
	}
	if !claimed {
		leave()
		return true
	}
	h.background.Add(1)
	go func() {
		defer h.background.Done()
		defer leave()
		end := h.reserveAddress(ctx, row, now.UnixMilli(), until)
		h.logger.WithFields(map[string]any{"component": "router", "session_device": row.ID, "reservation": end.State}).
			Info("Reserved an address for a new device")
		if err := store.EndReservation(ctx, row.ID, now.UnixMilli(), end); err != nil {
			h.reservationUnread(err)
		}
	}()
	return true
}

func noReservation(why string) database.Reservation {
	return database.Reservation{State: database.ReserveNone, Why: why}
}

// noReservationOn is no reservation on a router that was read.
func noReservationOn(state dhcprouter.State, why string) database.Reservation {
	end := noReservation(why)
	if state.Block == dhcprouter.KeaStopped {
		end.State = database.ReserveNoneStopped
	}
	return end
}

// reserveAddress saves a reservation for the device of the row, under the claim since and until then at the
// latest, and puts it into effect.
func (h *Handler) reserveAddress(
	ctx context.Context, row database.ProvisioningSessionDevice, since int64, until time.Time,
) database.Reservation {
	if h.DHCPRouter == nil {
		return noReservation("this server has no router")
	}
	address, end := h.saveNewReservation(ctx, row, since, until)
	if end.State != "" {
		return end
	}
	return h.applyNewReservation(ctx, address, until)
}

// routerFailed logs that a call to the router failed. Its error is left out: it can name the router's
// address.
func (h *Handler) routerFailed(message string, result dhcprouter.Result) {
	h.logger.WithFields(map[string]any{"component": "router", "result": string(result)}).Warn(message)
}

var reserveBlocks = map[dhcprouter.Block]string{
	dhcprouter.KeaOff:     "Kea is switched off",
	dhcprouter.KeaOwnFile: "Kea uses its own configuration file",
	dhcprouter.KeaStopped: "Kea does not run",
	dhcprouter.BadRange:   "the address range leaves the network or meets a pool",
}

// saveNewReservation returns the address that it saved, or how the work ended without one.
func (h *Handler) saveNewReservation(
	ctx context.Context, row database.ProvisioningSessionDevice, since int64, until time.Time,
) (string, database.Reservation) {
	h.reserving.one.Lock()
	defer h.reserving.one.Unlock()

	device, err := h.sessionRouterDevice(row)
	if err != nil {
		h.reservationUnread(err)
		return "", noReservation("the device list could not be read")
	}
	refused, tried := "", netip.Addr{}
	// A refused address can have been taken since it was read: then the next one is tried, 3 in all. The
	// router is read after the last refusal too: somebody else can have reserved for this device.
	for saves := 0; ; saves++ {
		state, result, err := h.DHCPRouter.DeviceState(ctx, device)
		switch {
		case err != nil:
			h.routerFailed("Could not read the router", result)
			// The state holds what was read before the error: a Kea that does not run is still said.
			if result == dhcprouter.NoAnswer {
				return "", noReservationOn(state, "the router does not answer")
			}
			return "", noReservationOn(state, "the router could not be read, see Test under Admin")
		case state.Reservation != nil && state.Reservation.IP.IsValid():
			end := database.Reservation{State: database.ReserveExisting, Address: state.Reservation.IP.String()}
			if state.Block == dhcprouter.KeaStopped {
				end.State = database.ReserveExistingStopped
			}
			return "", end
		case state.Reservation != nil:
			return "", noReservationOn(state, "the reservation on the router has no address")
		case state.Block != "":
			return "", noReservationOn(state, reserveBlocks[state.Block])
		case !state.Proposal.IP.IsValid():
			return "", noReservation("the range has no free address")
		}
		if saves == 3 || state.Proposal.IP == tried {
			break
		}
		// The claim can have run out, and another job could have taken the row.
		if !time.Now().Before(until) {
			return "", database.Reservation{State: database.ReserveUnknown}
		}
		// A report of another device under the same network name clears the claim. This read narrows that to
		// the time between here and the save, and does not close it.
		if held, err := h.provisionerStore().ReservationClaimed(ctx, row.ID, since); err != nil || !held {
			if err != nil {
				h.reservationUnread(err)
			}
			return "", noReservation("the claim on the row could not be confirmed")
		}
		tried = state.Proposal.IP
		wanted := dhcprouter.Values{IP: tried, Hostname: state.Proposal.Hostname, Description: state.Proposal.Description}
		text, result, saveErr := h.DHCPRouter.Save(ctx, state, device, wanted)
		switch {
		case text != "":
			refused = text
			continue
		case saveErr == nil:
			return tried.String(), database.Reservation{}
		case result == dhcprouter.KeyRefused:
			return "", noReservation("the router refuses the key")
		case result == dhcprouter.NoRight:
			return "", noReservation("the key may not save a reservation")
		}
		// The save got no answer: it is read back, and never sent a second time.
		after, _, readErr := h.DHCPRouter.DeviceState(ctx, device)
		if readErr == nil && after.Reservation != nil && after.Reservation.Holds(wanted) {
			return tried.String(), database.Reservation{}
		}
		return "", database.Reservation{State: database.ReserveUnknown}
	}
	return "", noReservation("the router refused it: " + refused)
}

// applyNewReservation puts the saved reservation into effect. An apply that runs already may have begun
// before the save, so it is waited for and followed by another.
func (h *Handler) applyNewReservation(ctx context.Context, address string, until time.Time) database.Reservation {
	for {
		outcome, result, err := h.DHCPRouter.Apply(ctx)
		if errors.Is(err, dhcprouter.ErrApplying) && time.Now().Before(until) {
			time.Sleep(reservePoll)
			continue
		}
		if err != nil {
			h.routerFailed("Could not put a reservation into effect", result)
		}
		end := database.Reservation{State: database.ReserveNotInEffect, Address: address}
		switch {
		case outcome.Applied == "yes":
			end.State = database.ReserveDone
		// Without an answer the restart can still be under way, also where Kea does not run now.
		case outcome.Applied == "unknown" && outcome.Service == "stopped":
			end.State = database.ReserveUnknownStopped
		case outcome.Service == "stopped":
			end.State = database.ReserveStopped
		case outcome.Applied == "unknown":
			end.State = database.ReserveEffectUnknown
		}
		return end
	}
}

// sessionRouterDevice is what the reservation of the row is made from: the entry of the device list where
// there is one, else the typed name and the model. A new device gets no host name.
func (h *Handler) sessionRouterDevice(row database.ProvisioningSessionDevice) (dhcprouter.Device, error) {
	listed, err := h.DB.GetDevices()
	if err != nil {
		return dhcprouter.Device{}, err
	}
	choice, err := row.Choice()
	if err != nil {
		return dhcprouter.Device{}, err
	}
	stored := database.Device{MAC: row.MAC, Name: choice.Name, Type: row.Model}
	mac := configuration.ColonMAC(row.MAC)
	if i := slices.IndexFunc(listed, func(entry database.Device) bool {
		return strings.EqualFold(configuration.ColonMAC(entry.MAC), mac)
	}); i >= 0 {
		stored = listed[i]
	}
	return routerDevice(stored, listed), nil
}

// The Wi-Fi of the whole house comes first.
const dhcpDown = "DHCP can be down for the whole network: start Kea on the router (Services, Kea DHCP). "

func reservedAlready(address string) string {
	return "Reserved already: " + address + ". Nothing was changed. Where the device gets another " +
		"address, use Put into effect on its page."
}

// saysDHCPDown is whether the sentence for this end of a reservation begins with dhcpDown.
func saysDHCPDown(state string) bool {
	switch state {
	case database.ReserveStopped, database.ReserveUnknownStopped, database.ReserveExistingStopped,
		database.ReserveNoneStopped:
		return true
	}
	return false
}

func noAddress(why string) string {
	return "No address reserved: " + strings.TrimSuffix(why, ".") + "."
}

// reservationText is what the page says of the address of a row, "" where nothing was reserved.
func reservationText(d database.ProvisioningSessionDevice, now time.Time) string {
	const unknown = "Not known whether an address was reserved: look on the page of the device."
	const putIntoEffect = "use Put into effect on the page of the device, then restart "
	switch d.Reserve {
	case "":
		return ""
	case database.ReserveRunning, database.ReserveLate:
		if d.ReserveStale(now) {
			return unknown
		}
		return "Reserving an address."
	case database.ReserveDone:
		return "Reserved address: " + d.ReserveAddress + "."
	case database.ReserveRestart:
		return "Reserved address: " + d.ReserveAddress +
			", but the router was not ready in time: restart the device to get it."
	case database.ReserveNotInEffect:
		return "Reserved address: " + d.ReserveAddress + ", but it is not in effect: " + putIntoEffect + "it."
	case database.ReserveEffectUnknown:
		return "Reserved address: " + d.ReserveAddress + ". It is not known whether it is in effect: restart the " +
			"device. Where it then gets another address, use Put into effect on its page."
	case database.ReserveUnknownStopped:
		return dhcpDown + "The address " + d.ReserveAddress + " is reserved. It is not known whether it is in " +
			"effect: when Kea runs, restart the device. Where it then gets another address, use Put into effect " +
			"on its page."
	case database.ReserveStopped:
		return dhcpDown + "The address " + d.ReserveAddress + " is reserved but not in effect: when Kea runs again, " +
			putIntoEffect + "the device."
	case database.ReserveExisting:
		return reservedAlready(d.ReserveAddress)
	case database.ReserveExistingStopped:
		return dhcpDown + reservedAlready(d.ReserveAddress)
	case database.ReserveNone:
		return noAddress(d.ReserveWhy)
	case database.ReserveNoneStopped:
		return dhcpDown + noAddress(d.ReserveWhy)
	}
	return unknown
}
