package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/gitops"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/jsonexport"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/sma"
	"github.com/ginsys/shelly-manager/internal/plugins/sync/yamlexport"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// exportServer is one server: its own export directory, and a database it may share with another.
type exportServer struct {
	http.Handler
	root string
}

func newExportServer(t *testing.T, cfg provider.DatabaseConfig) exportServer {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	manager, err := database.NewManagerWithLogger(cfg, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })

	root := t.TempDir()
	engine := sync.NewSyncEngine(manager, logger)
	engine.SetExportBaseDir(root)
	for _, plugin := range []sync.SyncPlugin{sma.NewPlugin(), jsonexport.NewPlugin(), yamlexport.NewPlugin(), gitops.NewPlugin()} {
		require.NoError(t, engine.RegisterPlugin(plugin))
	}
	exports := NewSyncHandlers(engine, logger)
	exports.SetExportBaseDir(root)
	router := mux.NewRouter()
	routes := router.PathPrefix("/api/v1").Subrouter()
	exports.AddExportRoutes(routes)
	NewImportHandlers(engine, logger).AddImportRoutes(routes)
	return exportServer{Handler: router, root: root}
}

// twoServers returns two servers on one database that holds one device.
func twoServers(t *testing.T, cfg provider.DatabaseConfig) (exportServer, exportServer) {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	manager, err := database.NewManagerWithLogger(cfg, logger)
	require.NoError(t, err)
	// MySQL refuses a zero time, so the device has been seen.
	require.NoError(t, manager.AddDevice(&database.Device{IP: "192.0.2.1", MAC: "AA0000000001", Type: "SHSW-1", Name: "kitchen", Status: "online", Settings: "{}", LastSeen: time.Now()}))
	require.NoError(t, manager.Close())
	return newExportServer(t, cfg), newExportServer(t, cfg)
}

func answerData(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var wrap struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &wrap), string(body))
	return wrap.Data
}

func createExport(t *testing.T, server exportServer, path string, config map[string]any) string {
	t.Helper()
	rr := callGitOps(t, server, http.MethodPost, path, map[string]any{"config": config})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	id, _ := answerData(t, rr.Body.Bytes())["export_id"].(string)
	require.NotEmpty(t, id)
	return id
}

// filesIn lists the files below dir, so a test can say what an export left there.
func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, path)
		}
		return err
	}))
	return files
}

// An export made on one server is downloaded and deleted on another, and is then gone on both.
func checkTwoServers(t *testing.T, cfg provider.DatabaseConfig) {
	first, second := twoServers(t, cfg)
	for _, format := range []string{"sma", "json", "yaml", "gitops"} {
		t.Run(format, func(t *testing.T) {
			id := createExport(t, first, "/api/v1/export/"+format, map[string]any{})
			download, remove := "/api/v1/export/"+id+"/download", "/api/v1/export/backup/"+id
			if format == "gitops" {
				download, remove = "/api/v1/export/gitops/"+id+"/download", "/api/v1/export/gitops/"+id
			}

			here := callGitOps(t, first, http.MethodGet, download, nil)
			require.Equal(t, http.StatusOK, here.Code, here.Body.String())
			there := callGitOps(t, second, http.MethodGet, download, nil)
			require.Equal(t, http.StatusOK, there.Code, there.Body.String())
			assert.Equal(t, here.Body.Bytes(), there.Body.Bytes())
			assert.Equal(t, here.Header().Get("Content-Disposition"), there.Header().Get("Content-Disposition"))

			rr := callGitOps(t, second, http.MethodDelete, remove, nil)
			require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
			for _, server := range []exportServer{first, second} {
				rr = callGitOps(t, server, http.MethodGet, download, nil)
				assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
				rr = callGitOps(t, server, http.MethodDelete, remove, nil)
				assert.Equal(t, http.StatusNotFound, rr.Code, "a second delete: %s", rr.Body.String())
			}
		})
	}

	// Without output_path, only the GitOps directory stays on the server that made the exports.
	for _, path := range filesIn(t, first.root) {
		assert.Contains(t, path, filepath.Join(first.root, "gitops")+string(os.PathSeparator))
	}
	assert.Empty(t, filesIn(t, second.root))
}

