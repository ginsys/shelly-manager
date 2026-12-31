package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/notification"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/backup"
	"github.com/ginsys/shelly-manager/internal/sync"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// noOwnFile hides what SQLite alone can do, so a server on it takes the way PostgreSQL and MySQL
// take: its database has no file of its own to back up.
type noOwnFile struct{ *database.Manager }

func (n noOwnFile) GetProvider() provider.DatabaseProvider {
	return struct{ provider.DatabaseProvider }{n.Manager.GetProvider()}
}

type noOwnFilePlugin struct {
	*backup.DatabaseManagerAdapter
}

func (n noOwnFilePlugin) GetProvider() provider.DatabaseProvider {
	return noOwnFile{n.Manager}.GetProvider()
}

// newBackupServer is one server with the backup plugin. hideFile makes a SQLite database behave as a
// server database does.
func newBackupServer(t *testing.T, cfg provider.DatabaseConfig, hideFile bool) (exportServer, *database.Manager) {
	t.Helper()
	return newBackupServerIn(t, cfg, hideFile, t.TempDir())
}

// newBackupServerIn takes the export directory; empty leaves it unconfigured, as shipped.
func newBackupServerIn(t *testing.T, cfg provider.DatabaseConfig, hideFile bool, root string) (exportServer, *database.Manager) {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	manager, err := database.NewManagerWithLogger(cfg, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })

	return serveBackups(t, manager, hideFile, root, logger), manager
}

// serveBackups serves the backup routes on manager's database, as the administrator.
func serveBackups(t *testing.T, manager *database.Manager, hideFile bool, root string, logger *logging.Logger) exportServer {
	t.Helper()
	engine := backupEngine(t, manager, hideFile, root, logger)
	exports := NewSyncHandlers(engine, logger)
	exports.SetExportBaseDir(root)
	exports.SetAdminAPIKey("admin-test-key")
	router := mux.NewRouter()
	exports.AddExportRoutes(router.PathPrefix("/api/v1").Subrouter())
	admin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Anonymous") == "" {
			r.Header.Set("Authorization", "Bearer admin-test-key")
		}
		router.ServeHTTP(w, r)
	})
	return exportServer{Handler: admin, root: root}
}

// backupEngine is a sync engine with the backup plugin on manager's database.
func backupEngine(t *testing.T, manager *database.Manager, hideFile bool, root string, logger *logging.Logger) *sync.SyncEngine {
	t.Helper()
	var forEngine sync.DatabaseManagerInterface = manager
	var forPlugin backup.DatabaseManagerInterface = &backup.DatabaseManagerAdapter{Manager: manager}
	if hideFile {
		forEngine = noOwnFile{manager}
		forPlugin = noOwnFilePlugin{&backup.DatabaseManagerAdapter{Manager: manager}}
	}
	engine := sync.NewSyncEngine(forEngine, logger)
	if root != "" {
		engine.SetExportBaseDir(root)
	}
	plugin, ok := backup.NewPlugin().(*backup.BackupPlugin)
	require.True(t, ok)
	plugin.SetDatabaseManager(forPlugin)
	require.NoError(t, engine.RegisterPlugin(plugin))
	return engine
}

func addKitchen(t *testing.T, manager *database.Manager) {
	t.Helper()
	require.NoError(t, manager.AddDevice(&database.Device{IP: "192.0.2.1", MAC: "AA0000000001", Type: "SHSW-1", Name: "kitchen", Status: "online", Settings: "{}", LastSeen: time.Now()}))
}

func postBackup(t *testing.T, server exportServer) *httptest.ResponseRecorder {
	t.Helper()
	return callAPI(t, server, http.MethodPost, "/api/v1/export/backup", map[string]any{
		"format": "sqlite",
		"config": map[string]any{"compression": true, "compression_algo": "gzip", "output_path": "kept"},
	})
}

