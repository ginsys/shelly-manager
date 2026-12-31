package database

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// addColumnStep needs an exclusive lock on devices for a moment.
var addColumnStep = upgradeStep{number: nextStep(), name: "probe column", run: func(db *gorm.DB, _ *logging.Logger) error {
	if db.Migrator().HasColumn(&Device{}, "probe") {
		return nil
	}
	return db.Exec("ALTER TABLE devices ADD COLUMN probe integer").Error
}}

const requestBound = 3 * time.Second

// A second connection stands for a running server: it reads and writes the whole time, and a long
// transaction of it keeps the step waiting for its table lock.
func TestUpgradeProviders_RunningServerIsNotInterrupted(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			makeReleaseDatabase(t, cfg)
			server := openTarget(t, cfg)

			holder := server.Begin()
			var name string
			require.NoError(t, holder.Raw("SELECT name FROM devices WHERE mac = 'AA0000000001'").Scan(&name).Error)

			stop := make(chan struct{})
			var requests sync.WaitGroup
			var longest time.Duration
			var count int
			requests.Add(1)
			go func() {
				defer requests.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					started := time.Now()
					var devices int64
					assert.NoError(t, server.Table("devices").Count(&devices).Error)
					assert.NoError(t, server.Exec("UPDATE config_templates SET description = 'x' WHERE name = 'wildcard'").Error)
					assert.NoError(t, server.Exec("UPDATE devices SET firmware = 'x' WHERE mac = 'AA0000000002'").Error)
					longest = max(longest, time.Since(started))
					count++
					time.Sleep(20 * time.Millisecond)
				}
			}()

			done := make(chan error, 1)
			go func() {
				done <- upgradeDatabase(openTarget(t, cfg), testLogger(t), append(upgradeSteps(), addColumnStep), time.Minute)
			}()

			select {
			case err := <-done:
				t.Fatalf("the upgrade did not wait for the open transaction: %v", err)
			case <-time.After(4 * time.Second):
			}
			require.NoError(t, holder.Commit().Error)
			require.NoError(t, <-done)
			close(stop)
			requests.Wait()

			t.Logf("%s: %d requests, longest %s", target.name, count, longest)
			assert.Greater(t, count, 10)
			assert.Less(t, longest, requestBound)
			assert.True(t, server.Migrator().HasColumn(&Device{}, "probe"))
		})
	}
}

// A transaction of a running server reads a table and writes it while a step waits to alter it.
// PostgreSQL gives the step up first, so the transaction runs once. MySQL ends it with a deadlock
// error and it is repeated, so the server sees no error on either.
func TestUpgradeProviders_ReadThenWriteWhileAStepAlters(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			makeReleaseDatabase(t, cfg)
			server, watch := openTarget(t, cfg), openTarget(t, cfg)

			waiting := "SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE 'ALTER TABLE devices%'"
			if target.name == "mysql" {
				waiting = "SELECT COUNT(*) FROM information_schema.processlist WHERE db = DATABASE() AND state = 'Waiting for table metadata lock' AND info LIKE 'ALTER TABLE devices%'"
			}
			done := make(chan error, 1)
			runs := 0
			started := time.Now()
			err := provider.RepeatTransaction(server, func(tx *gorm.DB) error {
				runs++
				var name string
				if err := tx.Raw("SELECT name FROM devices WHERE mac = 'AA0000000001'").Scan(&name).Error; err != nil {
					return err
				}
				if runs == 1 {
					go func() {
						done <- upgradeDatabase(openTarget(t, cfg), testLogger(t), append(upgradeSteps(), addColumnStep), time.Minute)
					}()
					require.Eventually(t, func() bool {
						var blocked int64
						return watch.Raw(waiting).Scan(&blocked).Error == nil && blocked > 0
					}, 30*time.Second, 5*time.Millisecond, "the step never waited for the table")
					started = time.Now()
				}
				return tx.Exec("UPDATE devices SET name = 'x' WHERE mac = 'AA0000000001'").Error
			})
			require.NoError(t, err)
			assert.Less(t, time.Since(started), requestBound)
			if target.name == "mysql" {
				// Run again after the database ended it; how often depends on the database.
				assert.GreaterOrEqual(t, runs, 2, "runs of the server's transaction")
			} else {
				assert.Equal(t, 1, runs, "runs of the server's transaction")
			}
			require.NoError(t, <-done)
		})
	}
}
