package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

// ginsys/shelly-manager#1220: a lost value is never sent, never shown and no password where the
// server says whether one is there.

const (
	lostLogin    = `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"enc:lost","note":"keep"}`
	lostSentence = "login password: This password was lost with the old key. Type it again."
)

// lostDevice stores a device with these settings, at a stand-in that answers who it is and counts
// the requests that carry a login.
func lostDevice(t *testing.T, handler *Handler, settings string) (*database.Device, *atomic.Int32) {
	t.Helper()
	logins := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			logins.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"SHPLG-S","mac":"68C63A123456","auth":true,"fw":"1.14.0"}`))
	}))
	t.Cleanup(server.Close)
	device := &database.Device{IP: strings.TrimPrefix(server.URL, "http://"), MAC: "68C63A123456", Name: "plug", Settings: settings}
	require.NoError(t, handler.DB.AddDevice(device))
	return device, logins
}

func deviceRequest(handle http.HandlerFunc, method string, id uint, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/v1/devices/x", strings.NewReader(body))
	req = mux.SetURLVars(req, map[string]string{"id": fmt.Sprint(id)})
	w := httptest.NewRecorder()
	handle(w, req)
	return w
}

func rawSettings(t *testing.T, handler *Handler, id uint) string {
	t.Helper()
	device, err := handler.DB.GetDevice(id)
	require.NoError(t, err)
	return device.Settings
}

func TestLostLogin_RoutesRefuseWithTheSentence(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	device, logins := lostDevice(t, handler, lostLogin)

	for name, call := range map[string]struct {
		handle       http.HandlerFunc
		method, body string
	}{
		"status":         {handler.GetDeviceStatus, "GET", ""},
		"energy":         {handler.GetDeviceEnergy, "GET", ""},
		"control":        {handler.ControlDevice, "POST", `{"action":"on"}`},
		"current config": {handler.GetCurrentDeviceConfig, "GET", ""},
		"config import":  {handler.ImportDeviceConfig, "POST", ""},
		"login mask":     {handler.UpdateDeviceAuth, "PUT", `{"username":"admin","password":"********"}`},
	} {
		w := deviceRequest(call.handle, call.method, device.ID, call.body)

		assert.Equal(t, http.StatusUnprocessableEntity, w.Code, name+": "+w.Body.String())
		assert.Contains(t, w.Body.String(), lostSentence, name)
		assert.NotContains(t, w.Body.String(), "enc:", name)
	}
	// The device page words a failed read of the settings by this reason.
	w := deviceRequest(handler.ImportDeviceConfig, "POST", device.ID, "")
	assert.Contains(t, w.Body.String(), `"details":"stored_login_refused"`)
	assert.Zero(t, logins.Load())
	assert.Equal(t, lostLogin, rawSettings(t, handler, device.ID))
}

func TestLostSettings_TheImportRefusesWithTheSentence(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	device, logins := lostDevice(t, handler, "enc:lost")

	w := deviceRequest(handler.ImportDeviceConfig, "POST", device.ID, "")

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "settings: This text was lost with the old key. Type it again.")
	assert.Zero(t, logins.Load())
}

func TestLostLogin_TheDeviceAnswerHoldsNoPasswordAndASaveKeepsIt(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	device, _ := lostDevice(t, handler, lostLogin)

	w := deviceRequest(handler.GetDevice, "GET", device.ID, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "enc:")
	var answer struct{ Data database.Device }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
	assert.JSONEq(t, `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"","note":"keep"}`, answer.Data.Settings)

	// The client sends the whole device back with another name.
	answer.Data.Name = "renamed"
	body, err := json.Marshal(answer.Data)
	require.NoError(t, err)
	w = deviceRequest(handler.UpdateDevice, "PUT", device.ID, string(body))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "enc:")
	assert.JSONEq(t, lostLogin, rawSettings(t, handler, device.ID))
}

func TestLostLogin_TheWayOutByTheLoginRoute(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"a new password": {`{"username":"admin","password":"typed-again"}`,
			`{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"typed-again","note":"keep"}`},
		"login off": {`{"username":"","password":""}`, `{"gen":1,"auth_enabled":false,"note":"keep"}`},
	} {
		t.Run(name, func(t *testing.T) {
			handler, cleanup := setupTestHandler(t)
			defer cleanup()
			device, _ := lostDevice(t, handler, lostLogin)

			w := deviceRequest(handler.UpdateDeviceAuth, "PUT", device.ID, c.body)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.JSONEq(t, c.want, rawSettings(t, handler, device.ID))
		})
	}
}

// A lost login of the base template refuses a check of the devices with the sentence.
func TestLostBaseLogin_ACheckIsRefused(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	id := newKeepTemplate(t, handler, `{"auth":{"enable":true,"user":"admin","pass":"enc:lost"}}`)
	require.NoError(t, handler.DB.GetDB().Create(&configuration.BaseTemplateMark{ID: 1, TemplateID: id}).Error)

	w := httptest.NewRecorder()
	handler.CheckDevicesHandler(w, httptest.NewRequest("POST", "/api/v1/devices/check", http.NoBody))

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "base template login password: This password was lost with the old key. Type it again.")
}

func TestLostSettingIsNotApplied(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	device, _ := lostDevice(t, handler, `{"gen":1,"auth_enabled":false}`)
	require.NoError(t, handler.DB.GetDB().Exec("UPDATE devices SET desired_config = ? WHERE id = ?",
		`{"mqtt":{"enable":true,"pass":"enc:lost"}}`, device.ID).Error)

	w := deviceRequest(handler.ApplyDeviceNewConfig, "POST", device.ID, "")

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "mqtt.pass: This password was lost with the old key. Type it again.")

	_, err := handler.Service.ApplyDesiredConfig(t.Context(), device.ID)
	entry := bulkApplyOutcome(bulkApplyEntry{DeviceID: device.ID}, nil, err)
	assert.Equal(t, bulkApplyRefused, entry.Status)
	assert.Equal(t, "mqtt.pass: This password was lost with the old key. Type it again; "+refusedAfterStoreTag, entry.Reason)
}

func templateOf(t *testing.T, w *httptest.ResponseRecorder) TemplateResponse {
	t.Helper()
	var resp struct {
		Data struct {
			Template TemplateResponse `json:"template"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp.Data.Template
}

