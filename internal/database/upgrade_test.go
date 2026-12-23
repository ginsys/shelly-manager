package database

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/notification"
)

// upgradeTarget is one kind of database an upgrade test runs on. Each call of open gives an empty one.
type upgradeTarget struct {
	name      string
	legacyDDL string
	open      func(t *testing.T) provider.DatabaseConfig
}

func sqliteUpgradeTargets() []upgradeTarget {
	return []upgradeTarget{{
		name:      "sqlite",
		legacyDDL: legacyConfigTemplatesDDL,
		open: func(t *testing.T) provider.DatabaseConfig {
			return provider.DatabaseConfig{Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "shelly.db"), LogLevel: "info"}
		},
	}}
}

func serverUpgradeTargets() []upgradeTarget {
	target := func(name, legacyDDL string, setup func(t *testing.T) providerFixture) upgradeTarget {
		return upgradeTarget{name: name, legacyDDL: legacyDDL, open: func(t *testing.T) provider.DatabaseConfig {
			cfg := setup(t).config
			cfg.LogLevel = "info"
			return cfg
		}}
	}
	return []upgradeTarget{
		target("postgresql", pgLegacyDDL, setupPostgreSQLFixture),
		target("mysql", mysqlLegacyDDL, setupMySQLFixture),
	}
}

func openTarget(t *testing.T, cfg provider.DatabaseConfig) *gorm.DB {
	t.Helper()
	cfg.LogLevel = "silent"
	return openProviderDB(t, providerFixture{config: cfg})
}

// releaseModels are the models release v0.7.0-beta.0 migrates, in its two places. A database made
// from them stands for one from before the upgrade steps. The list is written out: it must not follow
// the code.
func releaseModels() []interface{} {
	return []interface{}{
		&Device{}, &DiscoveredDevice{}, &ExportHistory{}, &ImportHistory{},
		&notification.NotificationChannel{}, &notification.NotificationRule{},
		&notification.NotificationHistory{}, &notification.NotificationTemplate{},
		&configuration.ResolutionPolicy{}, &configuration.ResolutionRequest{},
		&configuration.ResolutionHistory{}, &configuration.ResolutionSchedule{},
		&configuration.ResolutionMetrics{}, &configuration.DriftDetectionSchedule{},
		&configuration.DriftDetectionRun{}, &configuration.DriftScheduleDevice{},
		&configuration.ConfigTemplate{}, &configuration.DbDeviceTag{}, &configuration.DesiredConfigHistory{},
		&ProvisionerAgent{}, &ProvisioningTask{},
		&configuration.DeviceConfig{}, &configuration.ConfigHistory{},
		&configuration.DriftReport{}, &configuration.DriftTrend{},
	}
}

// makeReleaseDatabase builds a filled database as the last release leaves it.
func makeReleaseDatabase(t *testing.T, cfg provider.DatabaseConfig) {
	t.Helper()
	db := openTarget(t, cfg)
	require.NoError(t, db.AutoMigrate(releaseModels()...))
	require.NoError(t, useBinaryCollationMySQL(db))
	now := time.Now() // MySQL refuses the zero time
	require.NoError(t, db.Create(&Device{IP: "192.0.2.1", MAC: "AA0000000001", Type: "SHSW-1", Name: "kitchen", LastSeen: now}).Error)
	require.NoError(t, db.Create(&configuration.ConfigTemplate{Name: "wildcard", Scope: "global", DeviceType: "all", Config: []byte(`{}`)}).Error)
	require.NoError(t, db.Create(&configuration.DeviceConfig{DeviceID: 1, Config: []byte(`{}`), SyncStatus: "synced"}).Error)
	require.NoError(t, db.Create(&ProvisionerAgent{AgentID: "Alpha", TokenHash: "hash-one", Hostname: "pi", LastSeen: now, RegisteredAt: now}).Error)
}

func assertReleaseRowsKept(t *testing.T, cfg provider.DatabaseConfig) {
	t.Helper()
	db := openTarget(t, cfg)
	for _, table := range []string{"devices", "config_templates", "device_configs", provisionerAgentsTable} {
		var rows int64
		require.NoError(t, db.Table(table).Count(&rows).Error)
		assert.EqualValues(t, 1, rows, "rows in %s", table)
	}
}

func assertEveryStepRecordedOnce(t *testing.T, cfg provider.DatabaseConfig) {
	t.Helper()
	var numbers []int
	require.NoError(t, openTarget(t, cfg).Raw("SELECT number FROM schema_steps ORDER BY number").Scan(&numbers).Error)
	assert.Equal(t, []int{1}, numbers)
}

// A failure anywhere in the upgrade stops the start: here a view holds the name of a table that
// the configuration service needs.
func TestUpgrade_FailureInEitherSchemaPlaceStopsTheStart(t *testing.T) {
	cfg := sqliteUpgradeTargets()[0].open(t)
	require.NoError(t, openTarget(t, cfg).Exec("CREATE VIEW drift_reports AS SELECT 1 AS id").Error)

	manager, err := NewManagerWithLogger(cfg, testLogger(t))
	if manager != nil {
		_ = manager.Close()
	}
	require.Error(t, err)
}

func testServersStartTogether(t *testing.T, targets []upgradeTarget) {
	const servers = 4
	for _, target := range targets {
		t.Run(target.name+"/empty", func(t *testing.T) {
			cfg := target.open(t)
			startTogether(t, cfg, servers)
			assertEveryStepRecordedOnce(t, cfg)
		})
		t.Run(target.name+"/old", func(t *testing.T) {
			cfg := target.open(t)
			execAll(t, openTarget(t, cfg), target.legacyDDL,
				insertLegacyTemplate("wildcard", "all", `{}`),
				insertLegacyTemplate("concrete", "SHSW-1", `{}`))
			startTogether(t, cfg, servers)
			assertEveryStepRecordedOnce(t, cfg)

			var scopes []string
			require.NoError(t, openTarget(t, cfg).Raw("SELECT scope FROM config_templates ORDER BY name").Scan(&scopes).Error)
			assert.Equal(t, []string{"device_type", "global"}, scopes)
		})
	}
}

func TestUpgrade_ServersStartTogether(t *testing.T) {
	testServersStartTogether(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_ServersStartTogether(t *testing.T) {
	testServersStartTogether(t, serverUpgradeTargets())
}

// The first start on a database of the last release changes no existing table, and a start on an
// up-to-date database changes no schema at all.
func testOldAndUpToDateDatabase(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name+"/empty", func(t *testing.T) {
			// The control of the two assertions below: a start that does create tables says so.
			assert.NotEmpty(t, schemaStatement.FindAllString(startOnce(t, target.open(t)), -1))
		})
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			makeReleaseDatabase(t, cfg)

			for _, statement := range schemaStatement.FindAllString(startOnce(t, cfg), -1) {
				assert.Contains(t, statement, "schema_steps", "the first start changes an existing table")
			}
			assertReleaseRowsKept(t, cfg)
			assert.Empty(t, schemaStatement.FindAllString(startOnce(t, cfg), -1), "the second start changes the schema")
			assertEveryStepRecordedOnce(t, cfg)
		})
	}
}

func TestUpgrade_OldAndUpToDateDatabase(t *testing.T) {
	testOldAndUpToDateDatabase(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_OldAndUpToDateDatabase(t *testing.T) {
	testOldAndUpToDateDatabase(t, serverUpgradeTargets())
}
