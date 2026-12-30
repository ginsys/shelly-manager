package api

import (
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

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

// Another name, template, Wi-Fi or login for one device of a session that asks (ginsys/shelly-manager#1124).
// The values are kept in the row of the session until the device that joined has them as its own settings.
// They hold passwords: no answer, log or error text names them.

// maxDeviceName is what the name column holds.
const maxDeviceName = 255

const removedChoiceReason = "what you typed for this device was removed, so nothing was sent: " +
	"assign a template and send it from the page of the device"

// loginTyped and wifiTyped say what of the template a choice takes the place of.
func wifiTyped(c database.SessionChoice) bool  { return c.WiFiName != "" || c.WiFiPassword != "" }
func loginTyped(c database.SessionChoice) bool { return c.LoginUser != "" || c.LoginPassword != "" }

// withChoice lays the typed Wi-Fi and login over the settings of a template. It works on the stored text, so
// that a setting this server does not know stays in it.
func withChoice(config json.RawMessage, c database.SessionChoice) (json.RawMessage, error) {
	if !wifiTyped(c) && !loginTyped(c) {
		return config, nil
	}
	held := map[string]any{}
	if len(config) > 0 {
		// The text of a parse error could quote a password.
		if json.Unmarshal(config, &held) != nil || held == nil {
			return nil, errors.New("the settings of the template cannot be parsed")
		}
	}
	section := func(name string) map[string]any {
		out, ok := held[name].(map[string]any)
		if !ok {
			out = map[string]any{}
			held[name] = out
		}
		return out
	}
	set := func(out map[string]any, key, value string) {
		if value != "" {
			out[key] = value
		}
	}
	if wifiTyped(c) {
		wifi := section("wifi")
		set(wifi, "ssid", c.WiFiName)
		set(wifi, "password", c.WiFiPassword)
	}
	if loginTyped(c) {
		auth := section("auth")
		set(auth, "user", c.LoginUser)
		set(auth, "pass", c.LoginPassword)
		// The one login name that every device takes.
		if user, _ := auth["user"].(string); user == "" {
			auth["user"] = "admin"
		}
		if password, _ := auth["pass"].(string); password != "" {
			auth["enable"] = true
		}
	}
	return json.Marshal(held)
}

// SetUpSessionDeviceWith handles POST /api/v1/provisioning/session/devices/{id}/set-up-with. It is a route of
// its own because a server from before it refuses it, where set-up would drop the values in silence.
func (h *Handler) SetUpSessionDeviceWith(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	id, err := strconv.ParseUint(mux.Vars(r)["id"], 10, 32)
	if err != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid device id")
		return
	}
	var choice database.SessionChoice
	body := json.NewDecoder(r.Body)
	// A value under a name that this server does not know would be left out in silence.
	body.DisallowUnknownFields()
	if err = body.Decode(&choice); err != nil && !errors.Is(err, io.EOF) {
		h.responseWriter().WriteValidationError(w, r, "Invalid JSON request body")
		return
	}
	choice.Removed = false
	if strings.TrimSpace(choice.Name) == "" {
		choice.Name = ""
	}
	// PostgreSQL takes no NUL in a text, and the poll of the device would fail for ever.
	typed := []string{choice.Name, choice.WiFiName, choice.WiFiPassword, choice.LoginUser, choice.LoginPassword}
	if slices.ContainsFunc(typed, func(value string) bool { return strings.ContainsRune(value, 0) }) {
		h.responseWriter().WriteValidationError(w, r, "A typed value holds a character that cannot be used.")
		return
	}
	if utf8.RuneCountInString(choice.Name) > maxDeviceName {
		h.responseWriter().WriteValidationError(w, r, "The name is too long.")
		return
	}
	// With the password of the template the device could not join, and only a reset at it would bring it back.
	if choice.WiFiName != "" && choice.WiFiPassword == "" {
		h.responseWriter().WriteValidationError(w, r, "Type the password of this Wi-Fi network.")
		return
	}
	session, _, err := h.provisionerStore().SessionDevice(r.Context(), uint(id))
	if err != nil {
		h.writeSessionError(w, r, err)
		return
	}
	template, err := h.chosenTemplate(session, choice)
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	if template.Refusal != "" {
		h.responseWriter().WriteValidationError(w, r, template.Refusal)
		return
	}
	if err = h.provisionerStore().AllowSessionDeviceWith(r.Context(), uint(id), choice, time.Now()); err != nil {
		h.writeSessionError(w, r, err)
		return
	}
	h.writeSession(w, r, h.responseWriter().WriteSuccess)
}

// chosenTemplate is what a device of the session gets with the choice made for it.
func (h *Handler) chosenTemplate(session *database.ProvisioningSession, c database.SessionChoice) (
	database.SessionTemplate, error,
) {
	id := c.TemplateID
	if id == 0 {
		id = session.Template()
	}
	return h.sessionTemplate(id, c)
}

// pollChoice adds to the template of a poll what the next queued device gets instead of it.
func (h *Handler) pollChoice(ctx context.Context, session *database.ProvisioningSession,
	template *database.SessionTemplate,
) error {
	row, choice, err := h.provisionerStore().NextChoice(ctx, session)
	if err != nil || row.ID == 0 {
		return err
	}
	chosen, err := h.chosenTemplate(session, choice)
	if err != nil {
		return err
	}
	template.Chosen = &database.ChosenDevice{Read: row.Chosen, WiFi: chosen.WiFi, Password: chosen.Password,
		Refusal: chosen.Refusal}
	return nil
}

// keepChosen writes what was typed for a device that joined to its record: the Wi-Fi and the login as its own
// settings, so that a later send of a template leaves them, and the name. It is done before anything that can
// end the row without a send.
func (h *Handler) keepChosen(ctx context.Context, row database.ProvisioningSessionDevice, claim string,
	device, templateID uint, c database.SessionChoice,
) error {
	if wifiTyped(c) || loginTyped(c) {
		var config json.RawMessage
		template, err := h.ConfigService.ConfigurationSvc.GetTemplate(templateID)
		switch {
		case err == nil:
			config = template.Config
		case !errors.Is(err, configuration.ErrTemplateNotFound):
			return err
		}
		merged, err := withChoice(config, c)
		if err != nil {
			return err
		}
		var whole configuration.DeviceConfiguration
		if json.Unmarshal(merged, &whole) != nil {
			return errors.New("the settings for the device cannot be parsed")
		}
		// A network and its password, and a login's name and password, are kept as pairs.
		own := &configuration.DeviceConfiguration{}
		if wifiTyped(c) && whole.WiFi != nil {
			own.WiFi = &configuration.WiFiConfiguration{SSID: whole.WiFi.SSID, Password: whole.WiFi.Password}
		}
		if loginTyped(c) {
			own.Auth = whole.Auth
		}
		if err := h.applyConfig().PatchDeviceOverrides(device, own, nil); err != nil {
			return err
		}
	}
	return h.provisionerStore().NameJoined(ctx, row, claim, device)
}
