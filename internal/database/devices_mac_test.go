package database

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// devicesSchema lists the columns and indexes of the devices table, without the column order.
func devicesSchema(t *testing.T, cfg provider.DatabaseConfig) []string {
	t.Helper()
	var lines []string
	for _, line := range schemaOf(t, cfg) {
		if strings.HasPrefix(line, "devices.") || strings.HasPrefix(line, "index devices.") ||
			strings.Contains(line, " ON public.devices ") {
			lines = append(lines, line)
		}
	}
	require.NotEmpty(t, lines)
	return lines
}

// emptyMACDevice is a device that a server of the step before stored without a MAC, with rows that
// point to it.
var emptyMACDevice = []string{
	"INSERT INTO devices (id, ip, mac, type, name, status, settings, template_ids, overrides, desired_config, config_applied, created_at, updated_at) VALUES (3, '192.0.2.3', '', 'SHSW-1', 'by hand', 'unknown', '{}', '[]', '{}', '{}', FALSE, '2026-01-01 00:00:00', '2026-01-01 00:00:00')",
	"INSERT INTO device_configs (device_id, config, sync_status) VALUES (3, '{}', 'synced')",
	"INSERT INTO device_tags (device_id, tag, created_at) VALUES (3, 'attic', '2026-01-01 00:00:00')",
	"INSERT INTO desired_config_history (device_id, action, changed_by, created_at) VALUES (3, 'set', 'test', '2026-01-01 00:00:00')",
}

// makeStepFourDatabase builds a filled database as a server with steps 1 to 4 leaves it: the tables
// of release v0.7.0-beta.0, which has the same devices table, and what steps 2 to 4 add.
func makeStepFourDatabase(t *testing.T, cfg provider.DatabaseConfig, extra ...string) {
	t.Helper()
	makeReleaseDatabase(t, cfg)
	steps := upgradeSteps()[:4]
	steps[0].run = func(*gorm.DB, *logging.Logger) error { return nil } // the release has its tables
	db := openTarget(t, cfg)
	require.NoError(t, upgradeDatabase(db, testLogger(t), steps, time.Minute))
	execAll(t, db, extra...)
}

type devicesCount struct {
	devices, configs, tags, history, withoutMAC, emptyMAC int64
}

type deviceRows struct {
	ID                     uint
	MAC                    string `gorm:"column:mac"`
	Configs, Tags, History int
}

// eachDevice says for every device which MAC it has and which rows point to it (the sum of their
// ids, so rows that move between devices show). An empty MAC and NULL read the same.
func eachDevice(t *testing.T, cfg provider.DatabaseConfig) (rows []deviceRows) {
	t.Helper()
	require.NoError(t, openTarget(t, cfg).Raw("SELECT d.id, COALESCE(d.mac, '') AS mac, "+
		"(SELECT COALESCE(SUM(c.id), 0) FROM device_configs c WHERE c.device_id = d.id) AS configs, "+
		"(SELECT COALESCE(SUM(c.id), 0) FROM device_tags c WHERE c.device_id = d.id) AS tags, "+
		"(SELECT COALESCE(SUM(c.id), 0) FROM desired_config_history c WHERE c.device_id = d.id) AS history "+
		"FROM devices d ORDER BY d.id").Scan(&rows).Error)
	require.NotEmpty(t, rows)
	return rows
}

func countDevices(t *testing.T, cfg provider.DatabaseConfig) (count devicesCount) {
	t.Helper()
	db := openTarget(t, cfg)
	for query, into := range map[string]*int64{
		"SELECT COUNT(*) FROM devices": &count.devices,
		"SELECT COUNT(*) FROM device_configs c JOIN devices d ON d.id = c.device_id":         &count.configs,
		"SELECT COUNT(*) FROM device_tags c JOIN devices d ON d.id = c.device_id":            &count.tags,
		"SELECT COUNT(*) FROM desired_config_history c JOIN devices d ON d.id = c.device_id": &count.history,
		"SELECT COUNT(*) FROM devices WHERE mac IS NULL":                                     &count.withoutMAC,
		"SELECT COUNT(*) FROM devices WHERE mac = ''":                                        &count.emptyMAC,
	} {
		require.NoError(t, db.Raw(query).Scan(into).Error, query)
	}
	return count
}

