package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/service"
)

const settingsAdmin = "made-up-admin-key"

// settingsServer is a server on the database of db with the production router.
type settingsServer struct {
	handler *Handler
	router  http.Handler
}

func newSettingsServer(t *testing.T, db provider.DatabaseConfig) settingsServer {
	t.Helper()
	t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", "") // the production router, which checks the key
	logger, err := logging.New(logging.Config{Level: "error", Format: "text", Output: "stderr"})
	require.NoError(t, err)
	manager, err := database.NewManagerWithLogger(db, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	cfg := &config.Config{}
	cfg.Logging.Level = "error"
	cfg.Discovery.Networks = []string{"192.0.2.0/24"}
	cfg.Discovery.Timeout = 5
	h := NewHandlerWithLogger(manager, service.NewServiceWithLogger(manager, cfg, logger), nil, nil, logger)
	h.SetAdminAPIKey(settingsAdmin)
	h.SetConfiguration(cfg)
	return settingsServer{h, SetupRoutesWithSecurity(h, logger, middleware.DefaultSecurityConfig(),
		middleware.DefaultValidationConfig())}
}

func (s settingsServer) call(method, path, key, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("User-Agent", "Mozilla/5.0")
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		request.Header.Set("Authorization", "Bearer "+key)
	}
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	return response
}

func (s settingsServer) set(name, value string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"value": value})
	return s.call(http.MethodPut, "/api/v1/admin/settings/"+name, settingsAdmin, string(body))
}

