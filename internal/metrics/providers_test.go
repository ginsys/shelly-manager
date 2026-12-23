package metrics

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/notification"
)

// The live metrics read what the database holds, on every supported database, from the tables the
// upgrade makes. The server cases skip when their server is not configured; the Database Provider
// Migration job of the CI supplies both.
func TestMetricsProviders_LiveMetrics(t *testing.T) {
	for _, name := range []string{"sqlite", "postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			manager, err := database.NewManagerWithLogger(metricsDatabase(t, name), logging.GetDefault())
			require.NoError(t, err)
			t.Cleanup(func() { _ = manager.Close() })
			db := manager.GetDB()
			storeMetricsRows(t, db)

			logPath := filepath.Join(t.TempDir(), "metrics.log")
			logger, err := logging.New(logging.Config{Level: logging.LevelError, Output: logPath})
			require.NoError(t, err)
			t.Cleanup(func() { _ = logger.Close() })
			handler := NewHandler(NewService(db, logger, prometheus.NewRegistry()), logger)
			errorLines := func() string {
				lines, readErr := os.ReadFile(logPath)
				require.NoError(t, readErr)
				require.NoError(t, os.Truncate(logPath, 0))
				return string(lines)
			}

			got, err := handler.wsHub.collectDashboardMetrics(context.Background())
			require.NoError(t, err)
			assert.Empty(t, errorLines(), "one collection logs no error")
			assert.Equal(t, 2, got.SystemStatus.DevicesWithDrift)
			assert.Equal(t, 3, got.DriftMetrics.TotalDriftIssues)
			assert.Equal(t, map[string]int{"critical": 2, "warning": 1}, got.DriftMetrics.SeverityDistribution)
			assert.Equal(t, map[string]int{"network": 1, "security": 2}, got.DriftMetrics.CategoryDistribution)
			assert.Equal(t, 2, got.NotificationMetrics.TotalSent)
			assert.Equal(t, 1, got.NotificationMetrics.TotalFailed)
			assert.Equal(t, 1, got.ResolutionMetrics.TotalResolutions)

			// A count that fails is logged and fails the answer: it is never a zero.
			// The database error names no table, so the log line is told apart by the count it names.
			for table, count := range map[string]string{
				"drift_trends":           "failed to count devices with drift",
				"notification_histories": "failed to count sent notifications",
				"resolution_histories":   "failed to count resolutions",
			} {
				require.NoError(t, db.Migrator().RenameTable(table, table+"_gone"))
				answer := httptest.NewRecorder()
				handler.GetNotificationSummary(answer, httptest.NewRequest(http.MethodGet, "/metrics/notifications", nil))
				require.NoError(t, db.Migrator().RenameTable(table+"_gone", table))

				assert.Equal(t, http.StatusInternalServerError, answer.Code, table)
				logged := errorLines()
				assert.Equal(t, 1, strings.Count(logged, "Failed to collect dashboard metrics"), "%s: %s", table, logged)
				assert.Contains(t, logged, count)
			}
		})
	}
}

// storeMetricsRows stores three open and one resolved drift trend on two devices, two sent and one
// failed notification, and one resolution.
func storeMetricsRows(t *testing.T, db *gorm.DB) {
	t.Helper()
	// MySQL refuses a zero time, so every time the application sets is set here.
	now := time.Now()
	trend := func(device uint, path, category, severity string, resolved bool) configuration.DriftTrend {
		return configuration.DriftTrend{DeviceID: device, Path: path, Category: category, Severity: severity, Resolved: resolved, FirstSeen: now, LastSeen: now}
	}
	require.NoError(t, db.Create(&[]configuration.DriftTrend{
		trend(1, "wifi.ssid", "network", "critical", false),
		trend(1, "auth.enable", "security", "critical", false),
		trend(2, "auth.user", "security", "warning", false),
		trend(3, "name", "device", "info", true),
	}).Error)

	channel := notification.NotificationChannel{Name: "metrics", Type: "webhook"}
	require.NoError(t, db.Create(&channel).Error)
	rule := notification.NotificationRule{Name: "metrics", ChannelID: channel.ID}
	require.NoError(t, db.Omit("Channel").Create(&rule).Error)
	for _, status := range []string{"sent", "sent", "failed"} {
		history := notification.NotificationHistory{RuleID: rule.ID, ChannelID: channel.ID, Status: status}
		require.NoError(t, db.Omit("Rule", "Channel").Create(&history).Error)
	}

	require.NoError(t, db.Create(&configuration.ResolutionHistory{DeviceID: 1, Type: "manual", ExecutedAt: now}).Error)
}

// metricsDatabase configures an empty database: a new SQLite file, or one of its own on the named
// server, dropped after the test.
func metricsDatabase(t *testing.T, name string) provider.DatabaseConfig {
	t.Helper()
	const dbName = "shelly_metrics_test"
	env := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	var driver, adminDSN string
	var config provider.DatabaseConfig
	switch name {
	case "sqlite":
		return provider.DatabaseConfig{Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "metrics.db"), LogLevel: "silent"}
	case "postgresql":
		host := os.Getenv("POSTGRES_TEST_HOST")
		if host == "" {
			t.Skip("PostgreSQL case requires POSTGRES_TEST_HOST")
		}
		at := fmt.Sprintf("%s:%s@%s:%s", env("POSTGRES_TEST_USER", "postgres"), env("POSTGRES_TEST_PASSWORD", "postgres"), host, env("POSTGRES_TEST_PORT", "5432"))
		driver, adminDSN = "pgx", "postgres://"+at+"/postgres?sslmode=disable"
		config = provider.DatabaseConfig{Provider: "postgresql", DSN: "postgres://" + at + "/" + dbName, Options: map[string]string{"sslmode": "disable"}}
	default:
		host := os.Getenv("MYSQL_TEST_HOST")
		if host == "" {
			t.Skip("MySQL case requires MYSQL_TEST_HOST")
		}
		at := fmt.Sprintf("%s:%s@tcp(%s:%s)", env("MYSQL_TEST_USER", "root"), env("MYSQL_TEST_PASSWORD", "root"), host, env("MYSQL_TEST_PORT", "3306"))
		driver, adminDSN = "mysql", at+"/"
		config = provider.DatabaseConfig{Provider: "mysql", DSN: at + "/" + dbName + "?parseTime=true", Options: map[string]string{"tls": "false"}}
	}
	config.MaxOpenConns, config.MaxIdleConns, config.LogLevel = 5, 2, "silent"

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
