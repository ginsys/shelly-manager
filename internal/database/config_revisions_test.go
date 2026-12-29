package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
)

// ginsys/shelly-manager#1163: a database from before step 13 gains config_templates.revision and
// devices.overrides_revision without moving updated_at or dropping existing rows; the step is
// idempotent and a server of step 12 still starts.
func checkConfigRevisions(t *testing.T, targets []upgradeTarget) {
	const before = 12
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			older := upgradeSteps()[:before]
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), older, time.Minute))
			db := openTarget(t, cfg)
			// Step 1 builds the current models, so remove the new columns to simulate a step-12 DB.
			require.NoError(t, db.Exec("ALTER TABLE config_templates DROP COLUMN revision").Error)
			require.NoError(t, db.Exec("ALTER TABLE devices DROP COLUMN overrides_revision").Error)
			version := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			require.NoError(t, db.Exec(
				"INSERT INTO config_templates (id, name, scope, config, created_at, updated_at) VALUES (1, 'shared', 'global', '{}', ?, ?)",
				version, version).Error)
			require.NoError(t, db.Exec(
				"INSERT INTO devices (id, ip, mac, overrides, created_at, updated_at) VALUES (1, '192.0.2.1', '020000000001', '{}', ?, ?)",
				version, version).Error)

			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			assertEveryStepRecordedOnce(t, cfg)
			assert.Zero(t, recordedOldest(t, cfg), "an older server must still be able to run")

			var tmpl configuration.ConfigTemplate
			require.NoError(t, openTarget(t, cfg).First(&tmpl, 1).Error)
			assert.Equal(t, 0, tmpl.Revision)
			assert.True(t, version.Equal(tmpl.UpdatedAt), "template updated_at must not move")

			var dev Device
			require.NoError(t, openTarget(t, cfg).First(&dev, 1).Error)
			assert.Equal(t, 0, dev.OverridesRevision)
			assert.True(t, version.Equal(dev.UpdatedAt), "device updated_at must not move")

			// The step can run again cleanly after revisions have advanced.
			require.NoError(t, openTarget(t, cfg).Exec("UPDATE config_templates SET revision = 4 WHERE id = 1").Error)
			require.NoError(t, openTarget(t, cfg).Exec("UPDATE devices SET overrides_revision = 7 WHERE id = 1").Error)
			require.NoError(t, upgradeSteps()[before].run(openTarget(t, cfg), testLogger(t)))

			require.NoError(t, openTarget(t, cfg).First(&tmpl, 1).Error)
			assert.Equal(t, 4, tmpl.Revision, "re-running the step must keep existing revision")
			require.NoError(t, openTarget(t, cfg).First(&dev, 1).Error)
			assert.Equal(t, 7, dev.OverridesRevision, "re-running the step must keep existing overrides_revision")

			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), older, time.Minute),
				"a server of the step before must still start")
		})
	}
}

func TestUpgrade_ConfigRevisions(t *testing.T) {
	t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", "")
	checkConfigRevisions(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_ConfigRevisions(t *testing.T) {
	checkConfigRevisions(t, serverUpgradeTargets())
}