// settings are the values and origins that the answer gives, by name.
func settings(t *testing.T, response *httptest.ResponseRecorder) (map[string]string, bool) {
	t.Helper()
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var body struct {
		Data pageSettingsAnswer `json:"data"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	found := map[string]string{}
	for _, setting := range body.Data.Settings {
		found[setting.Name] = setting.Value + " (" + string(setting.Origin) + ")"
	}
	return found, body.Data.SeveralServers
}

func TestPageSettings_Routes(t *testing.T) {
	s := newSettingsServer(t, sqliteKeyConfig(t))
	found, several := settings(t, s.call(http.MethodGet, "/api/v1/admin/settings", settingsAdmin, ""))
	assert.False(t, several, "SQLite takes one server")
	assert.Equal(t, map[string]string{
		"discovery.networks": "192.0.2.0/24 (default)", "discovery.timeout": "5 (default)",
		"logging.level": "error (default)",
	}, found)

	found, _ = settings(t, s.set("discovery.networks", "198.51.100.0/24"))
	assert.Equal(t, "198.51.100.0/24 (set_on_page)", found["discovery.networks"])
	rows := configurationRows(t, s.call(http.MethodGet, "/api/v1/admin/configuration", settingsAdmin, ""))
	assert.Equal(t, settingRow{Name: "discovery.networks", Group: rows["discovery.networks"].Group,
		Value: "198.51.100.0/24", Origin: service.SetOnPage}, rows["discovery.networks"])

	s.handler.Service.Config.SetOrigin("discovery.timeout", config.Origin{Kind: config.FromFile})
	for _, c := range []struct {
		method, name, key, body string
		status                  int
		says                    string
	}{
		{http.MethodPut, "discovery.networks", "", `{"value":"203.0.113.0/24"}`, http.StatusUnauthorized, "UNAUTHORIZED"},
		{http.MethodDelete, "discovery.networks", "", "", http.StatusUnauthorized, "UNAUTHORIZED"},
		{http.MethodPut, "security.admin_api_key", settingsAdmin, `{"value":"x"}`, http.StatusNotFound, "cannot be changed"},
		{http.MethodPut, "discovery.timeout", settingsAdmin, `{"value":"9"}`, http.StatusConflict, "fixes discovery.timeout"},
		{http.MethodDelete, "discovery.timeout", settingsAdmin, "", http.StatusConflict, "fixes discovery.timeout"},
		{http.MethodPut, "discovery.networks", settingsAdmin, `{"value":"2001:db8::/64"}`, http.StatusBadRequest, "IPv4 only"},
		{http.MethodPut, "discovery.networks", settingsAdmin, `{}`, http.StatusBadRequest, "Invalid JSON"},
		{http.MethodPut, "discovery.networks", settingsAdmin, `{"value":"203.0.113.0/24","more":1}`, http.StatusBadRequest, "Invalid"},
	} {
		response := s.call(c.method, "/api/v1/admin/settings/"+c.name, c.key, c.body)
		assert.Equal(t, c.status, response.Code, "%s %s %s", c.method, c.name, c.body)
		assert.Contains(t, response.Body.String(), c.says, "%s %s %s", c.method, c.name, c.body)
	}

	// A second value after the first is refused too, also in a body that no middleware reads as JSON.
	two := httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings/discovery.networks",
		strings.NewReader(`{"value":"203.0.113.0/24"} {"value":"192.0.2.0/24"}`))
	two.Header.Set("User-Agent", "Mozilla/5.0")
	two.Header.Set("Content-Type", "text/plain")
	two.Header.Set("Authorization", "Bearer "+settingsAdmin)
	refused := httptest.NewRecorder()
	s.router.ServeHTTP(refused, two)
	assert.Equal(t, http.StatusBadRequest, refused.Code, refused.Body.String())
	found, _ = settings(t, s.call(http.MethodGet, "/api/v1/admin/settings", settingsAdmin, ""))
	assert.Equal(t, "198.51.100.0/24 (set_on_page)", found["discovery.networks"])

	// A save or a reset whose request has ended writes nothing.
	gone, end := context.WithCancel(context.Background())
	end()
	for method, handle := range map[string]http.HandlerFunc{
		http.MethodPut: s.handler.SetPageSetting, http.MethodDelete: s.handler.ResetPageSetting,
	} {
		late := httptest.NewRequest(method, "/", strings.NewReader(`{"value":"203.0.113.0/24"}`)).WithContext(gone)
		handle(httptest.NewRecorder(), mux.SetURLVars(late, map[string]string{"name": "discovery.networks"}))
		found, _ = settings(t, s.call(http.MethodGet, "/api/v1/admin/settings", settingsAdmin, ""))
		assert.Equal(t, "198.51.100.0/24 (set_on_page)", found["discovery.networks"], method)
	}

	found, _ = settings(t, s.call(http.MethodDelete, "/api/v1/admin/settings/discovery.networks", settingsAdmin, ""))
	assert.Equal(t, "192.0.2.0/24 (default)", found["discovery.networks"])

	// The networks can be in the database: a read that fails is the server's failure, not a wrong request.
	require.NoError(t, s.handler.DB.GetDB().Migrator().DropTable(&database.PageSetting{}))
	answer := s.call(http.MethodPost, "/api/v1/discover", settingsAdmin, `{}`)
	assert.Equal(t, http.StatusInternalServerError, answer.Code, answer.Body.String())
	// A search of a network of its own needs no stored list. IPv6 is refused before anything is sent.
	answer = s.call(http.MethodPost, "/api/v1/discover", settingsAdmin, `{"network":"2001:db8::/64"}`)
	assert.Equal(t, http.StatusBadRequest, answer.Code, answer.Body.String())
}

// All settings is where a person looks up the database settings when the database does not answer.
func TestPageSettings_AllSettingsWithoutTheDatabase(t *testing.T) {
	limit := storedReadLimit
	storedReadLimit = 100 * time.Millisecond
	t.Cleanup(func() { storedReadLimit = limit })
	for _, hangs := range []bool{false, true} {
		s := newSettingsServer(t, sqliteKeyConfig(t))
		settings(t, s.set("discovery.networks", "198.51.100.0/24"))
		read := func() (string, bool) {
			response := s.call(http.MethodGet, "/api/v1/admin/configuration", settingsAdmin, "")
			row := configurationRows(t, response)["discovery.networks"]
			var body struct {
				Data configurationAnswer `json:"data"`
			}
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
			return row.Value + " (" + string(row.Origin) + ")", body.Data.PageValuesUnread
		}
		row, unread := read()
		assert.Equal(t, "198.51.100.0/24 (set_on_page)", row)
		assert.False(t, unread)

		pool, err := s.handler.DB.GetDB().DB()
		require.NoError(t, err)
		if hangs {
			held, err := pool.Conn(context.Background()) // SQLite has one: every other read waits
			require.NoError(t, err)
			defer func() { assert.NoError(t, held.Close()) }()
		} else {
			require.NoError(t, pool.Close()) // every read fails
		}
		row, unread = read()
		assert.Equal(t, "192.0.2.0/24 (default)", row, "the database hangs: %v", hangs)
		assert.True(t, unread)
	}
}

// A change on one server counts on another server of the same database.
func checkPageSettingsOnTwoServers(t *testing.T, db provider.DatabaseConfig, several bool) {
	first, second := newSettingsServer(t, db), newSettingsServer(t, db)
	networks, err := second.handler.Service.Networks() // it has read before the other one saves
	require.NoError(t, err)
	assert.Equal(t, []string{"192.0.2.0/24"}, networks)
	settings(t, first.set("discovery.networks", "198.51.100.0/24"))
	settings(t, first.set("discovery.networks", "203.0.113.0/24")) // saved over the first
	settings(t, first.set("logging.level", "debug"))

	networks, err = second.handler.Service.Networks()
	require.NoError(t, err)
	assert.Equal(t, []string{"203.0.113.0/24"}, networks)
	debugging := func() bool { return second.handler.logger.Enabled(context.Background(), slog.LevelDebug) }
	assert.False(t, debugging())
	second.handler.ApplyLogLevel()
	assert.True(t, debugging(), "the log of the other server")
	found, many := settings(t, second.call(http.MethodGet, "/api/v1/admin/settings", settingsAdmin, ""))
	assert.Equal(t, "debug (set_on_page)", found["logging.level"])
	assert.Equal(t, several, many)
}

func TestPageSettings_TwoServers(t *testing.T) {
	checkPageSettingsOnTwoServers(t, sqliteKeyConfig(t), false)
}

func TestPageSettingsProviders_TwoServers(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) { checkPageSettingsOnTwoServers(t, serverExportConfig(t, name), true) })
	}
}
