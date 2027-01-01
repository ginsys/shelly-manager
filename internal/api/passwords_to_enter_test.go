package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/notification"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// toEnter reads the list as a page does.
func toEnter(t *testing.T, handler *Handler) (places []sync.LostPlace, body string) {
	t.Helper()
	w := httptest.NewRecorder()
	handler.GetPasswordsToEnter(w, httptest.NewRequest(http.MethodGet, "/api/v1/passwords-to-enter", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var answer struct {
		Data struct {
			Places []sync.LostPlace `json:"places"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
	return answer.Data.Places, w.Body.String()
}

// ginsys/shelly-manager#1220: a place is on the list until its value is saved where its page saves
// it, and the answer holds no value and no mark.
func TestPasswordsToEnter_APlaceLeavesTheListWhenItsPageSavesIt(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	handler.NotificationHandler = notification.NewHandler(
		notification.NewService(handler.DB.GetDB(), handler.logger, notification.EmailSMTPConfig{}), handler.logger)
	router := SetupRoutesWithSecurity(handler, handler.logger, middleware.DefaultSecurityConfig(),
		middleware.DefaultValidationConfig())
	send := func(method, path, body string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Mozilla/5.0")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Less(t, w.Code, 300, method+" "+path+": "+w.Body.String())
	}

	require.NoError(t, handler.DB.AddDevice(&database.Device{IP: "192.0.2.1", MAC: "AABBCC000001", Name: "Kitchen plug",
		Type: "SHPLG-S", Settings: `{"gen":1,"auth_user":"admin","auth_pass":"login-word"}`,
		Overrides: `{"wifi":{"password":"own-word"}}`}))
	require.NoError(t, handler.DB.GetDB().Create(&configuration.ConfigTemplate{Name: "Plug default", Scope: "global",
		Config: json.RawMessage(`{"wifi":{"password":"wifi-word"}}`)}).Error)
	require.NoError(t, handler.DB.GetDB().Create(&notification.NotificationChannel{Name: "Ops", Type: "webhook",
		Config: json.RawMessage(`{"url":"https://hooks.test/aaa","secret":"sign-word"}`)}).Error)

	empty, _ := toEnter(t, handler)
	assert.Empty(t, empty)

	require.NoError(t, database.RemovePasswords(t.Context(), handler.DB.GetDB()))

	lost, body := toEnter(t, handler)
	var kinds []string
	for _, place := range lost {
		kinds = append(kinds, place.Kind)
	}
	require.Equal(t, []string{"device_login", "device_settings", "template", "channel"}, kinds, body)
	assert.NotContains(t, body, "enc:")
	assert.NotContains(t, body, "********")
	assert.NotContains(t, body, "-word")

	send(http.MethodPut, "/api/v1/devices/1/config/auth", `{"username":"admin","password":"typed-word"}`)
	send(http.MethodPut, "/api/v1/devices/1/overrides/new", `{"wifi":{"password":"typed-word"}}`)
	send(http.MethodPut, "/api/v1/config/templates/new/1",
		`{"name":"Plug default","config":{"wifi":{"password":"typed-word"}}}`)
	send(http.MethodPut, "/api/v1/notifications/channels/1",
		`{"name":"Ops","type":"webhook","enabled":true,"config":{"url":"https://hooks.test/new","secret":"typed-word"}}`)

	after, body := toEnter(t, handler)
	assert.Empty(t, after, body)
	assert.Contains(t, body, `"places":[]`)
}

// The answer says when passwords are stored readable: while the database has no key row.
func TestPasswordsToEnter_SaysThatPasswordsAreStoredReadable(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()

	_, body := toEnter(t, handler)
	assert.Contains(t, body, `"stored_readable":true`)

	require.NoError(t, handler.DB.GetDB().Create(&database.EncryptionKey{ID: 1, KeyID: "0a1b2c3d", Word: "made-up"}).Error)

	_, body = toEnter(t, handler)
	assert.Contains(t, body, `"stored_readable":false`)
}

// A read that fails is an error, never a list with nothing in it.
func TestPasswordsToEnter_AFailedReadIsNotAnEmptyList(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	require.NoError(t, handler.DB.GetDB().Exec("DROP TABLE config_templates").Error)

	w := httptest.NewRecorder()
	handler.GetPasswordsToEnter(w, httptest.NewRequest(http.MethodGet, "/api/v1/passwords-to-enter", nil))

	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "places")
}
