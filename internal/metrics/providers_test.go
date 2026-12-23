package metrics

import (
	"context"
	"database/sql"
	"errors"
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
			// The gauge collection reads drift_trends too and logs its own failed query.
			for table, want := range map[string]struct {
				count string
				lines int
			}{
				"drift_trends":           {"failed to count devices with drift", 2},
				"notification_histories": {"failed to count sent notifications", 1},
				"resolution_histories":   {"failed to count resolutions", 1},
			} {
				require.NoError(t, db.Migrator().RenameTable(table, table+"_gone"))
				for _, route := range []http.HandlerFunc{handler.GetDashboardMetrics, handler.GetNotificationSummary} {
					answer := httptest.NewRecorder()
					route(answer, httptest.NewRequest(http.MethodGet, "/metrics", nil))

					assert.Equal(t, http.StatusInternalServerError, answer.Code, table)
					assert.Contains(t, answer.Body.String(), `"code":"INTERNAL_ERROR"`, table)
					logged := errorLines()
					assert.Equal(t, want.lines, strings.Count(logged, "\n"), "%s: %s", table, logged)
					assert.Equal(t, 1, strings.Count(logged, "Failed to collect dashboard metrics"), "%s: %s", table, logged)
					assert.Contains(t, logged, want.count)
				}
				require.NoError(t, db.Migrator().RenameTable(table+"_gone", table))
			}
		})
	}
}

// A renamed table stops at its first count, so each count is also failed on its own.
func TestLiveMetrics_EachFailedCountIsAnError(t *testing.T) {
	db := setupTestDB(t)
	hub := NewHandler(NewService(db, logging.GetDefault(), prometheus.NewRegistry()), logging.GetDefault()).wsHub

	left := 0 // statements up to and including the one that fails; 0 fails none
	failOne := func(tx *gorm.DB) {
		if left > 0 {
			if left--; left == 0 {
				_ = tx.AddError(errors.New("forced failure"))
			}
		}
	}
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:fail_one", failOne))
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:fail_one", failOne))

	ctx := context.Background()
	system := func() error { _, err := hub.getSystemStatus(ctx); return err }
	drift := func() error { _, err := hub.getDriftMetrics(ctx); return err }
	notifications := func() error { _, err := hub.getNotificationMetrics(ctx); return err }
	resolutions := func() error { _, err := hub.getResolutionMetrics(ctx); return err }

	for count, c := range map[string]struct {
		statement int
		read      func() error
	}{
		"devices with drift":   {3, system},
		"drift issues":         {1, drift},
		"drift by severity":    {2, drift},
		"drift by category":    {3, drift},
		"sent notifications":   {1, notifications},
		"failed notifications": {2, notifications},
		"resolutions":          {1, resolutions},
	} {
		left = c.statement
		assert.ErrorContains(t, c.read(), "failed to count "+count)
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
	// A name of its own for each run, so the test never drops a database it did not make.
	dbName := fmt.Sprintf("shelly_metrics_test_%d", time.Now().UnixNano())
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
	_, err = admin.Exec("CREATE DATABASE " + dbName)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE IF EXISTS " + dbName) })
	return config
}