// The upgrade lets devices be stored without a MAC (ginsys/shelly-manager#1023). An upgraded
// database has the devices table of a new one and keeps every row.
func testDevicesWithoutMACUpgrade(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		var want []string
		require.True(t, t.Run(target.name+"/new", func(t *testing.T) {
			cfg := target.open(t)
			startOnce(t, cfg)
			want = devicesSchema(t, cfg)
		}))
		if want == nil {
			continue // no such database here: the subtest was skipped
		}

		t.Run(target.name+"/release without step records", func(t *testing.T) {
			cfg := target.open(t)
			makeReleaseDatabase(t, cfg)
			execAll(t, openTarget(t, cfg), emptyMACDevice...)
			startOnce(t, cfg)

			assert.Equal(t, want, devicesSchema(t, cfg))
			assert.Equal(t, devicesCount{devices: 3, configs: 2, tags: 1, history: 1, withoutMAC: 1}, countDevices(t, cfg))
		})

		t.Run(target.name+"/step 4 with devices", func(t *testing.T) {
			cfg := target.open(t)
			makeStepFourDatabase(t, cfg)
			require.NotEqual(t, want, devicesSchema(t, cfg), "the database is upgraded already")
			startOnce(t, cfg)

			assert.Equal(t, want, devicesSchema(t, cfg))
			assert.Equal(t, devicesCount{devices: 2, configs: 1}, countDevices(t, cfg))
			assertEveryStepRecordedOnce(t, cfg)
		})

		t.Run(target.name+"/step 4 with an empty MAC", func(t *testing.T) {
			cfg := target.open(t)
			makeStepFourDatabase(t, cfg, emptyMACDevice...)
			before := countDevices(t, cfg)
			require.Equal(t, devicesCount{devices: 3, configs: 2, tags: 1, history: 1, emptyMAC: 1}, before)
			rows := eachDevice(t, cfg)
			startOnce(t, cfg)
			assert.Equal(t, rows, eachDevice(t, cfg))

			want4 := before
			want4.withoutMAC, want4.emptyMAC = 1, 0
			assert.Equal(t, want4, countDevices(t, cfg))
			assert.Equal(t, want, devicesSchema(t, cfg))
			assert.Empty(t, schemaStatement.FindAllString(startOnce(t, cfg), -1), "the second start changes the schema")
			assert.Equal(t, want4, countDevices(t, cfg))

			// An older server stores "" for a device that it adds without a MAC, or saves with an empty
			// one. It reads the same here.
			db := openTarget(t, cfg)
			require.NoError(t, db.Exec("UPDATE devices SET mac = '' WHERE id = 3").Error)
			var device Device
			require.NoError(t, db.First(&device, 3).Error)
			assert.Empty(t, device.MAC)
		})

		// A devices table that lacks the column gets it from the base schema.
		t.Run(target.name+"/devices table without a mac column", func(t *testing.T) {
			cfg := target.open(t)
			// wifi_mac: SQLite's HasColumn takes it for mac.
			execAll(t, openTarget(t, cfg), "CREATE TABLE devices (id integer PRIMARY KEY, wifi_mac text)")
			startOnce(t, cfg)

			db := openTarget(t, cfg)
			// The ids are given: the table above numbers no row on PostgreSQL.
			for id, ip := range map[uint]string{1: "192.0.2.1", 2: "192.0.2.2"} {
				require.NoError(t, db.Create(&Device{ID: id, IP: ip, LastSeen: time.Now()}).Error)
			}
		})

		// The step is cut before each statement that writes, and the next start finishes it.
		last := 0
		for write, killed := 1, true; killed; write++ {
			t.Run(fmt.Sprintf("%s/killed before write %d", target.name, write), func(t *testing.T) {
				cfg := target.open(t)
				makeStepFourDatabase(t, cfg, emptyMACDevice...)
				rows := eachDevice(t, cfg)
				if killed = wasKilled(t, upgradeChild{Config: cfg, KillWrite: write}); !killed {
					return
				}
				startOnce(t, cfg)

				assert.Equal(t, rows, eachDevice(t, cfg))
				assert.Equal(t, want, devicesSchema(t, cfg))
				assert.Equal(t, devicesCount{devices: 3, configs: 2, tags: 1, history: 1, withoutMAC: 1}, countDevices(t, cfg))
				assertEveryStepRecordedOnce(t, cfg)
			})
			if t.Failed() {
				return
			}
			if killed {
				last = write
			}
		}
		t.Logf("%s: killed before writing statements 1 to %d", target.name, last)
		assert.Greater(t, last, 1, "the statements of step 5 were not counted")
	}
}

func TestUpgrade_DevicesWithoutMAC(t *testing.T) {
	testDevicesWithoutMACUpgrade(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_DevicesWithoutMAC(t *testing.T) {
	testDevicesWithoutMACUpgrade(t, serverUpgradeTargets())
}
