package api

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/service"
)

// A device that got its Wi-Fi in a session is found on the network and sent its template
// (ginsys/shelly-manager#1122). The rows of database.ProvisionerStore say what waits; every server looks,
// and the database gives each row and each search to one of them.

const (
	// joinLimit is how long a device is searched for before it reads as not seen.
	joinLimit = 5 * time.Minute
	// joinSearchPause is between the end of a search and the next one for the same devices.
	joinSearchPause = time.Minute
)

// SettleSessions brings the sessions up to their tasks.
func (h *Handler) SettleSessions() {
	if err := h.provisionerStore().SettleSessions(context.Background(), time.Now()); err != nil {
		h.logJoin(0, err, "Could not read the provisioning sessions")
	}
}

// LookForJoined sends the settings to the waiting devices that the list shows, and searches for the others.
// Where no row waits it reads the database only.
func (h *Handler) LookForJoined() {
	if h.Service == nil || h.applyConfig() == nil || h.DB == nil {
		return
	}
	// The gate is closed while a backup is put back; the next look goes on.
	leave, ok := h.gate.Enter()
	if !ok {
		return
	}
	defer leave()
	ctx, now := context.Background(), time.Now()
	store := h.provisionerStore()
	// A setup that ended since the last read starts to wait here, also with no page open and no agent left.
	h.SettleSessions()
	rows, err := store.JoiningDevices(ctx)
	if err != nil {
		h.logJoin(0, err, "Could not read the devices that wait to be configured")
		return
	}
	var missing []database.ProvisioningSessionDevice
	var claimNow time.Time // the database's clock, read only where a row is being sent to
	for _, row := range rows {
		if row.State == database.SessionSending {
			if claimNow.IsZero() {
				if claimNow, err = database.DatabaseTime(h.DB.GetDB()); err != nil {
					h.logJoin(row.ID, err, "Could not read the time of the database")
					return
				}
			}
			if claimNow.UnixMilli()-row.ClaimedAt < database.SessionClaimLimit.Milliseconds() {
				continue
			}
		}
		// Too old to act on, as after a put back of an old file or a server that was off: "Look again" waits anew.
		if now.UnixMilli()-row.JoinSince >= database.SessionJoinExpiry.Milliseconds() {
			h.giveUpJoined(ctx, row)
			continue
		}
		device, found := h.joinedDevice(row)
		if !found {
			missing = append(missing, row)
			continue
		}
		// The send's own hold, taken before the claim: a put back that waits lets nothing new start.
		sent, ok := h.gate.Enter()
		if !ok {
			return
		}
		claim := rand.Text()
		claimed, err := store.ClaimJoined(ctx, row.ID, row.JoinSince, claim)
		if err != nil {
			h.logJoin(row.ID, err, "Could not claim a device to configure")
		}
		if !claimed {
			sent()
			continue
		}
		h.background.Add(1)
		go func() {
			defer h.background.Done()
			defer sent()
			h.configureJoined(row, claim, device.ID)
		}()
	}
	if len(missing) > 0 {
		h.searchForJoined(ctx, missing, now)
	}
}

// joinedDevice is the device of a waiting row, and whether it is found: the list holds its hardware address,
// with an address, seen since it began to wait, and its settings are filled in: a search stores a new device
// first and its generation right after.
func (h *Handler) joinedDevice(row database.ProvisioningSessionDevice) (database.Device, bool) {
	var device database.Device
	err := database.FirstDeviceByMAC(h.DB.GetDB(), &device, row.MAC)
	return device, err == nil && device.IP != "" && device.Settings != "{}" &&
		device.LastSeen.UnixMilli() >= row.JoinSince
}

