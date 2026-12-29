package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/discovery"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// ginsys/shelly-manager#1125: the login of the base template in a search and a read.

const baseUnreadableSentence = "The base template could not be read, so no device was asked. See the server log."

// markBaseLogin marks a base template named Home with a login and then stores config in it.
func markBaseLogin(t *testing.T, h *Handler, config string) {
	t.Helper()
	templates := h.Service.ConfigSvc.ConfigurationSvc
	template := &configuration.ServiceConfigTemplate{
		Name: "Home", Scope: configuration.ScopeGlobal,
		Config: json.RawMessage(`{"auth":{"enable":true,"user":"admin","pass":"pw"}}`),
	}
	require.NoError(t, templates.CreateTemplate(template))
	_, err := templates.MarkBaseTemplate(template)
	require.NoError(t, err)
	require.NoError(t, h.DB.GetDB().
		Exec("UPDATE config_templates SET config = ? WHERE id = ?", config, template.ID).Error)
}

// searchState is what GET /api/v1/discover answers.
func searchState(t *testing.T, h *Handler) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.GetDeviceSearch(w, httptest.NewRequest(http.MethodGet, "/api/v1/discover", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	return w.Body.String()
}

// The search window takes the name from the state of the search, and only where the template holds a
// login.
func TestGetDeviceSearch_NamesTheBaseTemplateOfTheLogin(t *testing.T) {
	const named = `"base_login_template":"Home"`
	for name, c := range map[string]struct {
		config string
		want   bool
	}{
		"a login":           {`{"auth":{"enable":true,"user":"admin","pass":"marker-1125"}}`, true},
		"no login":          {`{"cloud":{"enable":true}}`, false},
		"cannot be parsed":  {`{"auth":"marker-1125"}`, false},
		"nothing is marked": {"", false},
		"switched off":      {`{"auth":{"enable":false,"user":"admin","pass":"marker-1125"}}`, false},
		"no user":           {`{"auth":{"enable":true,"pass":"marker-1125"}}`, false},
		"an empty user":     {`{"auth":{"enable":true,"user":"","pass":"marker-1125"}}`, false},
		"a masked password": {`{"auth":{"enable":true,"user":"admin","pass":"********"}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := settingsReadHandler(t, "")
			if c.config != "" {
				markBaseLogin(t, h, c.config)
			}
			state := searchState(t, h)
			assert.Equal(t, c.want, strings.Contains(state, named), state)
			assert.Equal(t, c.want, strings.Contains(state, "base_login_template"), state)
			assert.NotContains(t, state, "marker-1125")
		})
	}
}

// Every way in says why nothing started.
func TestBaseLoginUnreadable_IsSaidByEveryWayIn(t *testing.T) {
	h := settingsReadHandler(t, "pw")
	device := addStandIn(t, h, standInGen1(t), standInMAC, "")
	markBaseLogin(t, h, `{"auth":"marker-1125"}`)

	code, answer := importSettings(t, h, device)
	assert.Equal(t, http.StatusInternalServerError, code)
	assert.Equal(t, baseUnreadableSentence, answer.Error.Message)
	assert.Equal(t, "base_template_unreadable", answer.Error.Details)

	for name, w := range map[string]*httptest.ResponseRecorder{
		"search": serve(h.DiscoverHandler, "POST", "/api/v1/discover", "", `{}`),
		"check":  serve(h.CheckDevicesHandler, "POST", "/api/v1/devices/check", "", ""),
	} {
		assert.Equal(t, http.StatusInternalServerError, w.Code, name)
		assert.Contains(t, w.Body.String(), baseUnreadableSentence, name)
		assert.NotContains(t, w.Body.String(), "marker-1125", name)
	}

	bulk := serve(h.BulkImportConfigs, "POST", "/api/v1/config/bulk-import", "",
		fmt.Sprintf(`{"device_ids":[%d]}`, device.ID))
	require.Equal(t, http.StatusOK, bulk.Code, bulk.Body.String())
	assert.Contains(t, bulk.Body.String(), baseUnreadableSentence)
	requireStoredPassword(t, h, device, "")
}

// The password of the base template is in no answer and no log line of a search.
func TestDeviceSearch_TheBasePasswordGoesNowhereElse(t *testing.T) {
	const marker = "marker-password-1125"
	logFile := filepath.Join(t.TempDir(), "server.log")
	logger, err := logging.New(logging.Config{Level: "debug", Format: "json", Output: logFile})
	require.NoError(t, err)
	defer func() { _ = logger.Close() }()
	previous := logging.GetDefault()
	logging.SetDefault(logger)
	defer logging.SetDefault(previous)

	h := settingsReadHandler(t, "")
	address := standIn(t, func(w http.ResponseWriter, r *http.Request) {
		if _, pass, _ := r.BasicAuth(); r.URL.Path != "/shelly" && pass != marker {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprintf(w, `{"type":"SHPLG-S","mac":%q,"auth":true,"fw":"1.14.0"}`, standInMAC)
	})
	h.Service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
		return []discovery.ShellyDevice{{
			ID: "plug", MAC: standInMAC, IP: address, Model: "SHPLG-S",
			Generation: 1, AuthEn: true, Discovered: time.Now(),
		}}, nil
	})
	markBaseLogin(t, h, `{"auth":{"enable":true,"user":"admin","pass":"`+marker+`"}}`)

	started := serve(h.DiscoverHandler, "POST", "/api/v1/discover", "", `{}`)
	require.Equal(t, http.StatusOK, started.Code, started.Body.String())
	h.WaitBackground()
	state := searchState(t, h)
	devices := serve(h.GetDevices, "GET", "/api/v1/devices", "", "")

	for _, answer := range []string{started.Body.String(), state, devices.Body.String()} {
		assert.NotContains(t, answer, marker)
	}
	// The control of the reads: the login was used and saved.
	stored, err := h.DB.GetDevices()
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Contains(t, stored[0].Settings, marker)
	logged, err := os.ReadFile(logFile)
	require.NoError(t, err)
	assert.Contains(t, string(logged), "Saved working credentials to device")
	assert.NotContains(t, string(logged), marker)
}