// Every server answers an import id from the record, the one that ran the import included.
func checkImportResult(t *testing.T, cfg provider.DatabaseConfig) {
	first, second := twoServers(t, cfg)
	id := createExport(t, first, "/api/v1/export/sma", map[string]any{})
	archive := callGitOps(t, first, http.MethodGet, "/api/v1/export/"+id+"/download", nil)
	require.Equal(t, http.StatusOK, archive.Code, archive.Body.String())

	rr := callGitOps(t, first, http.MethodPost, "/api/v1/import", map[string]any{
		"plugin_name": "sma", "format": "sma",
		"source":  map[string]any{"type": "data", "data": archive.Body.Bytes()},
		"options": map[string]any{"dry_run": true},
	})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	answer := answerData(t, rr.Body.Bytes())
	require.NotEmpty(t, answer["changes"], "the import answer is where the change list stays")
	importID, _ := answer["import_id"].(string)

	here := callGitOps(t, first, http.MethodGet, "/api/v1/import/"+importID, nil)
	require.Equal(t, http.StatusOK, here.Code, here.Body.String())
	there := callGitOps(t, second, http.MethodGet, "/api/v1/import/"+importID, nil)
	require.Equal(t, http.StatusOK, there.Code, there.Body.String())
	assert.Equal(t, answerData(t, here.Body.Bytes()), answerData(t, there.Body.Bytes()))
}

func sqliteExportConfig(t *testing.T) provider.DatabaseConfig {
	t.Helper()
	return provider.DatabaseConfig{Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "shelly.db"), LogLevel: "error"}
}

func TestExportStore_TwoServers(t *testing.T) {
	checkTwoServers(t, sqliteExportConfig(t))
}

func TestExportStore_ImportResult(t *testing.T) {
	checkImportResult(t, sqliteExportConfig(t))
}

// The engine's refusal of an export above the limit is the client's to fix, so it is a 400 that names
// the sizes.
func TestExportStore_TooLargeIsABadRequest(t *testing.T) {
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	rr := httptest.NewRecorder()
	NewSyncHandlers(nil, logger).writeSyncError(rr, httptest.NewRequest(http.MethodPost, "/api/v1/export/sma", nil),
		fmt.Errorf("%w: it is 2 bytes, above the limit of 1 bytes", sync.ErrExportTooLarge))
	assert.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), "above the limit of 1 bytes")
}

// serverExportConfig makes an empty database on the named server and drops it after the test.
func serverExportConfig(t *testing.T, name string) provider.DatabaseConfig {
	t.Helper()
	const dbName = "shelly_export_store_api_test"
	env := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	var driver, adminDSN string
	var config provider.DatabaseConfig
	switch name {
	case "postgresql":
		host := os.Getenv("POSTGRES_TEST_HOST")
		if host == "" {
			t.Skip("PostgreSQL export case requires POSTGRES_TEST_HOST")
		}
		at := fmt.Sprintf("%s:%s@%s:%s", env("POSTGRES_TEST_USER", "postgres"), env("POSTGRES_TEST_PASSWORD", "postgres"), host, env("POSTGRES_TEST_PORT", "5432"))
		driver, adminDSN = "pgx", "postgres://"+at+"/postgres?sslmode=disable"
		config = provider.DatabaseConfig{Provider: "postgresql", DSN: "postgres://" + at + "/" + dbName, Options: map[string]string{"sslmode": "disable"}}
	default:
		host := os.Getenv("MYSQL_TEST_HOST")
		if host == "" {
			t.Skip("MySQL export case requires MYSQL_TEST_HOST")
		}
		at := fmt.Sprintf("%s:%s@tcp(%s:%s)", env("MYSQL_TEST_USER", "root"), env("MYSQL_TEST_PASSWORD", "root"), host, env("MYSQL_TEST_PORT", "3306"))
		driver, adminDSN = "mysql", at+"/"
		config = provider.DatabaseConfig{Provider: "mysql", DSN: at + "/" + dbName + "?parseTime=true", Options: map[string]string{"tls": "false"}}
	}
	config.MaxOpenConns, config.MaxIdleConns, config.LogLevel = 5, 2, "error"

	admin, err := sql.Open(driver, adminDSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	require.NoError(t, admin.Ping(), "%s is configured but not reachable", name)
	_, _ = admin.Exec("DROP DATABASE IF EXISTS " + dbName)
	_, err = admin.Exec("CREATE DATABASE " + dbName)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE IF EXISTS " + dbName) })
	return config
}

func TestExportStoreProviders_TwoServers(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			checkTwoServers(t, serverExportConfig(t, name))
		})
		t.Run(name+"/import", func(t *testing.T) {
			checkImportResult(t, serverExportConfig(t, name))
		})
	}
}
