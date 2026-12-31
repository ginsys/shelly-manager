package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// The file goes straight to the person: the server keeps no copy of it and writes no history row.
func TestDownloadDevicesFile(t *testing.T) {
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	manager, err := database.NewManagerWithLogger(provider.DatabaseConfig{
		Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "devices-file.db"),
	}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	require.NoError(t, manager.AddDevice(&database.Device{
		IP: "192.0.2.21", MAC: "AABBCC000001", Name: "Kitchen plug", Settings: `{"auth_user":"admin","auth_pass":"made-up-pw"}`,
	}))
	root := t.TempDir()
	engine := sync.NewSyncEngine(manager, logger)
	engine.SetExportBaseDir(root)
	handlers := NewSyncHandlers(engine, logger)
	router := mux.NewRouter()
	handlers.AddExportRoutes(router.PathPrefix("/api/v1").Subrouter())
	const path = "/api/v1/devices-file"

	rr := callAPI(t, router, http.MethodPost, path, map[string]any{"format": "yaml"})

	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, "application/yaml", rr.Header().Get("Content-Type"))
	assert.Equal(t, "no-store", rr.Header().Get("Cache-Control"))
	assert.Regexp(t, `^attachment; filename="devices-\d{8}-\d{6}\.yaml"$`, rr.Header().Get("Content-Disposition"))
	assert.Contains(t, rr.Body.String(), "format: shelly-manager-devices\nversion: 1\n")
	assert.Contains(t, rr.Body.String(), "Kitchen plug")
	assert.NotContains(t, rr.Body.String(), "made-up-pw")

	rr = callAPI(t, router, http.MethodPost, path, map[string]any{"format": "json", "include_passwords": true})

	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, "application/json", rr.Header().Get("Content-Type"))
	assert.Contains(t, rr.Body.String(), `"password": "made-up-pw"`)

	assert.Equal(t, http.StatusBadRequest, callAPI(t, router, http.MethodPost, path, map[string]any{"format": "xml"}).Code)

	// Text after the request object is not a request.
	trailing := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"format":"json"} more`))
	answer := httptest.NewRecorder()
	router.ServeHTTP(answer, trailing)
	assert.Equal(t, http.StatusBadRequest, answer.Code, "text after the request")

	records, contents := int64(0), int64(0)
	require.NoError(t, manager.GetDB().Model(&database.ExportHistory{}).Count(&records).Error)
	require.NoError(t, manager.GetDB().Model(&database.ExportContent{}).Count(&contents).Error)
	assert.Zero(t, records, "history rows")
	assert.Zero(t, contents, "stored contents")
	assert.Empty(t, filesIn(t, root), "files in the export directory")

	// A record that cannot be read is named, so the person can repair it.
	require.NoError(t, manager.GetDB().Table("devices").Where("mac = ?", "AABBCC000001").
		UpdateColumn("overrides", `{"pass":"made-up-pw"`).Error)
	rr = callAPI(t, router, http.MethodPost, path, map[string]any{"format": "yaml"})
	assert.Equal(t, http.StatusInternalServerError, rr.Code)
	assert.Contains(t, rr.Body.String(), "Kitchen plug")
	assert.NotContains(t, rr.Body.String(), "made-up-pw")

	handlers.SetAdminAPIKey("made-up-admin-key")
	assert.Equal(t, http.StatusUnauthorized, callAPI(t, router, http.MethodPost, path, map[string]any{"format": "yaml"}).Code)
}