// A template says of a lost value that nothing is saved. A save that leaves it out keeps the mark;
// a typed value takes its place, and null removes it.
func TestLostTemplateSecret(t *testing.T) {
	const stored = `{"wifi":{"ssid":"home","password":"enc:lost"},"mqtt":{"pass":"enc:lost"},` +
		`"auth":{"user":"admin","pass":"enc:lost"},` +
		`"actions":[{"name":"out_on_url","index":0,"secret_urls":["enc:lost"]}]}`
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	id := newKeepTemplate(t, handler, stored)

	// The body a client read back: no secret in it.
	w := putKeepTemplate(t, handler, id, `{"config":{"wifi":{"ssid":"office"},"auth":{"user":"admin"},`+
		`"actions":[{"name":"out_on_url","index":0}]}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	answer := templateOf(t, w)
	assert.Nil(t, answer.HasWiFiPassword)
	assert.Nil(t, answer.HasMQTTPassword)
	assert.Nil(t, answer.HasAuthPassword)
	assert.Empty(t, answer.StoredSecrets)
	assert.NotContains(t, w.Body.String(), "enc:")
	assert.JSONEq(t, strings.Replace(stored, `"home"`, `"office"`, 1), storedTemplateConfig(t, handler, id))

	w = putKeepTemplate(t, handler, id, `{"config":{"wifi":{"ssid":"office","password":"typed-again"},"mqtt":{"pass":null},`+
		`"actions":[{"name":"out_on_url","index":0,"secret_urls":["http://192.0.2.9/on"]}]}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	got := storedTemplateConfig(t, handler, id)
	assert.Contains(t, got, `"password":"typed-again"`)
	assert.Contains(t, got, `http://192.0.2.9/on`)
	assert.NotContains(t, got, `"mqtt"`)
	assert.Contains(t, got, `"pass":"enc:lost"`, "the login password that nobody typed stays lost")

	w = putKeepTemplate(t, handler, id, `{"config":{"auth":{"user":"admin","pass":""},`+
		`"actions":[{"name":"out_on_url","index":0,"secret_urls":null}]}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, storedTemplateConfig(t, handler, id), "enc:")
}

func TestLostOverride_KeptTypedOverOrRemoved(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	device, _ := lostDevice(t, handler, `{"gen":1,"auth_enabled":false}`)
	require.NoError(t, handler.ConfigService.ConfigurationSvc.SetDeviceOverrides(device.ID, &configuration.DeviceConfiguration{
		MQTT: &configuration.MQTTConfiguration{Password: configuration.StringPtr("enc:lost")},
	}))
	overrides := func() string {
		stored, err := handler.DB.GetDevice(device.ID)
		require.NoError(t, err)
		return stored.Overrides
	}
	for _, step := range []struct{ body, want string }{
		{`{}`, `{"mqtt":{"pass":"enc:lost"}}`},
		{`{"mqtt":{"pass":"typed-again"}}`, `{"mqtt":{"pass":"typed-again"}}`},
		{`{"mqtt":{"pass":"enc:lost"}}`, `{"mqtt":{"pass":"enc:lost"}}`},
		{`{"mqtt":{"pass":null}}`, `{"mqtt":{}}`},
	} {
		w := deviceRequest(handler.SetDeviceNewOverrides, "PUT", device.ID, step.body)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.JSONEq(t, step.want, overrides(), step.body)
	}
}
