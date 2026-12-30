package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/backup"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/jsonexport"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/opnsense"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/yamlexport"
	"github.com/ginsys/shelly-manager/internal/sync"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// No plugin imports. The two generic import routes say so, and do not fail with a server error.
func TestGenericImportRoutesRefuseClearly(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	engine := sync.NewSyncEngine(db, logger)
	require.NoError(t, engine.RegisterPlugin(jsonexport.NewPlugin()))
	require.NoError(t, engine.RegisterPlugin(yamlexport.NewPlugin()))
	require.NoError(t, engine.RegisterPlugin(opnsense.NewPlugin()))
	require.NoError(t, engine.RegisterPlugin(backup.NewPlugin()))
	router := mux.NewRouter()
	NewImportHandlers(engine, logger).AddImportRoutes(router.PathPrefix("/api/v1").Subrouter())

	opnsenseConfig := map[string]any{"host": "192.0.2.1", "api_key": "k", "api_secret": "s"}
	for _, c := range []struct {
		plugin, format string
		config         map[string]any
		status         int
		says           string
	}{
		{"json", "json", nil, http.StatusNotImplemented, "JSON files cannot be imported"},
		{"yaml", "yaml", nil, http.StatusNotImplemented, "YAML files cannot be imported"},
		{"opnsense", "firewall_aliases", opnsenseConfig, http.StatusNotImplemented, "nothing can be imported from OPNsense"},
		{"backup", "sqlite", nil, http.StatusNotImplemented, "restoring a backup through the import route is not offered; " +
			"use POST /api/v1/import/restore, which stages it with SQLite and replaces the data at once with PostgreSQL or MySQL"},
		{"sma", "sma", nil, http.StatusBadRequest, "plugin not found"},
	} {
		for _, path := range []string{"/api/v1/import", "/api/v1/import/preview"} {
			rr := callAPI(t, router, http.MethodPost, path, map[string]any{
				"plugin_name": c.plugin, "format": c.format, "config": c.config,
				"source": map[string]any{"type": "data", "data": "e30="},
			})
			assert.Equal(t, c.status, rr.Code, "%s %s: %s", c.plugin, path, rr.Body.String())
			var response struct {
				Error struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &response))
			if c.status == http.StatusNotImplemented {
				assert.Equal(t, c.says, response.Error.Message, "%s %s", c.plugin, path)
			} else {
				assert.Contains(t, rr.Body.String(), c.says, "%s %s", c.plugin, path)
			}
		}
	}
}