// A database without a file of its own gives one SQLite file, which every server on it serves.
func checkBackupFile(t *testing.T, cfg provider.DatabaseConfig, hideFile bool) {
	first, manager := newBackupServer(t, cfg, hideFile)
	second, _ := newBackupServer(t, cfg, hideFile)
	addKitchen(t, manager)

	rr := postBackup(t, first)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	id, _ := answerData(t, rr.Body.Bytes())["export_id"].(string)
	download := "/api/v1/export/backup/" + id + "/download"

	req := httptest.NewRequest(http.MethodGet, download, nil)
	req.Header.Set("X-Test-Anonymous", "yes")
	refused := httptest.NewRecorder()
	second.ServeHTTP(refused, req)
	assert.Equal(t, http.StatusUnauthorized, refused.Code)

	got := callAPI(t, second, http.MethodGet, download, nil)
	require.Equal(t, http.StatusOK, got.Code, got.Body.String())
	zipped, err := gzip.NewReader(bytes.NewReader(got.Body.Bytes()))
	require.NoError(t, err)
	plain, err := io.ReadAll(zipped)
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "restored.db")
	require.NoError(t, os.WriteFile(file, plain, 0o600))
	restored := openRestored(t, file)
	devices, err := restored.GetDevices()
	require.NoError(t, err)
	require.Len(t, devices, 1)
	assert.Equal(t, "kitchen", devices[0].Name)

	// The given output_path is not used: no file with passwords stays on one server.
	assert.Empty(t, filesIn(t, first.root))
}

func openRestored(t *testing.T, file string) *database.Manager {
	t.Helper()
	manager, err := database.NewManagerFromPath(file)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	return manager
}

func TestBackupFile_DatabaseWithoutOwnFile(t *testing.T) {
	checkBackupFile(t, sqliteExportConfig(t), true)
}

func TestBackupFileProviders(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			checkBackupFile(t, serverExportConfig(t, name), false)
		})
		t.Run(name+" without passwords", func(t *testing.T) {
			checkWithoutPasswords(t, serverExportConfig(t, name), false)
		})
	}
}

// The copy lies in the backup plugin's own directory, configured or not (as shipped), and so do the
// leftovers of a killed server, which hold every password.
func TestBackupFile_Directories(t *testing.T) {
	for name, configured := range map[string]bool{"none configured": false, "one configured": true} {
		t.Run(name, func(t *testing.T) {
			cfg := sqliteExportConfig(t)
			t.Chdir(t.TempDir())
			root, used := "", backup.DefaultBackupDir
			if configured {
				root = t.TempDir()
				used = root
			}
			left := filepath.Join(used, ".export-111")
			require.NoError(t, os.MkdirAll(left, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(left, "all.db"), []byte("made up"), 0o600))
			old := time.Now().Add(-2 * time.Hour)
			require.NoError(t, os.Chtimes(left, old, old))
			server, manager := newBackupServerIn(t, cfg, true, root)
			addKitchen(t, manager)

			rr := postBackup(t, server)

			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			assert.Empty(t, filesIn(t, used))
		})
	}
}

// A server started on a restored backup file answers as the server that made it.
func TestBackupFile_ARestoredServerAnswersTheSame(t *testing.T) {
	cfg := sqliteExportConfig(t)
	server, manager := newBackupServer(t, cfg, true)
	addKitchen(t, manager)
	require.NoError(t, configuration.NewGormConfigRepository(manager.GetDB(), logging.GetDefault()).CreateTemplate(
		&configuration.ServiceConfigTemplate{Name: "made-up template", Scope: "global", Config: []byte(`{}`)}))
	require.NoError(t, manager.GetDB().Create(&notification.NotificationChannel{
		Name: "made-up channel", Type: "webhook", Config: []byte(`{"url":"http://192.0.2.9/hook"}`), Enabled: true,
	}).Error)

	rr := postBackup(t, server)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	id, _ := answerData(t, rr.Body.Bytes())["export_id"].(string)
	got := callAPI(t, server, http.MethodGet, "/api/v1/export/backup/"+id+"/download", nil)
	require.Equal(t, http.StatusOK, got.Code, got.Body.String())
	zipped, err := gzip.NewReader(bytes.NewReader(got.Body.Bytes()))
	require.NoError(t, err)
	plain, err := io.ReadAll(zipped)
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "backup.sqlite")
	require.NoError(t, os.WriteFile(file, plain, 0o600))
	live := filepath.Join(t.TempDir(), "shelly.db")
	require.NoError(t, restore.Stage(context.Background(), live, file, "copy", false))
	require.True(t, restore.ApplyPending(live, logging.GetDefault()))
	restored := openRestored(t, live)

	for _, path := range []string{"/api/v1/devices", "/api/v1/config/templates/new", "/api/v1/notifications/channels"} {
		want := readFrom(t, manager, path)
		assert.Contains(t, want, map[bool]string{true: "kitchen", false: "made-up"}[path == "/api/v1/devices"], path)
		assert.Equal(t, want, readFrom(t, restored, path), path)
	}
}

