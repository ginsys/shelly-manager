package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/backup"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/registry"
	"github.com/ginsys/shelly-manager/internal/sync"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// postBackupWithoutFormat asks the real backup plugin, wired as the server wires it, for a
// backup with an empty request. It returns the answer and the export directory.
func postBackupWithoutFormat(t *testing.T) (*httptest.ResponseRecorder, string) {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)

	engine := sync.NewSyncEngine(db, logger)
	plugin, ok := backup.NewPlugin().(*backup.BackupPlugin)
	require.True(t, ok)
	plugin.SetDatabaseManager(&registry.DatabaseManagerAdapter{Manager: db})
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
	rr, dir := postBackupWithoutFormat(t)

	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	files, err := filepath.Glob(filepath.Join(dir, "*.sqlite"))
	require.NoError(t, err)
	require.Len(t, files, 1)
}
