package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/sync"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// The GitOps export is gone, but a database can still hold entries that it made. These tests make
// such entries by hand, on a server that has no plugin of that name.

type oldExportServer struct {
	router *mux.Router
	engine *sync.SyncEngine
	db     *database.Manager
	root   string
}

func newOldExportServer(t *testing.T) oldExportServer {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	root := t.TempDir()
	engine := sync.NewSyncEngine(db, logger)
	engine.SetExportBaseDir(root)
	exports := NewSyncHandlers(engine, logger)
	exports.SetExportBaseDir(root)
	router := mux.NewRouter()
	routes := router.PathPrefix("/api/v1").Subrouter()
	exports.AddExportRoutes(routes)
	NewImportHandlers(engine, logger).AddImportRoutes(routes)
	return oldExportServer{router: router, engine: engine, db: db, root: root}
}

func callAPI(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		require.NoError(t, err)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Test)")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// record writes the history row of an old export whose files are at path, and with content the copy
// that the database keeps.
func (s oldExportServer) record(t *testing.T, path string, content []byte) string {
	t.Helper()
	return s.recordOf(t, "gitops", path, content)
}

// recordOf is record for an export of the named plugin.
func (s oldExportServer) recordOf(t *testing.T, plugin, path string, content []byte) string {
	t.Helper()
	id := uuid.NewString()
	require.NoError(t, s.engine.SaveExportHistory(context.Background(),
		sync.ExportRequest{PluginName: plugin, Format: "yaml"},
		&sync.ExportResult{Success: true, ExportID: id, OutputPath: path}, "test"))
	if content != nil {
		require.NoError(t, s.db.GetDB().Create(&database.ExportContent{ExportID: id, Filename: "gitops.zip", Content: content}).Error)
	}
	return id
}

// folder makes what the export left on disk, the marker file it kept there included.
func (s oldExportServer) folder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(s.root, "gitops")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".shelly-manager-gitops"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lamp.yaml"), []byte("name: lamp\n"), 0o600))
	return dir
}

func TestOldGitOpsExportIsListedDownloadedAndDeleted(t *testing.T) {
	s := newOldExportServer(t)
	dir := s.folder(t)
	id := s.record(t, dir, []byte("the stored zip"))

	rr := callAPI(t, s.router, http.MethodGet, "/api/v1/export/history?plugin=gitops", nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), id)

	rr = callAPI(t, s.router, http.MethodGet, "/api/v1/export/"+id+"/download", nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, "the stored zip", rr.Body.String())
	assert.Equal(t, `attachment; filename="gitops.zip"`, rr.Header().Get("Content-Disposition"))

	rr = callAPI(t, s.router, http.MethodDelete, "/api/v1/export/backup/"+id, nil)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	rr = callAPI(t, s.router, http.MethodGet, "/api/v1/export/history/"+id, nil)
	assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
	content, err := s.engine.GetExportContent(context.Background(), id)
	require.NoError(t, err)
	assert.Nil(t, content)
	assert.FileExists(t, filepath.Join(dir, "lamp.yaml"), "the delete keeps the files of an old export")
}

func TestOldGitOpsExportIsCleanedUp(t *testing.T) {
	s := newOldExportServer(t)
	dir := s.folder(t)
	old := s.record(t, dir, []byte("old"))
	young := s.record(t, dir, []byte("young"))
	require.NoError(t, s.db.GetDB().Model(&database.ExportHistory{}).Where("export_id = ?", old).
		Update("created_at", time.Now().Add(-40*24*time.Hour)).Error)

	require.NoError(t, s.engine.CleanupExports(context.Background(), ""))

	gone, err := s.engine.GetExportHistory(context.Background(), old)
	require.NoError(t, err)
	assert.Nil(t, gone)
	kept, err := s.engine.GetExportHistory(context.Background(), young)
	require.NoError(t, err)
	assert.NotNil(t, kept)
	assert.FileExists(t, filepath.Join(dir, "lamp.yaml"))
}

