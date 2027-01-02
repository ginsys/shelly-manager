package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/metrics"
	"github.com/ginsys/shelly-manager/internal/security/secrets"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// Every made-up secret below holds this word, so one search of the answer and the log finds any of them.
const marker = "zqmarker"

// markedConfig is a configuration with a secret everywhere one can be written, from the settings file,
// variables and secret files.
func markedConfig(t *testing.T) *config.Config {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		return path
	}
	settings := write("settings.yaml", `
database:
  provider: postgresql
  username: zqmarker-db-user
  password: zqmarker-db-password
  options: {sslpassword: zqmarker-option}
router:
  url: https://zqmarker-user:zqmarker-login@router.example.org:8443/zqmarker-path?key=zqmarker-query
  api_key: zqmarker-router-key
notifications:
  email: {smtp_user: zqmarker-mail-user, smtp_password: zqmarker-mail-password}
provisioning: {auth_user: zqmarker-device-user, auth_password: zqmarker-device-password, agent_seed: zqmarker-seed}
security:
  agent_api_key: zqmarker-agent-key
  trusted_proxies: [192.0.2.1, 198.51.100.0/24, zqmarker-proxy]
  cors: {allowed_origins: ["https://shelly.example.org", "https://zqmarker:zqmarker@shelly.example.org"]}
`)
	t.Setenv("SHELLY_DATABASE_DSN", "postgres://192.0.2.20:5433/shelly?application_name=zqmarker-dsn")
	t.Setenv("SHELLY_API_KEY", "zqmarker-api-key")
	t.Setenv("SHELLY_ROUTER_API_SECRET_FILE", write("router-secret", "zqmarker-router-secret\n"))
	t.Setenv("SHELLY_SECURITY_ADMIN_API_KEY_FILE", write("admin-key", "zqmarker-admin-key\n"))
	t.Setenv("SHELLY_SECURITY_METRICS_API_KEY", "zqmarker-metrics-key")

	cfg, err := config.Load(settings)
	require.NoError(t, err)
	require.NoError(t, secrets.ApplyToConfig(cfg))
	return cfg
}

// configurationRoute serves the route on the production router and returns the answer of one request.
func configurationRoute(t *testing.T, h *Handler, logger *logging.Logger, key string) *httptest.ResponseRecorder {
	t.Helper()
	validation := middleware.DefaultValidationConfig()
	router := SetupRoutesWithSecurity(h, logger, middleware.DefaultSecurityConfig(), validation)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/admin/configuration", nil)
	request.Header.Set("User-Agent", "Mozilla/5.0")
	if key != "" {
		request.Header.Set("Authorization", "Bearer "+key)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func configurationRows(t *testing.T, response *httptest.ResponseRecorder) map[string]settingRow {
	t.Helper()
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var body struct {
		Data configurationAnswer `json:"data"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	rows := map[string]settingRow{}
	for _, row := range body.Data.Settings {
		rows[row.Name] = row
	}
	return rows
}

func configurationHandler(t *testing.T) (*Handler, *logging.Logger, string) {
	t.Helper()
	t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", "") // the production router, which checks the key
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	logFile := filepath.Join(t.TempDir(), "server.log")
	logger, err := logging.New(logging.Config{Level: "debug", Format: "text", Output: logFile})
	require.NoError(t, err)
	collector := metrics.NewHandler(metrics.NewService(db.GetDB(), logger, prometheus.NewRegistry()), logger)
	return NewHandlerWithLogger(db, nil, nil, collector, logger), logger, logFile
}

func TestConfiguration_SendsNoSecret(t *testing.T) {
	h, logger, logFile := configurationHandler(t)
	cfg := markedConfig(t)
	h.SetAdminAPIKey(cfg.Security.AdminAPIKey)
	h.SetConfiguration(cfg)

	response := configurationRoute(t, h, logger, cfg.Security.AdminAPIKey)
	rows := configurationRows(t, response)
	assert.NotContains(t, response.Body.String(), marker)
	logged, err := os.ReadFile(logFile)
	require.NoError(t, err)
	assert.NotContains(t, string(logged), marker)

	for name, want := range map[string]settingRow{
		"database.dsn":                  {Value: "host 192.0.2.20, port 5433, database shelly", Origin: config.FromVariable, Variable: "SHELLY_DATABASE_DSN"},
		"database.password":             {Value: "set", Origin: config.FromFile},
		"database.max_open_conns":       {Value: "25", Origin: config.FromDefault}, // 0 written nowhere, the pool of PostgreSQL
		"router.url":                    {Value: "https://router.example.org:8443", Origin: config.FromFile},
		"router.api_secret":             {Value: "set", Origin: config.FromSecretFile, Variable: "SHELLY_ROUTER_API_SECRET_FILE"},
		"router.ca_file":                {Value: "not set", Origin: config.FromDefault},
		"security.admin_api_key":        {Value: "set", Origin: config.FromSecretFile, Variable: "SHELLY_SECURITY_ADMIN_API_KEY_FILE"},
		"security.trusted_proxies":      {Value: "192.0.2.1, 198.51.100.0/24, set, not shown", Origin: config.FromFile},
		"security.cors.allowed_origins": {Value: "https://shelly.example.org, set, not shown", Origin: config.FromFile},
		"discovery.enable_mdns":         {Value: "yes", Origin: config.FromDefault},
		"export.output_directory":       {Value: "./data/exports", Origin: config.FromDefault}, // as the server uses
		"metrics.enabled":               {Value: "yes", Origin: config.FromDefault},
	} {
		got := rows[name]
		assert.Equal(t, want, settingRow{Value: got.Value, Origin: got.Origin, Variable: got.Variable}, name)
	}
	for _, name := range agentOnlySettings {
		assert.NotContains(t, rows, name)
	}
}

func TestConfiguration_NeedsTheAdminKey(t *testing.T) {
	h, logger, _ := configurationHandler(t)
	h.SetAdminAPIKey("made-up-key")
	h.SetConfiguration(&config.Config{})

	for _, key := range []string{"", "another-key"} {
		assert.Equal(t, http.StatusUnauthorized, configurationRoute(t, h, logger, key).Code)
	}
}

func TestConfiguration_NamesWhatChangedSinceTheStart(t *testing.T) {
	h, logger, _ := configurationHandler(t)
	h.SetConfiguration(&config.Config{})
	before := configurationRows(t, configurationRoute(t, h, logger, ""))
	assert.Equal(t, "not set", before["security.admin_api_key"].Value)

	rotate := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"new_key":"made-up-new-key"}`))
	h.RotateAdminKey(httptest.NewRecorder(), rotate)
	// The collector has no key of its own here, so the route's handler takes this request.
	h.MetricsHandler.DisableMetrics(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil))

	after := configurationRows(t, configurationRoute(t, h, logger, "made-up-new-key"))
	assert.Equal(t, "set", after["security.admin_api_key"].Value)
	assert.Equal(t, changedOnPage, after["security.admin_api_key"].Origin)
	assert.Equal(t, "no", after["metrics.enabled"].Value)
	assert.Equal(t, changedRunning, after["metrics.enabled"].Origin)
}

