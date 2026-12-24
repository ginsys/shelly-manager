package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/backup"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/registry"
	"github.com/ginsys/shelly-manager/internal/sync"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// postBackupWithoutFormat asks the real backup plugin, wired as the server wires it, for a
// backup with an empty request. It returns the answer and the export directory.
func postBackupWithoutFormat(t *testing.T,
	manager func(*registry.DatabaseManagerAdapter) backup.DatabaseManagerInterface,
) (*httptest.ResponseRecorder, string) {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)

	engine := sync.NewSyncEngine(db, logger)
	plugin, ok := backup.NewPlugin().(*backup.BackupPlugin)
	require.True(t, ok)
	plugin.SetDatabaseManager(manager(&registry.DatabaseManagerAdapter{Manager: db}))
	require.NoError(t, engine.RegisterPlugin(plugin))
	dir := t.TempDir()
	engine.SetExportBaseDir(dir)
	handlers := NewSyncHandlers(engine, logger)
	handlers.SetExportBaseDir(dir)
	r := mux.NewRouter()
	handlers.AddExportRoutes(r.PathPrefix("/api/v1").Subrouter())

	req := httptest.NewRequest(http.MethodPost, "/api/v1/export/backup", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	return rr, dir
}

func TestBackupWithoutFormatMakesSQLiteFile(t *testing.T) {
	rr, dir := postBackupWithoutFormat(t,
		func(a *registry.DatabaseManagerAdapter) backup.DatabaseManagerInterface { return a })

	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	files, err := filepath.Glob(filepath.Join(dir, "*.sqlite"))
	require.NoError(t, err)
	require.Len(t, files, 1)
}

// postgresManager gives the plugin a PostgreSQL provider, which cannot make backups. It is not
// connected: the plugin refuses before it uses it.
type postgresManager struct {
	*registry.DatabaseManagerAdapter
}

func (postgresManager) GetProvider() provider.DatabaseProvider {
	return provider.NewPostgreSQLProvider(nil)
}

func TestBackupWithoutFormatOnAnotherDatabaseIs501(t *testing.T) {
	rr, _ := postBackupWithoutFormat(t,
		func(a *registry.DatabaseManagerAdapter) backup.DatabaseManagerInterface { return postgresManager{a} })

	require.Equal(t, http.StatusNotImplemented, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "Backup not supported by current database provider")
}
