package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/sync"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// backupFormatPlugin stands in for the backup plugin, which supports only
// the sqlite format, and records the format each export was asked for.
type backupFormatPlugin struct {
	mockSyncPlugin
	format string
}

func (p *backupFormatPlugin) Info() sync.PluginInfo {
	return sync.PluginInfo{Name: "backup", Version: "1.0.0", SupportedFormats: []string{"sqlite"}}
}

func (p *backupFormatPlugin) Export(_ context.Context, _ *sync.ExportData, cfg sync.ExportConfig) (*sync.ExportResult, error) {
	p.format = cfg.Format
	return &sync.ExportResult{Success: true, RecordCount: 0}, nil
}

// A backup request that names no format uses sqlite, the one format the
// backup plugin supports, instead of failing as an unsupported "sma" format.
func TestCreateBackupWithoutFormatDefaultsToSQLite(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	engine := sync.NewSyncEngine(db, logger)
	engine.SetExportBaseDir(string(filepath.Separator))
	plugin := &backupFormatPlugin{}
	require.NoError(t, engine.RegisterPlugin(plugin))
	exp := NewSyncHandlers(engine, logger)
	exp.SetExportBaseDir(string(filepath.Separator))
	r := mux.NewRouter()
	exp.AddExportRoutes(r.PathPrefix("/api/v1").Subrouter())

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/v1/export/backup", bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)
		return rr
	}

	rr := post(`{}`)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Equal(t, "sqlite", plugin.format)

	// An explicit unsupported format is still refused, and never reaches the plugin.
	plugin.format = ""
	rr = post(`{"format":"sma"}`)
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	require.Empty(t, plugin.format)
}
