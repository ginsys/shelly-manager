package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ginsys/shelly-manager#1127: a database from before the step gets the columns of the host name and
// the description, empty, so no device there counts as named by a search. A server of the step
// before still starts.
func checkHostnameColumns(t *testing.T, targets []upgradeTarget) {
	columns := []string{"hostname", "first_hostname", "search_name", "description"}
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			older := upgradeSteps()[:13]
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), older, time.Minute))
			db := openTarget(t, cfg)
			// Step 1 builds the current models, so the columns are taken away again.
			for _, column := range columns {
				if db.Migrator().HasColumn(&Device{}, column) {
					require.NoError(t, db.Exec("ALTER TABLE devices DROP COLUMN "+column).Error)
				}
			}
			version := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			require.NoError(t, db.Exec("INSERT INTO devices (id, ip, mac, name, updated_at) VALUES (1, ?, ?, ?, ?)",
				"192.0.2.1", "020000000001", "porch", version).Error)

			for range 2 { // the step can run again
				require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			}
			assertEveryStepRecordedOnce(t, cfg)
			assert.Zero(t, recordedOldest(t, cfg), "an older server must still be able to run")

			for _, column := range columns {
				require.True(t, openTarget(t, cfg).Migrator().HasColumn(&Device{}, column), column)
				var value string
				require.NoError(t, openTarget(t, cfg).Raw("SELECT "+column+" FROM devices WHERE id = 1").Scan(&value).Error)
				assert.Empty(t, value, column)
			}
			var device Device
			require.NoError(t, openTarget(t, cfg).Take(&device, 1).Error)
			assert.Equal(t, "porch", device.Name)
			assert.True(t, version.Equal(device.UpdatedAt), "the version of the record moved")

			// An older server that still runs adds a device and names none of the new columns.
			require.NoError(t, openTarget(t, cfg).Exec("INSERT INTO devices (id, ip, mac, name, updated_at) VALUES (2, ?, ?, ?, ?)",
				"192.0.2.2", "020000000002", "shed", version).Error)
			var added Device
			require.NoError(t, openTarget(t, cfg).Take(&added, 2).Error)
			assert.Empty(t, added.Hostname+added.FirstHostname+added.SearchName+added.Description)

			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), older, time.Minute),
				"a server of the step before must still start")
		})
	}
}

func TestUpgrade_DeviceHostname(t *testing.T) {
	// `make test` sets the test mode, which locks a SQLite file to one server.
	t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", "")
	checkHostnameColumns(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_DeviceHostname(t *testing.T) {
	checkHostnameColumns(t, serverUpgradeTargets())
}