// readFrom is the data a server on the database answers to a read.
func readFrom(t *testing.T, manager *database.Manager, path string) string {
	t.Helper()
	h := NewHandlerWithLogger(manager, testShellyService(t, manager), testNotificationHandler(t, manager), nil, logging.GetDefault())
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (test)")
	SetupRoutes(h).ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var answer struct {
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &answer))
	return string(answer.Data)
}

// A copy that cannot be finished leaves no file and no record, and says so.
func TestBackupFile_FailureLeavesNothing(t *testing.T) {
	cases := []struct {
		name     string
		damage   string
		status   int
		sentence string
	}{
		{"half way", "DROP TABLE websocket_keys", http.StatusInternalServerError,
			"The backup file could not be made. The server log says why."},
		{"newer database", "INSERT INTO schema_steps (number, name, finished_at) VALUES (999, 'later', 0)", http.StatusConflict,
			"The backup file could not be made: the database is of a newer version than this server. Try again when the update has finished."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server, manager := newBackupServer(t, sqliteExportConfig(t), true)
			addKitchen(t, manager)
			require.NoError(t, manager.GetDB().Exec(c.damage).Error)

			rr := postBackup(t, server)
			assert.Equal(t, c.status, rr.Code, rr.Body.String())
			assert.Contains(t, rr.Body.String(), c.sentence)
			assert.Empty(t, filesIn(t, server.root))
			var records int64
			require.NoError(t, manager.GetDB().Model(&database.ExportHistory{}).Count(&records).Error)
			assert.Zero(t, records)
		})
	}
}

type tooLargeBackup struct{ mockSyncPlugin }

func (*tooLargeBackup) Info() sync.PluginInfo {
	return sync.PluginInfo{Name: "backup", Version: "1.0.0", SupportedFormats: []string{"sqlite"}}
}

func (*tooLargeBackup) Export(context.Context, *sync.ExportData, sync.ExportConfig) (*sync.ExportResult, error) {
	return nil, fmt.Errorf("%w: use Gzip compression", sync.ErrExportTooLarge)
}

// The page shows the message of an answer, so the reason a file is too large is in it.
func TestBackupFile_TooLargeAnswersWithTheReason(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	engine := sync.NewSyncEngine(db, logger)
	require.NoError(t, engine.RegisterPlugin(&tooLargeBackup{}))
	engine.SetExportBaseDir(t.TempDir())
	r := mux.NewRouter()
	NewSyncHandlers(engine, logger).AddExportRoutes(r.PathPrefix("/api/v1").Subrouter())

	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/export/backup", strings.NewReader(`{}`)))

	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	var answer struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &answer))
	assert.Contains(t, answer.Error.Message, "use Gzip compression")
}

// The copy takes longer than an ordinary request, so its route has a deadline of its own. The HTTP
// server sets no write limit (cmd/shelly-manager, server_timeouts_test.go).
func TestBackupRouteHasItsOwnDeadline(t *testing.T) {
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	router := mux.NewRouter()
	api := router.PathPrefix("/api/v1").Subrouter()
	NewSyncHandlers(nil, logger).AddExportRoutes(api)
	NewImportHandlers(nil, logger).AddImportRoutes(api)
	var deadline time.Duration
	router.Use(func(http.Handler) http.Handler {
		return http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { deadline, _ = routeDeadline(r) })
	})
	for path, want := range map[string]time.Duration{
		"/api/v1/export/backup": 5 * time.Minute, "/api/v1/devices-file": 0,
		// A preview reads the same large file as the put back that follows it.
		"/api/v1/import/restore-preview": 5 * time.Minute,
		// A large file over a slow link.
		"/api/v1/import/backup-file": 5 * time.Minute,
	} {
		deadline = 0
		router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, path, nil))
		assert.Equal(t, want, deadline, path)
	}
}