// A value the server replaces is given as its own default, and one another setting overrides is called unused.
func TestConfiguration_ShowsWhatTheServerUses(t *testing.T) {
	load := func(t *testing.T, text string) map[string]settingRow {
		t.Helper()
		path := filepath.Join(t.TempDir(), "settings.yaml")
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
		cfg, err := config.Load(path)
		require.NoError(t, err)
		h := &Handler{}
		h.SetConfiguration(cfg)
		rows := map[string]settingRow{}
		for _, row := range h.configuration.Settings {
			rows[row.Name] = settingRow{Value: row.Value, Origin: row.Origin}
		}
		return rows
	}
	fromFile := func(value string) settingRow { return settingRow{Value: value, Origin: config.FromFile} }
	replaced := func(value string) settingRow { return settingRow{Value: value, Origin: config.FromDefault} }

	for name, c := range map[string]struct {
		settings string
		want     map[string]settingRow
	}{
		"a SQLite file, a zero and an overridden folder": {`
database: {provider: sqlite, path: "data/shelly.db?_key=zqmarker"}
discovery: {timeout: 0}
security: {trusted_proxies: [" 192.0.2.7 ", "fe80::1%zqmarker"]}
export: {output_directory: /srv/other}
sync: {export_base_dir: /srv/exports}
`, map[string]settingRow{
			"database.path":                 fromFile("set, not shown"),
			"discovery.timeout":             replaced("2"),
			"security.trusted_proxies":      fromFile("192.0.2.7, fe80::1"),
			"security.cors.allowed_origins": replaced("not set"),
			"export.output_directory":       fromFile("not used: sync.export_base_dir is set"),
		}},
		"a log word that the logger does not know": {`
logging: {level: verbose}
`, map[string]settingRow{
			"logging.level": fromFile("info"),
		}},
		"an empty path": {`
database: {path: ""}
`, map[string]settingRow{
			"database.path": replaced("data/shelly.db"),
		}},
		"a connection text in the path": {`
database: {provider: postgresql, path: "postgres://made-up:zqmarker@192.0.2.30/shelly"}
`, map[string]settingRow{
			"database.path": fromFile("host 192.0.2.30, port 5432, database shelly"),
		}},
		"a path beside a connection text": {`
database: {provider: postgresql, path: "postgres://made-up:zqmarker@192.0.2.30/shelly", dsn: "postgres://192.0.2.31/shelly"}
`, map[string]settingRow{
			"database.path": fromFile("not used: database.dsn is set"),
		}},
	} {
		t.Run(name, func(t *testing.T) {
			rows := load(t, c.settings)
			for setting, want := range c.want {
				assert.Equal(t, want, rows[setting], setting)
			}
		})
	}
}

// A new setting goes into one list, so that nobody sends a new secret by mistake.
func TestConfiguration_EverySettingIsInOneList(t *testing.T) {
	listed := slices.Clone(agentOnlySettings)
	for _, g := range settingGroups {
		listed = append(append(listed, g.shown...), g.setOnly...)
	}
	assert.ElementsMatch(t, config.Keys(), listed,
		"put each setting of config.Config into shown, setOnly or agentOnlySettings in configuration_handlers.go")
	// Nothing imports from a directory any more, so the page has no row for one.
	assert.NotContains(t, listed, "sync.import_base_dir")
}
