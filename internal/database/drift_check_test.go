package database

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// oldSchedule is a schedule as a server of the release before the one check stored it.
type oldSchedule struct {
	name, cron string
	off        bool
	lastRun    time.Duration // before now; 0 for never
	nextRun    time.Duration // from now
}

// checkRow is what the upgrade is to leave of the check.
type checkRow struct {
	name, cron string
	on         bool
}

const day = 24 * time.Hour

// monthly fires on the day of the month that is five days from now: its first time after a run 20 days
// ago is still to come, whatever day the test runs on.
var monthly = fmt.Sprintf("0 3 %d * *", time.Now().Add(5*day).Day())

var driftCheckCases = []struct {
	name      string
	schedules []oldSchedule
	want      checkRow
}{
	{name: "no schedule", want: checkRow{name: "Scheduled check", cron: "0 3 * * *"}},
	{name: "none switched on",
		schedules: []oldSchedule{{name: "off", cron: "0 1 * * *", off: true, lastRun: day}},
		want:      checkRow{name: "Scheduled check", cron: "0 3 * * *"}},
	{name: "two that ran",
		schedules: []oldSchedule{
			{name: "older", cron: "0 1 * * *", lastRun: time.Hour, nextRun: day},
			{name: "younger", cron: "0 2 * * *", lastRun: time.Hour, nextRun: day},
		},
		want: checkRow{name: "older", cron: "0 1 * * *", on: true}},
	{name: "never ran",
		schedules: []oldSchedule{{name: "waiting", cron: "0 4 * * *", nextRun: day}},
		want:      checkRow{name: "waiting", cron: "0 4 * * *"}},
	{name: "the next run was due 8 days ago",
		schedules: []oldSchedule{{name: "stopped", cron: "0 * * * *", lastRun: 8*day + time.Hour, nextRun: -8 * day}},
		want:      checkRow{name: "stopped", cron: "0 * * * *"}},
	{name: "the next run was due 6 days ago",
		schedules: []oldSchedule{{name: "down", cron: "0 * * * *", lastRun: 6 * day, nextRun: -6 * day}},
		want:      checkRow{name: "down", cron: "0 * * * *", on: true}},
	{name: "edited after the timer stopped",
		schedules: []oldSchedule{{name: "edited", cron: "0 3 * * *", lastRun: 30 * day, nextRun: day}},
		want:      checkRow{name: "edited", cron: "0 3 * * *"}},
	{name: "a long time between runs",
		schedules: []oldSchedule{{name: "monthly", cron: monthly, lastRun: 20 * day, nextRun: day}},
		want:      checkRow{name: "monthly", cron: monthly, on: true}},
	{name: "a younger one ran",
		schedules: []oldSchedule{
			{name: "older", cron: "0 1 * * *", nextRun: day},
			{name: "younger", cron: "0 2 * * *", lastRun: time.Hour, nextRun: day},
		},
		want: checkRow{name: "older", cron: "0 1 * * *", on: true}},
	{name: "only a switched-off one ran",
		schedules: []oldSchedule{
			{name: "off", cron: "0 1 * * *", off: true, lastRun: time.Hour},
			{name: "waiting", cron: "0 2 * * *", nextRun: day},
		},
		want: checkRow{name: "waiting", cron: "0 2 * * *"}},
}

// databaseBeforeTheCheck is a database as the release before the one check left it, with schedules.
func databaseBeforeTheCheck(t *testing.T, target upgradeTarget, schedules []oldSchedule) (*gorm.DB, func() *gorm.DB) {
	t.Helper()
	cfg := target.open(t)
	var before []upgradeStep
	for _, step := range upgradeSteps() {
		if step.number < 19 {
			before = append(before, step)
		}
	}
	require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), before, time.Minute))
	db := openTarget(t, cfg)
	// Step 1 builds the current models, so the column is taken away again.
	require.NoError(t, db.Migrator().DropColumn(&configuration.DriftDetectionSchedule{}, "the_check"))

	now := time.Now().UTC().Truncate(time.Second)
	for _, s := range schedules {
		values := map[string]any{"name": s.name, "cron_spec": s.cron, "enabled": !s.off,
			"revision": 0, "run_count": 0, "created_at": now, "updated_at": now}
		if s.lastRun != 0 {
			values["last_run"], values["run_count"] = now.Add(-s.lastRun), 1
		}
		if !s.off {
			values["next_run"] = now.Add(s.nextRun)
		}
		require.NoError(t, db.Table("drift_detection_schedules").Create(values).Error)
	}
	return db, func() *gorm.DB {
		require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
		return openTarget(t, cfg)
	}
}

