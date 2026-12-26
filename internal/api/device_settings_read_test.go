package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/service"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

const standInMAC = "68C63A123456"

// standInGen1 is a Gen1 device on 127.0.0.1 that takes the login admin/pw. Like a real one it names
// itself on /shelly without a login.
func standInGen1(t *testing.T) string {
	t.Helper()
	return standIn(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/shelly" {
			if user, pass, _ := r.BasicAuth(); user != "admin" || pass != "pw" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		_, _ = fmt.Fprintf(w, `{"type":"SHPLG-S","mac":%q,"auth":true,"fw":"1.14.0",`+
			`"device":{"type":"SHPLG-S","mac":%q},"name":"Plug"}`, standInMAC, standInMAC)
	})
}

// wrongLoginRefusedEverywhere is a standInGen1 that also refuses a wrong login on /shelly: the one
// case where the import removed a stored login before ginsys/shelly-manager#1033.
func wrongLoginRefusedEverywhere(t *testing.T) string {
	t.Helper()
	return standIn(t, func(w http.ResponseWriter, r *http.Request) {
		user, pass, sent := r.BasicAuth()
		if (sent && (user != "admin" || pass != "pw")) || (!sent && r.URL.Path != "/shelly") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprintf(w, `{"type":"SHPLG-S","mac":%q,"auth":true,"fw":"1.14.0"}`, standInMAC)
	})
}

// standIn serves a stand-in device and returns its address.
func standIn(t *testing.T, serveDevice http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		serveDevice(w, r)
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://")
}

// settingsReadHandler is a handler with a service that can reach a stand-in device. configured says
// whether the installation's configuration holds the login admin/pw, or a wrong one when it is "no".
func settingsReadHandler(t *testing.T, configured string) *Handler {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	cfg := testutil.TestConfig()
	cfg.Provisioning.AuthEnabled = configured != ""
	cfg.Provisioning.AuthUser, cfg.Provisioning.AuthPassword = "admin", configured
	svc := service.NewService(db, cfg)
	svc.SetDiscoverFunc(noDiscovery)
	return NewHandlerWithLogger(db, svc, testNotificationHandler(t, db), nil, logging.GetDefault())
}

// addStandIn stores a Gen1 device at address that asks for a login; password is the stored one, and
// empty for none.
func addStandIn(t *testing.T, h *Handler, address, mac, password string) *database.Device {
	t.Helper()
	user := ""
	if password != "" {
		user = "admin"
	}
	device := testutil.TestDevice()
	device.IP, device.MAC = address, mac
	device.Settings = fmt.Sprintf(`{"model":"SHPLG-S","gen":1,"auth_enabled":true,"auth_user":%q,"auth_pass":%q}`, user, password)
	require.NoError(t, h.DB.AddDevice(device))
	return device
}

// A record that says the device asks for no login sends none, so a refusal is none of the saved one.
func TestImportDeviceConfig_NamesNoSavedLoginThatWasNotSent(t *testing.T) {
	h := settingsReadHandler(t, "")
	device := addStandIn(t, h, standInGen1(t), standInMAC, "pw")
	require.NoError(t, h.DB.GetDB().Model(device).
		Update("settings", `{"gen":1,"auth_enabled":false,"auth_user":"admin","auth_pass":"pw"}`).Error)

	_, answer := importSettings(t, h, device)
	assert.Equal(t, "login_needed", answer.Error.Details)
	requireStoredPassword(t, h, device, "pw")
}