// Without a stored copy there is nothing to give, whatever is at the recorded path now.
func TestOldGitOpsExportWithoutAStoredCopyIsNotFound(t *testing.T) {
	s := newOldExportServer(t)
	file := filepath.Join(s.root, "since.yaml")
	outside := filepath.Join(t.TempDir(), "gone")
	require.NoError(t, os.WriteFile(file, []byte("written-since-4711"), 0o600))

	for _, recorded := range []string{s.folder(t), file, outside} {
		id := s.record(t, recorded, nil)
		for _, path := range []string{"/api/v1/export/" + id + "/download", "/api/v1/export/backup/" + id + "/download"} {
			rr := callAPI(t, s.router, http.MethodGet, path, nil)
			assert.Equal(t, http.StatusNotFound, rr.Code, "%s: %s", recorded, rr.Body.String())
			assert.Contains(t, rr.Body.String(), "Export file not found", recorded)
			assert.NotContains(t, rr.Body.String(), "lamp.yaml", recorded)
			assert.NotContains(t, rr.Body.String(), "written-since-4711", recorded)
		}
	}
}

// The path of an old record was a folder of the operator's: deleting the record removes no file,
// also when a file has that path now.
func TestDeletingAnOldGitOpsRecordKeepsAFileAtItsPath(t *testing.T) {
	s := newOldExportServer(t)
	file := filepath.Join(s.root, "since.yaml")
	require.NoError(t, os.WriteFile(file, []byte("written since"), 0o600))
	id := s.record(t, file, nil)

	rr := callAPI(t, s.router, http.MethodDelete, "/api/v1/export/backup/"+id, nil)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	assert.FileExists(t, file)
}

// A relative recorded path names a file from the working directory, as the delete reads it. That is the
// path that is checked, and the one that is served.
func TestRecordedRelativePathIsCheckedWhereItIsServed(t *testing.T) {
	s := newOldExportServer(t)
	require.NoError(t, os.WriteFile(filepath.Join(s.root, "in.yaml"), []byte("an export"), 0o600))
	work := filepath.Dir(s.root)
	outside := filepath.Join(t.TempDir(), "private.yaml")
	require.NoError(t, os.WriteFile(outside, []byte("outside-secret-4711"), 0o600))

	t.Chdir(work)
	id := s.recordOf(t, "yaml", filepath.Join(filepath.Base(s.root), "in.yaml"), nil)
	rr := callAPI(t, s.router, http.MethodGet, "/api/v1/export/"+id+"/download", nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, "an export", rr.Body.String())

	t.Chdir(filepath.Dir(outside))
	id = s.recordOf(t, "yaml", "private.yaml", nil)
	rr = callAPI(t, s.router, http.MethodGet, "/api/v1/export/"+id+"/download", nil)
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	assert.NotContains(t, rr.Body.String(), "outside-secret-4711")
}

// A recorded folder has no file to give: it is neither listed nor packed.
func TestRecordedFolderIsNotServed(t *testing.T) {
	s := newOldExportServer(t)
	id := s.recordOf(t, "yaml", s.folder(t), nil)

	rr := callAPI(t, s.router, http.MethodGet, "/api/v1/export/"+id+"/download", nil)
	assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
	assert.NotContains(t, rr.Body.String(), "lamp.yaml")
}

// The GitOps routes answer as any name that no route has. POST /import/{name} answers 405, because
// GET /import/{id} has that path.
func TestGitOpsRoutesAreGone(t *testing.T) {
	s := newOldExportServer(t)
	id := s.record(t, s.folder(t), []byte("the stored zip"))

	for _, c := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/api/v1/export/gitops", http.StatusNotFound},
		{http.MethodGet, "/api/v1/export/gitops/" + id + "/download", http.StatusNotFound},
		{http.MethodDelete, "/api/v1/export/gitops/" + id, http.StatusNotFound},
		{http.MethodPost, "/api/v1/import/gitops", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/v1/import/no-such-name", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/v1/import/gitops/preview", http.StatusNotFound},
	} {
		rr := callAPI(t, s.router, c.method, c.path, map[string]any{"source_path": "/nowhere"})
		assert.Equal(t, c.want, rr.Code, "%s %s: %s", c.method, c.path, rr.Body.String())
	}
}

// A recorded file that leads out of the export directory is not served.
func TestRecordedFileThatLinksOutOfTheExportDirectoryIsRefused(t *testing.T) {
	s := newOldExportServer(t)
	outside := filepath.Join(t.TempDir(), "other.yaml")
	require.NoError(t, os.WriteFile(outside, []byte("outside-secret-4711"), 0o600))
	link := filepath.Join(s.root, "link.yaml")
	require.NoError(t, os.Symlink(outside, link))
	id := s.recordOf(t, "yaml", link, nil)

	rr := callAPI(t, s.router, http.MethodGet, "/api/v1/export/"+id+"/download", nil)
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	assert.NotContains(t, rr.Body.String(), "outside-secret-4711")
}
