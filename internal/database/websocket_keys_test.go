package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// A database at the server list step gets the table of the live connection's keys from the next
// step; a second start changes nothing and keeps the rows.
func checkWebSocketKeyStep(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			before := upgradeSteps()[:provider.ServerListStep]
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), before, time.Minute))
			// Step 1 builds the current models, so the table is taken away again.
			db := openTarget(t, cfg)
			require.NoError(t, db.Migrator().DropTable("websocket_keys"))

			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			require.True(t, db.Migrator().HasTable("websocket_keys"))
			require.NoError(t, AddWebSocketKey(db, "kept", 10))

			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			used, err := UseWebSocketKey(db, "kept", 9)
			require.NoError(t, err)
			require.True(t, used)
			assertEveryStepRecordedOnce(t, cfg)
		})
	}
}

func TestUpgrade_WebSocketKeys(t *testing.T) {
	checkWebSocketKeyStep(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_WebSocketKeys(t *testing.T) {
	checkWebSocketKeyStep(t, serverUpgradeTargets())
}
