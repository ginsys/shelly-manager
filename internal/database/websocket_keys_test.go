package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// A database at the server list step gets the table of the live connection's keys from the next
// step. That step runs again after an interruption that left the table and no record, and keeps the
// rows.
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
			// As MySQL leaves it when the start stops after the table and before the record.
			require.NoError(t, db.Exec("DELETE FROM schema_steps WHERE number = ?", provider.ServerListStep+1).Error)

			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			used, err := UseWebSocketKey(db, "kept", 9)
			require.NoError(t, err)
			require.True(t, used)
			assertEveryStepRecordedOnce(t, cfg)
		})
	}
}

func TestUpgrade_WebSocketKeys(t *testing.T) {
	// `make test` sets the test mode, which locks a SQLite file to one server.
	t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", "")
	checkWebSocketKeyStep(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_WebSocketKeys(t *testing.T) {
	checkWebSocketKeyStep(t, serverUpgradeTargets())
}
