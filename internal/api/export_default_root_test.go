package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/sync"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// With no export root configured a backup is written to ./data/backups by the backup plugin, so a backup
// recorded in the history is served from there. The file of an old export of another kind is served from
// ./data/exports only.
func TestBackupDownloadWithNoRootIsServedFromTheBackupDirectory(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	exp := NewSyncHandlers(sync.NewSyncEngine(db, logger), logger)
	r := mux.NewRouter()
	exp.AddExportRoutes(r.PathPrefix("/api/v1").Subrouter())

	work := t.TempDir()
	t.Chdir(work)
	for _, dir := range []string{"exports", "backups", "elsewhere"} {
		require.NoError(t, os.MkdirAll(filepath.Join(work, "data", dir), 0o755))
	}
	record := func(id, plugin, dir string) {
		file := filepath.Join(work, "data", dir, id+".txt")
		require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
		require.NoError(t, db.GetDB().Create(&database.ExportHistory{
			ExportID: id, PluginName: plugin, Format: "txt", Success: true, FilePath: file,
		}).Error)
	}
	record("bk", "backup", "backups")
	record("bk-elsewhere", "backup", "elsewhere")
	record("other", "json", "backups")
	record("old", "json", "exports")

	download := func(id string) int {
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, httptest.NewRequest("GET", "/api/v1/export/backup/"+id+"/download", nil))
		return rr.Code
	}
	require.Equal(t, http.StatusOK, download("bk"))
	require.Equal(t, http.StatusOK, download("old"))
	require.Equal(t, http.StatusForbidden, download("bk-elsewhere"))
	require.Equal(t, http.StatusForbidden, download("other"), "only a backup may be served from the backup directory")
}
