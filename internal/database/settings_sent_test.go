package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ginsys/shelly-manager#1112: a database from before the step gets the column of the time of the
// last send. A device that is marked applied gets the time of the upgrade, once, without a change
// of its version; a server of the step before still starts.
func checkSettingsSentAt(t *testing.T, targets []upgradeTarget) {
	const before = 7
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			older := upgradeSteps()[:before]
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), older, time.Minute))
			db := openTarget(t, cfg)
			// Step 1 builds the current models, so the column is taken away again.
			require.NoError(t, db.Exec("ALTER TABLE devices DROP COLUMN settings_sent_at").Error)
			version := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			for i, applied := range []bool{true, false} {
				require.NoError(t, db.Exec("INSERT INTO devices (id, ip, mac, config_applied, updated_at) VALUES (?, ?, ?, ?, ?)",
					i+1, []string{"192.0.2.1", "192.0.2.2"}[i], []string{"020000000001", "020000000002"}[i], applied, version).Error)
			}

			started := time.Now()
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			assertEveryStepRecordedOnce(t, cfg)
			assert.Zero(t, recordedOldest(t, cfg), "an older server must still be able to run")

			read := func() []Device {
				var devices []Device
				require.NoError(t, openTarget(t, cfg).Order("id").Find(&devices).Error)
				require.Len(t, devices, 2)
				return devices
			}
			upgraded := read()
			require.NotNil(t, upgraded[0].SettingsSentAt, "an applied device has the time of the upgrade")
			assert.WithinDuration(t, started, *upgraded[0].SettingsSentAt, time.Minute)
			assert.Nil(t, upgraded[1].SettingsSentAt, "a device that is not applied has none")
			assert.True(t, version.Equal(upgraded[0].UpdatedAt), "the version of the record moved")

			// The step can run again: it sets a time only where there is none.
			past := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
			require.NoError(t, openTarget(t, cfg).Exec("UPDATE devices SET settings_sent_at = ? WHERE id = 1", past).Error)
			require.NoError(t, upgradeSteps()[before].run(openTarget(t, cfg), testLogger(t)))
			again := read()
			require.NotNil(t, again[0].SettingsSentAt)
			assert.True(t, past.Equal(*again[0].SettingsSentAt), "a stored time was overwritten")

			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), older, time.Minute),
				"a server of the step before must still start")
		})
	}
}

func TestUpgrade_SettingsSentAt(t *testing.T) {
	// `make test` sets the test mode, which locks a SQLite file to one server.
	t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", "")
	checkSettingsSentAt(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_SettingsSentAt(t *testing.T) {
	checkSettingsSentAt(t, serverUpgradeTargets())
}
