package database

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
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

// releaseRows are a filled database of release v0.7.0-beta.0, one statement for all providers.
var releaseRows = []string{
	// The ids are given: the MySQL schema file starts its counter above 1.
	"INSERT INTO devices (id, ip, mac, type, name, status, settings, template_ids, overrides, desired_config, config_applied, created_at, updated_at) VALUES (1, '192.0.2.1','AA0000000001', 'SHSW-1', 'kitchen', 'online', '{}', '[]', '{}', '{}', FALSE, '2026-01-01 00:00:00', '2026-01-01 00:00:00')",
	"INSERT INTO devices (id, ip, mac, type, name, status, settings, template_ids, overrides, desired_config, config_applied, created_at, updated_at) VALUES (2, '192.0.2.2','AA0000000002', 'SHPLG-S', 'plug', 'offline', '{}', '[]', '{}', '{}', FALSE, '2026-01-01 00:00:00', '2026-01-01 00:00:00')",
	"INSERT INTO config_templates (name, scope, device_type, generation, config, is_default) VALUES ('wildcard', 'global', 'all', 0, '{}', FALSE)",
	"INSERT INTO device_configs (device_id, config, sync_status) VALUES (1, '{}', 'synced')",
	"INSERT INTO provisioner_agents (agent_id, token_hash, hostname, status, capabilities, metadata) VALUES ('Alpha', 'hash-one', 'pi', 'online', '[]', '{}')",
}

// makeReleaseDatabase builds a filled database as release v0.7.0-beta.0 leaves it, from the schema
// that release itself made (testdata, rows left out). It does not follow the models.
func makeReleaseDatabase(t *testing.T, cfg provider.DatabaseConfig) {
	t.Helper()
	schema, err := os.ReadFile(fmt.Sprintf("testdata/release-v0.7.0-beta.0-%s.sql", cfg.Provider))
	require.NoError(t, err)
	statements := strings.Split(strings.TrimSpace(string(schema)), ";\n")
	if cfg.Provider == "mysql" {
		// The dump names tables in their own order, so references are not checked while it loads.
		statements = append([]string{"SET FOREIGN_KEY_CHECKS = 0"}, append(statements, "SET FOREIGN_KEY_CHECKS = 1")...)
	}
	require.NoError(t, openTarget(t, cfg).Connection(func(conn *gorm.DB) error {
		execAll(t, conn.Session(&gorm.Session{NewDB: true}), append(statements, releaseRows...)...)
		return nil
	}))
}

func assertReleaseRowsKept(t *testing.T, cfg provider.DatabaseConfig) {
	t.Helper()
	db := openTarget(t, cfg)
	for table, want := range map[string]int64{"devices": 2, "config_templates": 1, "device_configs": 1, provisionerAgentsTable: 1} {
		var rows int64
		require.NoError(t, db.Table(table).Count(&rows).Error)
		assert.Equal(t, want, rows, "rows in %s", table)
	}
	var owner string
	require.NoError(t, db.Raw("SELECT d.mac FROM device_configs c JOIN devices d ON d.id = c.device_id").Scan(&owner).Error)
	assert.Equal(t, "AA0000000001", owner, "the configuration lost its device")
}

func assertEveryStepRecordedOnce(t *testing.T, cfg provider.DatabaseConfig) {
	t.Helper()
	var numbers []int
	require.NoError(t, openTarget(t, cfg).Raw("SELECT number FROM schema_steps ORDER BY number").Scan(&numbers).Error)
	assert.Equal(t, stepNumbers(), numbers)
}

// stepNumbers are the numbers of the steps of this build.
func stepNumbers() []int {
	var numbers []int
	for _, step := range upgradeSteps() {
		numbers = append(numbers, step.number)
	}
	return numbers
}

// nextStep is the first number this build does not use, for the steps a test adds.
func nextStep() int {
	numbers := stepNumbers()
	return numbers[len(numbers)-1] + 1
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

// macColumnStatements are what step 1 and step 5 run on an existing devices table, so that devices
// without a MAC can be stored (devices_mac.go). They touch that column and its index only.
const macColumnStatements = "idx_devices_mac|ALTER TABLE devices " +
	"(ADD COLUMN mac_new|DROP COLUMN mac|RENAME COLUMN mac_new|MODIFY mac|ALTER COLUMN mac DROP NOT NULL)"

// The first start on a database of the last release changes no existing table but devices, where it
// changes the mac column and adds columns, and the drift schedules, which gain the_check. On MySQL it
// also widens the sealed columns, and each keeps what it holds. A start on an up-to-date database
// changes no schema at all.
func testOldAndUpToDateDatabase(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name+"/empty", func(t *testing.T) {
			// The control of the two assertions below: a start that does create tables says so.
			assert.NotEmpty(t, schemaStatement.FindAllString(startOnce(t, target.open(t)), -1))
		})
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			makeReleaseDatabase(t, cfg)
			if cfg.Provider == "mysql" {
				require.NoError(t, openTarget(t, cfg).Exec("ALTER TABLE devices MODIFY settings TEXT COLLATE utf8mb4_bin").Error)
			}

			for _, statement := range schemaStatement.FindAllString(startOnce(t, cfg), -1) {
				if strings.HasPrefix(statement, "SHOW ") {
					continue // a read
				}
				assert.Regexp(t, "schema_steps|export_contents|server_requirement|running_servers|websocket_keys|device_searches|"+
					"base_templates|provisioning_session|search_schedules|device_waits|encryption_key|page_settings|ALTER TABLE \\W+devices\\W+ADD\\W+(settings_sent_at|hostname|first_hostname|search_name|description)\\W|"+
					"ALTER TABLE \\W+drift_detection_schedules\\W+ADD\\W+the_check\\W|ALTER TABLE `\\w+` MODIFY `\\w+` longtext|"+macColumnStatements,
					statement, "the first start changes an existing table")
			}
			if cfg.Provider == "mysql" {
				var kept string
				require.NoError(t, openTarget(t, cfg).Raw("SELECT CONCAT_WS('|', column_type, collation_name) FROM information_schema.columns "+
					"WHERE table_schema = DATABASE() AND table_name = 'devices' AND column_name = 'settings'").Row().Scan(&kept))
				assert.Equal(t, "longtext|utf8mb4_bin", kept)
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
