package sync

import (
	"database/sql"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// The provider cases run in the Database Provider Migration job, where the servers exist, and skip
// where they do not.

// providerImportManager opens a manager on a fresh database of the named server.
func providerImportManager(t *testing.T, name string) *database.Manager {
	t.Helper()
	return openImportManager(t, providerImportConfig(t, name))
}

// openImportManager opens a manager on the database of config.
func openImportManager(t *testing.T, config provider.DatabaseConfig) *database.Manager {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	manager, err := database.NewManagerWithLogger(config, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	return manager
}

// providerImportConfig makes an empty database on the named server and drops it after the test.
func providerImportConfig(t *testing.T, name string) provider.DatabaseConfig {
	t.Helper()
	const dbName = "shelly_import_test"
	var (
		config            provider.DatabaseConfig
		driver, adminDSN  string
		host, port, user  string
		password, tlsName string
	)
	switch name {
	case "postgresql":
		host = os.Getenv("POSTGRES_TEST_HOST")
		if host == "" {
			t.Skip("PostgreSQL import case requires POSTGRES_TEST_HOST")
		}
		port, user, password = envOr("POSTGRES_TEST_PORT", "5432"), envOr("POSTGRES_TEST_USER", "postgres"), envOr("POSTGRES_TEST_PASSWORD", "postgres")
		driver = "pgx"
		adminDSN = fmt.Sprintf("postgres://%s:%s@%s:%s/postgres?sslmode=disable", user, password, host, port)
		config = provider.DatabaseConfig{
			Provider: "postgresql", DSN: fmt.Sprintf("postgres://%s:%s@%s:%s/%s", user, password, host, port, dbName),
			MaxOpenConns: 5, MaxIdleConns: 2, LogLevel: "error", Options: map[string]string{"sslmode": "disable"},
		}
	default:
		host = os.Getenv("MYSQL_TEST_HOST")
		if host == "" {
			t.Skip("MySQL import case requires MYSQL_TEST_HOST")
		}
		port, user, password = envOr("MYSQL_TEST_PORT", "3306"), envOr("MYSQL_TEST_USER", "root"), envOr("MYSQL_TEST_PASSWORD", "root")
		tlsName = "false"
		driver = "mysql"
		adminDSN = fmt.Sprintf("%s:%s@tcp(%s:%s)/", user, password, host, port)
		config = provider.DatabaseConfig{
			Provider: "mysql", DSN: fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?parseTime=true", user, password, host, port, dbName),
			MaxOpenConns: 5, MaxIdleConns: 2, LogLevel: "error", Options: map[string]string{"tls": tlsName},
		}
	}

	admin, err := sql.Open(driver, adminDSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	if pingErr := admin.Ping(); pingErr != nil {
		t.Skipf("%s not reachable: %v", name, pingErr)
	}
	_, _ = admin.Exec("DROP DATABASE IF EXISTS " + dbName)
	_, err = admin.Exec("CREATE DATABASE " + dbName)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE IF EXISTS " + dbName) })
	return config
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
