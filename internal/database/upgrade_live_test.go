package database

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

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
// PostgreSQL gives the step up first. MySQL makes the server's write the victim of a deadlock. That
// is why no step alters a table on MySQL yet; pull request 2 of ginsys/shelly-manager#955 makes the
// server repeat such a transaction and turns the MySQL case into "no error".
func TestUpgradeProviders_ReadThenWriteWhileAStepAlters(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			makeReleaseDatabase(t, cfg)
			server, watch := openTarget(t, cfg), openTarget(t, cfg)

			ctx := context.Background()
			sqlDB, err := server.DB()
			require.NoError(t, err)
			tx, err := sqlDB.BeginTx(ctx, &sql.TxOptions{})
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			var name string
			require.NoError(t, tx.QueryRowContext(ctx, "SELECT name FROM devices WHERE mac = 'AA0000000001'").Scan(&name))

			done := make(chan error, 1)
			go func() {
				done <- upgradeDatabase(openTarget(t, cfg), testLogger(t), append(upgradeSteps(), addColumnStep), time.Minute)
			}()

			waiting := "SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE 'ALTER TABLE devices%'"
			if target.name == "mysql" {
				waiting = "SELECT COUNT(*) FROM information_schema.processlist WHERE db = DATABASE() AND state = 'Waiting for table metadata lock' AND info LIKE 'ALTER TABLE devices%'"
			}
			require.Eventually(t, func() bool {
				var blocked int64
				return watch.Raw(waiting).Scan(&blocked).Error == nil && blocked > 0
			}, 30*time.Second, 5*time.Millisecond, "the step never waited for the table")

			started := time.Now()
			_, writeErr := tx.ExecContext(ctx, "UPDATE devices SET name = 'x' WHERE mac = 'AA0000000001'")
			if writeErr == nil {
				writeErr = tx.Commit()
			}
			t.Logf("MEASURED %s: the server's write returned %v after %s", target.name, writeErr, time.Since(started))
			assert.Less(t, time.Since(started), requestBound)
			if target.name == "mysql" {
				var myErr *mysqldriver.MySQLError
				require.True(t, errors.As(writeErr, &myErr), "got %v", writeErr)
				assert.EqualValues(t, 1213, myErr.Number)
			} else {
				assert.NoError(t, writeErr)
			}
			_ = tx.Rollback()
			require.NoError(t, <-done)
		})
	}
}