// searchForJoined gives up on the rows that waited their time and starts a search for the others, where
// none runs and either a row is newer than the last one or the pause is over.
func (h *Handler) searchForJoined(ctx context.Context, missing []database.ProvisioningSessionDevice, now time.Time) {
	// The search's own hold, taken before the start, which writes. A search that starts keeps it.
	release, ok := h.gate.Enter()
	if !ok {
		return
	}
	handedOver := false
	defer func() {
		if !handedOver {
			release()
		}
	}()
	last, err := h.Service.LastDeviceSearch()
	// The times of a search are on the database's clock, in whole seconds.
	var searchNow time.Time
	if err == nil {
		searchNow, err = database.DatabaseTime(h.DB.GetDB())
	}
	if err != nil {
		h.logJoin(0, err, "Could not read the last search")
		return
	}
	status := last.Status(searchNow)
	if status == database.SearchRunning {
		return // its result is looked at first
	}
	searched := status != database.SearchNever && last.Phase != database.SearchChecking
	// A server that may not search by itself can only wait for the search of a person.
	may := h.Service.Config.Discovery.Automatic
	var newest int64
	for _, row := range missing {
		over := now.UnixMilli()-row.JoinSince >= joinLimit.Milliseconds()
		since := row.JoinSince / 1000 * 1000
		// One search of its own at least, where one can run.
		if over && (!may || searched && last.StartedAt >= since) {
			// Once more: the search may have ended after the list was read.
			if _, found := h.joinedDevice(row); !found {
				h.giveUpJoined(ctx, row)
			}
			continue
		}
		newest = max(newest, since)
	}
	if !may || newest == 0 ||
		searched && last.StartedAt >= newest && searchNow.UnixMilli()-last.EndedAt < joinSearchPause.Milliseconds() {
		return
	}
	search, err := h.Service.StartDeviceSearch("auto", "", "")
	if err != nil {
		h.logJoin(0, err, "The search for new devices did not start")
		// Where none can run, a row does not wait for one past its time.
		for _, row := range missing {
			_, found := h.joinedDevice(row)
			if !found && now.UnixMilli()-row.JoinSince >= joinLimit.Milliseconds() {
				h.giveUpJoined(ctx, row)
			}
		}
		return
	}
	if search == nil {
		return
	}
	handedOver = true
	h.background.Add(1)
	go func() {
		defer h.background.Done()
		defer release()
		search()
	}()
}

func (h *Handler) giveUpJoined(ctx context.Context, row database.ProvisioningSessionDevice) {
	if err := h.provisionerStore().GiveUpJoined(ctx, row.ID, row.JoinSince); err != nil {
		h.logJoin(row.ID, err, "Could not record that a device was not seen")
	}
}

// noSearchByItself says why no search will find a device that joins, or returns "".
func (h *Handler) noSearchByItself() string {
	if h.Service == nil {
		return ""
	}
	switch discovery := h.Service.Config.Discovery; {
	case !discovery.Automatic:
		return "This server does not search by itself (discovery.automatic is false). Search on the Devices page."
	case len(discovery.Networks) == 0 && !discovery.EnableMDNS:
		return "No network is set to search: set discovery.networks."
	}
	return ""
}

// configureJoined sends a claimed row's device its settings and writes how that ended.
func (h *Handler) configureJoined(row database.ProvisioningSessionDevice, claim string, device uint) {
	ctx, store := context.Background(), h.provisionerStore()
	state, reason := h.sendToJoined(ctx, row, claim, device)
	var err error
	if state == "" {
		err = store.ReleaseJoined(ctx, row.ID, claim)
	} else {
		err = store.EndJoined(ctx, row.ID, claim, state, reason, device)
	}
	if err != nil {
		h.logJoin(row.ID, err, "Could not record how the configuration of a new device ended")
	}
}