func markedRows(t *testing.T, db *gorm.DB) []configuration.DriftDetectionSchedule {
	t.Helper()
	var rows []configuration.DriftDetectionSchedule
	require.NoError(t, db.Where("the_check = ?", true).Order("id").Find(&rows).Error)
	return rows
}

func assertCheckRow(t *testing.T, db *gorm.DB, want checkRow) {
	t.Helper()
	rows := markedRows(t, db)
	require.Len(t, rows, 1)
	got := rows[0]
	assert.Equal(t, want, checkRow{name: got.Name, cron: got.CronSpec, on: got.Enabled})
	if !want.on {
		assert.Nil(t, got.NextRun, "a check that is off has no next run")
	}
}

// ginsys/shelly-manager#1206: the upgrade leaves one row as the check, and leaves it on only where a
// timer ran a schedule of this database until shortly before.
func checkDriftCheckStep(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		for _, c := range driftCheckCases {
			t.Run(target.name+"/"+c.name, func(t *testing.T) {
				before, upgrade := databaseBeforeTheCheck(t, target, c.schedules)
				var old int64
				require.NoError(t, before.Table("drift_detection_schedules").Count(&old).Error)

				db := upgrade()
				assertCheckRow(t, db, c.want)

				var after []configuration.DriftDetectionSchedule
				require.NoError(t, db.Where("the_check = ?", false).Order("id").Find(&after).Error)
				for _, row := range after {
					for _, s := range c.schedules {
						if s.name == row.Name {
							assert.Equal(t, !s.off, row.Enabled, "%s is not the check and is left as it was", row.Name)
						}
					}
				}
				require.NotEmpty(t, markedRows(t, db))

				// The step can run again: MySQL can stop it halfway. It takes no switch back.
				require.NoError(t, db.Exec("UPDATE drift_detection_schedules SET enabled = ? WHERE the_check = ?",
					!c.want.on, true).Error)
				require.NoError(t, createDriftCheck(db, testLogger(t)))
				rows := markedRows(t, db)
				require.Len(t, rows, 1)
				assert.Equal(t, !c.want.on, rows[0].Enabled)
			})
		}
	}
}

func TestUpgrade_DriftCheck(t *testing.T) {
	// `make test` sets the test mode, which locks a SQLite file to one server.
	t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", "")
	checkDriftCheckStep(t, sqliteUpgradeTargets())
}

// An older server can delete the chosen schedule while the step runs. The step then fails, so that it
// is not recorded as done and chooses again at the next start.
func TestUpgrade_DriftCheckChosenScheduleDeleted(t *testing.T) {
	t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", "")
	db, _ := databaseBeforeTheCheck(t, sqliteUpgradeTargets()[0],
		[]oldSchedule{{name: "gone", cron: "0 1 * * *", lastRun: time.Hour, nextRun: day}})
	require.NoError(t, db.Migrator().AddColumn(&configuration.DriftDetectionSchedule{}, "TheCheck"))
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:delete-first", func(tx *gorm.DB) {
		require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Exec("DELETE FROM drift_detection_schedules").Error)
	}))

	assert.ErrorContains(t, createDriftCheck(db, testLogger(t)), "deleted during the upgrade")
}

func TestUpgradeProviders_DriftCheck(t *testing.T) {
	checkDriftCheckStep(t, serverUpgradeTargets())
}

// An older backup is upgraded before it is put back, so its schedules end as at an upgrade.
func TestPutBack_ABackupFromBeforeTheCheck(t *testing.T) {
	for _, c := range driftCheckCases {
		t.Run(c.name, func(t *testing.T) {
			source := sqliteConfig(t)
			file := upgradeTarget{name: "file", open: func(*testing.T) provider.DatabaseConfig { return source }}
			old, _ := databaseBeforeTheCheck(t, file, c.schedules)
			require.NoError(t, old.Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error)
			live := openServer(t, sqliteConfig(t)).GetDB()

			require.NoError(t, PutBack(context.Background(), live, openBackup(t, source.DSN)))

			assertCheckRow(t, live, c.want)
		})
	}
}
