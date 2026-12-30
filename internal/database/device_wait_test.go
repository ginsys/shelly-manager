package database

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A database from before step 18 gets the table of the waits at its next start
// (ginsys/shelly-manager#1221).
func testDeviceWaitStep(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			db := openServer(t, cfg).GetDB()
			require.NoError(t, db.Migrator().DropTable(&DeviceWait{}))
			require.NoError(t, db.Exec("DELETE FROM schema_steps WHERE number = 18").Error)

			again := openServer(t, cfg).GetDB()

			assert.True(t, again.Migrator().HasTable(&DeviceWait{}))
		})
	}
}

func TestUpgrade_DeviceWaitStep(t *testing.T) {
	testDeviceWaitStep(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_DeviceWaitStep(t *testing.T) {
	testDeviceWaitStep(t, serverUpgradeTargets())
}