// sendToJoined assigns the session's template and sends the device its settings. It returns the state the row
// ends in, or "" where the row is to wait again. Configured is only a device that was read back, matched and
// got every setting.
func (h *Handler) sendToJoined(ctx context.Context, row database.ProvisioningSessionDevice, claim string,
	device uint) (state, reason string) {
	store := h.provisionerStore()
	// What cannot be done now is tried again, until the row's time is over.
	later := func(reason string) (string, string) {
		if time.Since(time.UnixMilli(row.JoinSince)) < joinLimit {
			return "", ""
		}
		return database.SessionPartly, reason
	}
	templateID, given, err := store.JoinOrigin(ctx, row)
	if err == nil && templateID == 0 { // database.PutBack clears it
		return database.SessionPartly, "a backup was put back since this setup, so nothing was sent: " +
			"assign a template and send it from the page of the device"
	}
	var choice database.SessionChoice
	if err == nil {
		if row.ChoiceRemoved() {
			return database.SessionPartly, removedChoiceReason
		}
		choice, err = row.Choice()
	}
	if err == nil && choice != (database.SessionChoice{}) {
		// A server whose claim was taken over would write over what the one that has the row wrote.
		if held, renewErr := store.RenewClaim(ctx, row.ID, claim); renewErr != nil || !held {
			return "", ""
		}
		if choice.TemplateID != 0 {
			templateID = choice.TemplateID
		}
		if keepErr := h.keepChosen(ctx, row, claim, device, templateID, choice); keepErr != nil {
			h.logJoin(row.ID, keepErr, "Could not keep what was typed for a new device")
			return later("what you typed could not be kept on the record of the device")
		}
	}
	var template database.SessionTemplate
	if err == nil {
		template, err = h.sessionTemplate(templateID, choice)
	}
	if err != nil {
		h.logJoin(row.ID, err, "Could not read the template for a new device")
		return later("the template of the session could not be read")
	}
	if template.Refusal != "" {
		return database.SessionPartly, template.Refusal
	}
	// The read tries the login on a device that asks for one, as a search does.
	if _, err = h.Service.ImportDeviceConfigWithLogin(device, template.LoginUser, template.LoginPassword); err != nil {
		var read *service.SettingsReadError
		if errors.As(err, &read) {
			return database.SessionPartly, read.Error()
		}
		h.logJoin(row.ID, err, "Could not read the settings of a new device")
		return database.SessionPartly, "the settings of the device could not be read"
	}
	// First, so that the device's own templates win over it. One it has already stays where it is.
	err = h.applyConfig().AddTemplateToDevice(device, templateID, 0)
	if err == nil {
		// Also where the device had it: a server that died may have stored the template and not the settings.
		err = h.applyConfig().RecomputeDesiredConfig(device)
	}
	if err != nil {
		h.logJoin(row.ID, err, "Could not assign the template to a new device")
		return database.SessionPartly, "the template could not be assigned"
	}
	// The read took a part of the claim's time.
	if held, renewErr := store.RenewClaim(ctx, row.ID, claim); renewErr != nil || !held {
		return "", ""
	}
	sendCtx, cancel := context.WithTimeout(ctx, configApplyBudget)
	defer cancel()
	result, err := h.Service.ApplyDesiredConfig(sendCtx, device, configuration.KeepStation())
	if errors.Is(err, configuration.ErrApplyInProgress) {
		return later("the device was busy with another send")
	}
	if err != nil {
		h.logJoin(row.ID, err, "Could not send the settings to a new device")
	}
	entry := bulkApplyOutcome(bulkApplyEntry{DeviceID: device}, result, err)
	// Named whether or not the rest arrived. What the firmware lacks leaves the device partly
	// configured; what its model does not have is only said.
	lacks, model := "", ""
	if entry.NotSent != nil && len(entry.NotSent.Settings) > 0 {
		lacks = "the device does not have these settings: " + strings.Join(entry.NotSent.Settings, ", ")
	}
	if entry.NotSent != nil && len(entry.NotSent.Model) > 0 {
		model = "not on this model: " + strings.Join(entry.NotSent.Model, ", ")
	}
	also := func(why ...string) string {
		return strings.Join(slices.DeleteFunc(append(why, lacks, model), func(s string) bool { return s == "" }), "; ")
	}
	if entry.Status != bulkApplyApplied {
		return database.SessionPartly, also(append([]string{entry.Reason}, entry.Failures...)...)
	}
	// The Wi-Fi password was not sent, and no device reports the one it has.
	desired, _, err := h.applyConfig().GetDesiredConfig(device)
	switch {
	case err != nil:
		h.logJoin(row.ID, err, "Could not read what a new device was to get")
		reason = "the Wi-Fi password could not be checked"
	case template.Changed.After(given):
		reason = "the template changed after the device got its Wi-Fi: send the settings from the page of the device"
	case desired != nil && desired.WiFi != nil && desired.WiFi.Password != nil && *desired.WiFi.Password != "" &&
		*desired.WiFi.Password != template.Password:
		reason = "the device's settings name another Wi-Fi password, which was not sent: send the settings from the page of the device"
	}
	if reason != "" {
		// The send marked the device applied, and the password it has may be another one.
		if err = h.applyConfig().MarkNotApplied(device); err != nil {
			h.logJoin(row.ID, err, "Could not mark a new device as not applied")
		}
		return database.SessionPartly, also(reason)
	}
	if lacks != "" {
		return database.SessionPartly, also()
	}
	return database.SessionConfigured, also()
}

// LookForSessionDeviceAgain handles POST /api/v1/provisioning/session/devices/{id}/look-again, for a device
// that was not seen.
func (h *Handler) LookForSessionDeviceAgain(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	id, err := strconv.ParseUint(mux.Vars(r)["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid device id")
		return
	}
	if err := h.provisionerStore().LookForSessionDevice(r.Context(), uint(id), time.Now()); err != nil {
		h.writeSessionError(w, r, err)
		return
	}
	h.writeSession(w, r, h.responseWriter().WriteSuccess)
}

// logJoin warns of what went wrong for a row.
func (h *Handler) logJoin(row uint, err error, message string) {
	h.logger.WithFields(map[string]any{"session_device": row, "error": err.Error(), "component": "provisioning_ui"}).
		Warn(message)
}
