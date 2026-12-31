package api

import (
	"context"
	"encoding/json"
	"fmt"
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

// mockSyncPlugin implements a minimal sync plugin for testing
type mockSyncPlugin struct{}

func (m *mockSyncPlugin) Info() sync.PluginInfo {
	return sync.PluginInfo{Name: "mockfile", Version: "1.0.0", SupportedFormats: []string{"txt"}}
}
func (m *mockSyncPlugin) ConfigSchema() sync.ConfigSchema             { return sync.ConfigSchema{Version: "1.0.0"} }
func (m *mockSyncPlugin) ValidateConfig(map[string]interface{}) error { return nil }
func (m *mockSyncPlugin) Capabilities() sync.PluginCapabilities       { return sync.PluginCapabilities{} }
func (m *mockSyncPlugin) Initialize(*logging.Logger) error            { return nil }
func (m *mockSyncPlugin) Cleanup() error                              { return nil }
func (m *mockSyncPlugin) Preview(ctx context.Context, data *sync.ExportData, cfg sync.ExportConfig) (*sync.PreviewResult, error) {
	return &sync.PreviewResult{Success: true, RecordCount: 0}, nil
}

// Export writes a small file to the destination (if provided) and returns OutputPath
func (m *mockSyncPlugin) Export(_ context.Context, _ *sync.ExportData, cfg sync.ExportConfig) (*sync.ExportResult, error) {
	path := cfg.Output.Destination
	if path != "" {
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		_ = os.WriteFile(path, []byte("hello world"), 0o644)
	}
	return &sync.ExportResult{Success: true, OutputPath: path, RecordCount: 0}, nil
}
func (m *mockSyncPlugin) Import(_ context.Context, _ sync.ImportSource, _ sync.ImportConfig) (*sync.ImportResult, error) {
	return &sync.ImportResult{Success: true, Changes: []sync.ImportChange{{Type: "create", Resource: "device"}}}, nil
}

// mockBackupPlugin stands in for the backup plugin: it writes a small file below output_path.
type mockBackupPlugin struct{ mockSyncPlugin }

func (mockBackupPlugin) Info() sync.PluginInfo {
	return sync.PluginInfo{Name: "backup", Version: "1.0.0", SupportedFormats: []string{"sqlite"}}
}

func (mockBackupPlugin) Export(_ context.Context, _ *sync.ExportData, cfg sync.ExportConfig) (*sync.ExportResult, error) {
	path := ""
	if dir, _ := cfg.Config["output_path"].(string); dir != "" {
		path = filepath.Join(dir, "backup.txt")
		if err := os.WriteFile(path, []byte("hello world"), 0o600); err != nil {
			return nil, err
		}
	}
	return &sync.ExportResult{Success: true, OutputPath: path}, nil
}

type failingBackupPlugin struct{ mockBackupPlugin }

func (failingBackupPlugin) Export(context.Context, *sync.ExportData, sync.ExportConfig) (*sync.ExportResult, error) {
	return nil, fmt.Errorf("deliberate export failure")
}

func setupSyncTestRouter(t *testing.T) (*mux.Router, *sync.SyncEngine, *logging.Logger, *database.Manager, func()) {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)

	engine := sync.NewSyncEngine(db, logger)
	// The export root is the file system root here, so the tests that write to a t.TempDir() exercise
	// the handlers and not the root; the tests of the root set their own.
	engine.SetExportBaseDir(string(filepath.Separator))

	// Build a minimal router without heavy middleware to focus on handler behavior
	h := NewHandlerWithLogger(db, nil, nil, nil, logger)
	h.ExportHandlers = NewSyncHandlers(engine, logger)
	h.ExportHandlers.SetExportBaseDir(string(filepath.Separator))
	h.ImportHandlers = NewImportHandlers(engine, logger)

	r := mux.NewRouter()
	api := r.PathPrefix("/api/v1").Subrouter()
	h.ExportHandlers.AddExportRoutes(api)
	h.ImportHandlers.AddImportRoutes(api)
	return r, engine, logger, db, cleanup
}

func TestExportResultAndDownload(t *testing.T) {
	router, engine, _, _, cleanup := setupSyncTestRouter(t)
	defer cleanup()
	require.NoError(t, engine.RegisterPlugin(&mockBackupPlugin{}))

	rr := callAPI(t, router, http.MethodPost, "/api/v1/export/backup", map[string]any{
		"config": map[string]any{"output_path": t.TempDir()},
	})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	exportID, _ := answerData(t, rr.Body.Bytes())["export_id"].(string)

	result := callAPI(t, router, http.MethodGet, "/api/v1/export/backup/"+exportID, nil)
	require.Equal(t, http.StatusOK, result.Code, result.Body.String())

	download := callAPI(t, router, http.MethodGet, "/api/v1/export/backup/"+exportID+"/download", nil)
	require.Equal(t, http.StatusOK, download.Code, download.Body.String())
	require.Equal(t, "hello world", download.Body.String())
}

func TestFailedExportHistoryRetainsPluginAndFormat(t *testing.T) {
	router, engine, _, _, cleanup := setupSyncTestRouter(t)
	defer cleanup()
	require.NoError(t, engine.RegisterPlugin(&failingBackupPlugin{}))

	rr := callAPI(t, router, http.MethodPost, "/api/v1/export/backup", map[string]any{})
	require.Equal(t, http.StatusInternalServerError, rr.Code, rr.Body.String())

	list := callAPI(t, router, http.MethodGet, "/api/v1/export/backups", nil)
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	var response struct {
		Data struct {
			Backups []struct {
				Format  string `json:"format"`
				Success bool   `json:"success"`
			} `json:"backups"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &response))
	require.Len(t, response.Data.Backups, 1)
	require.Equal(t, "sqlite", response.Data.Backups[0].Format)
	require.False(t, response.Data.Backups[0].Success)
}

func TestRemovedExportScheduleRoutesReturnPlain404(t *testing.T) {
	router, _, _, _, cleanup := setupSyncTestRouter(t)
	defer cleanup()

	for _, path := range []string{
		"/api/v1/export/schedules",
		"/api/v1/export/schedules/01234567-89ab-cdef-0123-456789abcdef",
		"/api/v1/export/schedules/01234567-89ab-cdef-0123-456789abcdef/run",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rr := httptest.NewRecorder()
			router.ServeHTTP(rr, req)

			require.Equal(t, http.StatusNotFound, rr.Code)
			require.Equal(t, "404 page not found\n", rr.Body.String())
		})
	}
}

func TestRequesterFromUsesOnlyExplicitUserHeaders(t *testing.T) {
	tests := []struct {
		name   string
		header map[string]string
		want   string
	}{
		{name: "user id wins", header: map[string]string{"X-User-ID": "  user-id  ", "X-User": "user"}, want: "user-id"},
		{name: "user fallback", header: map[string]string{"X-User-ID": " ", "X-User": "  user  "}, want: "user"},
		{name: "authentication material ignored", header: map[string]string{"Authorization": "Bearer secret", "X-API-Key": "secret"}, want: "api"},
		{name: "remote address ignored", want: "api"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/export/backup", nil)
			req.RemoteAddr = "192.0.2.10:1234"
			for key, value := range tt.header {
				req.Header.Set(key, value)
			}
			require.Equal(t, tt.want, requesterFrom(req))
		})
	}
}