// The refusal of another device names both MAC addresses. A text that is no MAC address is the
// device's own and is not repeated.
func TestImportDeviceConfig_RepeatsNoDeviceWrittenTextAsAMAC(t *testing.T) {
	h := settingsReadHandler(t, "")
	address := standIn(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"type":"SHPLG-S","mac":"device written words","fw":"1.14.0"}`))
	})
	device := addStandIn(t, h, address, standInMAC, "")

	code, answer := importSettings(t, h, device)
	assert.Equal(t, http.StatusConflict, code)
	assert.NotContains(t, strings.ToUpper(answer.Error.Message), "WORDS")
}

type settingsReadAnswer struct {
	Success bool `json:"success"`
	Error   struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Details string `json:"details"`
	} `json:"error"`
}

func importSettings(t *testing.T, h *Handler, device *database.Device) (int, settingsReadAnswer) {
	t.Helper()
	w := serve(h.ImportDeviceConfig, "POST", "/api/v1/devices/1/config/import", idString(device), "")
	var answer settingsReadAnswer
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer), w.Body.String())
	return w.Code, answer
}

func requireStoredPassword(t *testing.T, h *Handler, device *database.Device, want string) {
	t.Helper()
	stored, err := h.DB.GetDevice(device.ID)
	require.NoError(t, err)
	assert.Contains(t, stored.Settings, fmt.Sprintf(`"auth_pass":%q`, want))
}

// ginsys/shelly-manager#1033: a login that the device refuses stays stored, by one device's route and
// by Bulk Import, and both name the reason.
func TestImportDeviceConfig_KeepsARefusedSavedLogin(t *testing.T) {
	devices := map[string]func(*testing.T) string{
		"a device": standInGen1,
		"a device that refuses the wrong login on /shelly too": wrongLoginRefusedEverywhere,
	}
	for name, address := range devices {
		t.Run(name, func(t *testing.T) {
			h := settingsReadHandler(t, "")
			device := addStandIn(t, h, address(t), standInMAC, "wrong")

			code, answer := importSettings(t, h, device)
			assert.Equal(t, http.StatusBadGateway, code)
			assert.Equal(t, "stored_login_refused", answer.Error.Details)
			requireStoredPassword(t, h, device, "wrong")

			w := serve(h.BulkImportConfigs, "POST", "/api/v1/config/bulk-import", "",
				fmt.Sprintf(`{"device_ids":[%d]}`, device.ID))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "the saved login was refused")
			requireStoredPassword(t, h, device, "wrong")
		})
	}
}

func TestImportDeviceConfig_AnswersWithTheReason(t *testing.T) {
	refusesAll := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }
	cases := []struct {
		name, configured, mac, password string
		address                         func(*testing.T) string
		status                          int
		reason                          string
	}{
		{"no login anywhere", "", standInMAC, "", standInGen1, http.StatusBadGateway, "login_needed"},
		{"the configured login is refused", "no", standInMAC, "", standInGen1, http.StatusBadGateway, "login_refused"},
		{"the device is silent", "", standInMAC, "pw", silentDevice, http.StatusGatewayTimeout, "no_answer"},
		{"another device answers", "", "DCAA2E000000", "pw", standInGen1, http.StatusConflict, "read_failed"},
		{"the record has no MAC", "", "", "pw", standInGen1, http.StatusConflict, "read_failed"},
		// ginsys/shelly-manager#1036: no login was sent, so none was refused. Every Shelly serves the
		// identity read without one, so what asks for a login there is not the stored device.
		{"the identity read asks for a login", "", standInMAC, "pw", func(t *testing.T) string { return standIn(t, refusesAll) },
			http.StatusConflict, "read_failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := settingsReadHandler(t, c.configured)
			device := addStandIn(t, h, c.address(t), c.mac, c.password)

			code, answer := importSettings(t, h, device)
			assert.False(t, answer.Success)
			assert.Equal(t, c.status, code, answer.Error.Message)
			assert.Equal(t, c.reason, answer.Error.Details)
		})
	}
}

func TestImportDeviceConfig_SavesTheConfiguredLoginThatWorks(t *testing.T) {
	h := settingsReadHandler(t, "pw")
	device := addStandIn(t, h, standInGen1(t), standInMAC, "")

	code, answer := importSettings(t, h, device)
	assert.Equal(t, http.StatusOK, code, answer.Error.Message)
	requireStoredPassword(t, h, device, "pw")
}
