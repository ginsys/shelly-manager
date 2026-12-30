package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
)

// The SMA export is gone, but a database can still hold entries that it made. These tests make such
// entries by hand, on a server that has no plugin of that name.

// smaFile makes the file that an SMA export left in the export directory.
func (s oldExportServer) smaFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(s.root, "old.sma")
	require.NoError(t, os.WriteFile(path, []byte("the file on disk"), 0o600))
	return path
}

func TestOldSMAExportIsListedDownloadedAndDeleted(t *testing.T) {
	s := newOldExportServer(t)
	file := s.smaFile(t)
	id := s.recordOf(t, "sma", file, nil)
	require.NoError(t, s.db.GetDB().Create(&database.ExportContent{ExportID: id, Filename: "stored.sma", Content: []byte("the stored copy")}).Error)

	rr := callAPI(t, s.router, http.MethodGet, "/api/v1/export/history?plugin=sma", nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), id)

	rr = callAPI(t, s.router, http.MethodGet, "/api/v1/export/"+id+"/download", nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, "the stored copy", rr.Body.String())
	assert.Equal(t, `attachment; filename="stored.sma"`, rr.Header().Get("Content-Disposition"))
	assert.Equal(t, "application/gzip", rr.Header().Get("Content-Type"))

	rr = callAPI(t, s.router, http.MethodDelete, "/api/v1/export/backup/"+id, nil)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	rr = callAPI(t, s.router, http.MethodGet, "/api/v1/export/history/"+id, nil)
	assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
	content, err := s.engine.GetExportContent(context.Background(), id)
	require.NoError(t, err)
	assert.Nil(t, content)
	assert.FileExists(t, file, "the delete keeps the file of an old export")
}

// An entry from before the database kept the content has only its file.
func TestOldSMAExportWithoutAStoredCopyIsServedFromItsFile(t *testing.T) {
	s := newOldExportServer(t)
	file := s.smaFile(t)
	id := s.recordOf(t, "sma", file, nil)

	rr := callAPI(t, s.router, http.MethodGet, "/api/v1/export/"+id+"/download", nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, "the file on disk", rr.Body.String())
	assert.Equal(t, "application/gzip", rr.Header().Get("Content-Type"))

	rr = callAPI(t, s.router, http.MethodDelete, "/api/v1/export/backup/"+id, nil)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	assert.FileExists(t, file)
}

func TestOldSMAExportIsCleanedUp(t *testing.T) {
	s := newOldExportServer(t)
	file := s.smaFile(t)
	old := s.recordOf(t, "sma", file, nil)
	require.NoError(t, s.db.GetDB().Create(&database.ExportContent{ExportID: old, Filename: "old.sma", Content: []byte("old")}).Error)
	require.NoError(t, s.db.GetDB().Model(&database.ExportHistory{}).Where("export_id = ?", old).
		Update("created_at", time.Now().Add(-40*24*time.Hour)).Error)

	require.NoError(t, s.engine.CleanupExports(context.Background(), ""))

	gone, err := s.engine.GetExportHistory(context.Background(), old)
	require.NoError(t, err)
	assert.Nil(t, gone)
	assert.FileExists(t, file)
}

func TestSMARoutesAreGone(t *testing.T) {
	s := newOldExportServer(t)
	id := s.recordOf(t, "sma", s.smaFile(t), nil)

	rr := callAPI(t, s.router, http.MethodPost, "/api/v1/export/sma", map[string]any{})
	assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
	rr = callAPI(t, s.router, http.MethodGet, "/api/v1/export/sma/"+id+"/download", nil)
	assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
}
