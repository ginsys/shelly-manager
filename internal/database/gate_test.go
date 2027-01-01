package database

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

func recordedOldest(t *testing.T, cfg provider.DatabaseConfig) int {
	t.Helper()
	var step int
	require.NoError(t, openTarget(t, cfg).Raw("SELECT oldest_step FROM server_requirement WHERE id = 1").Scan(&step).Error)
	return step
}

// needsOf is the step an older server must know once step number ran; 0 where it goes on. The key
// step keeps older servers out, so the record of a whole upgrade does not say this of another step.
func needsOf(t *testing.T, number int) int {
	t.Helper()
	for _, step := range upgradeSteps() {
		if step.number == number {
			return step.needs
		}
	}
	require.FailNow(t, "no such upgrade step", "%d", number)
	return 0
}

// A step that needs a newer server than one that runs changes nothing until that server is gone.
func TestUpgradeProviders_AnOldServerHoldsBackAStep(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name+"/runs", func(t *testing.T) {
			ShortServerTimes(t)
			cfg := target.open(t)
			old := openServer(t, cfg)
			AddStep(t, highestStep()+1, createProbeTable)

			path := filepath.Join(t.TempDir(), "upgrade.log")
			logger, err := logging.New(logging.Config{Level: "info", Format: "json", Output: path})
			require.NoError(t, err)
			err = upgradeDatabase(openTarget(t, knowing(cfg, highestStep())), logger, upgradeSteps(), 4*time.Second)
			require.Error(t, err, "the start went past a running server of an earlier step")
			assert.False(t, openTarget(t, cfg).Migrator().HasTable("probe_step"))
			assert.Equal(t, keyStep, recordedOldest(t, cfg), "the step that waits recorded nothing")
			assert.NoError(t, old.Ready(context.Background()))
			host, err := os.Hostname()
			require.NoError(t, err)
			logged, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Contains(t, string(logged), host, "the log does not name the server that holds the step back")

			started := make(chan error, 1)
			go func() {
				manager, err := NewManagerWithLogger(cfg, testLogger(t))
				if manager != nil {
					err = manager.Close()
				}
				started <- err
			}()
			select {
			case err := <-started:
				t.Fatalf("the start finished beside the old server: %v", err)
			case <-time.After(2 * serverGoneAfter):
			}
			require.NoError(t, old.Close())
			select {
			case err := <-started:
				require.NoError(t, err)
			case <-time.After(time.Minute):
				t.Fatal("the start did not finish after the old server stopped")
			}
			assert.True(t, openTarget(t, cfg).Migrator().HasTable("probe_step"))
			assert.Equal(t, highestStep(), recordedOldest(t, cfg))
		})

		t.Run(target.name+"/meets the needs", func(t *testing.T) {
			ShortServerTimes(t)
			cfg := target.open(t)
			// A step above the recorded need, for the old server to know and the next one to ask for.
			AddStep(t, 0, func(*gorm.DB) error { return nil })
			old := openServer(t, cfg)
			kept := connection(t, knowing(cfg, highestStep()))
			needs := highestStep()
			AddStep(t, needs, createProbeTable)

			openServer(t, cfg)

			assert.Equal(t, needs, recordedOldest(t, cfg))
			assert.NoError(t, execOn(kept, "SELECT 1"), "a connection of a server that is new enough was ended")
			assert.NoError(t, old.Ready(context.Background()))
		})
	}
}

// The step that shuts out older servers ends only their connections: not those to a MySQL database
// whose name differs only in case, and not those of a PostgreSQL program whose tag holds no step.
func TestUpgradeProviders_OnlyOlderServersAreEnded(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			startedAndGone(t, cfg)
			other := cfg
			if target.name == "mysql" {
				var folded int
				require.NoError(t, openTarget(t, cfg).Raw("SELECT @@lower_case_table_names").Scan(&folded).Error)
				if folded != 0 {
					t.Skip("this MySQL takes names without their case, so it has no two such databases")
				}
				const name = "Shelly_Migration_Test"
				execAll(t, openTarget(t, cfg), "DROP DATABASE IF EXISTS "+name, "CREATE DATABASE "+name)
				t.Cleanup(func() { openTarget(t, cfg).Exec("DROP DATABASE IF EXISTS " + name) })
				other.DSN = strings.Replace(cfg.DSN, "/shelly_migration_test?", "/"+name+"?", 1)
				require.NotEqual(t, cfg.DSN, other.DSN, "control: the other database")
				other = knowing(other, provider.ServerListStep)
			} else {
				other.Options = maps.Clone(cfg.Options)
				other.Options["application_name"] = provider.ServerTagPrefix + "x"
			}
			theirs := connection(t, other)
			require.NoError(t, execOn(theirs, "SELECT 1"))

			AddStep(t, highestStep()+1, createProbeTable)
			require.NoError(t, upgradeDatabase(openTarget(t, knowing(cfg, highestStep())), testLogger(t), upgradeSteps(), time.Minute))
			assert.NoError(t, execOn(theirs, "SELECT 1"), "a connection of another database or program was ended")
		})
	}
}

// startedAndGone is a server that ran and stopped long enough ago that its row no longer counts.
func startedAndGone(t *testing.T, cfg provider.DatabaseConfig) {
	t.Helper()
	startOnce(t, cfg)
	require.NoError(t, openTarget(t, cfg).Exec("DELETE FROM running_servers").Error)
}

func TestUpgradeProviders_KilledAtTheOldestStep(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		for _, point := range []string{"before oldest step", "inside oldest step", "after oldest step"} {
			t.Run(target.name+"/"+point, func(t *testing.T) {
				cfg := target.open(t)
				startedAndGone(t, cfg)
				needs := highestStep() + 1
				killedStart(t, upgradeChild{Config: cfg, KillAt: point, Needs: needs})
				assert.False(t, openTarget(t, cfg).Migrator().HasTable("probe_step"))

				cmd, out := upgradeCommand(t, upgradeChild{Config: cfg, Needs: needs})
				require.NoError(t, cmd.Run(), "%s", lastLines(out.String()))
				assert.True(t, openTarget(t, cfg).Migrator().HasTable("probe_step"))
				assert.Equal(t, needs, recordedOldest(t, cfg))
			})
		}

		// The killed server had recorded the oldest step and not yet ended the old connections.
		t.Run(target.name+"/an old connection writes", func(t *testing.T) {
			cfg := target.open(t)
			startedAndGone(t, cfg)
			old := connection(t, knowing(cfg, highestStep()))
			require.NoError(t, execOn(old, "BEGIN"))
			require.NoError(t, execOn(old, releaseRows[0]))
			killedStart(t, upgradeChild{Config: cfg, KillAt: "after oldest step", Needs: highestStep() + 1})

			ran := false
			AddStep(t, highestStep()+1, func(db *gorm.DB) error {
				ran = true
				assert.Error(t, execOn(old, "SELECT 1"), "the step ran beside an old connection")
				return createProbeTable(db)
			})
			require.NoError(t, upgradeDatabase(openTarget(t, knowing(cfg, highestStep())), testLogger(t), upgradeSteps(), time.Minute))
			require.True(t, ran)
			assert.Error(t, execOn(old, "COMMIT"))
			var devices int64
			require.NoError(t, openTarget(t, cfg).Table("devices").Count(&devices).Error)
			assert.Zero(t, devices, "the old connection wrote")
		})
	}
}

// A renewal that commits while a step waits for the requirement is seen by that step, also where a
// PostgreSQL is configured for repeatable read; MySQL is so by default.
func TestUpgradeProviders_ARenewalWhileTheNeedWaitsIsSeen(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			startedAndGone(t, cfg)
			share := " LOCK IN SHARE MODE"
			waiting := "SELECT COUNT(*) FROM information_schema.processlist WHERE DB = DATABASE() AND INFO LIKE '%FOR UPDATE'"
			if cfg.Provider == "postgresql" {
				share = " FOR SHARE"
				waiting = "SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'"
				db := openTarget(t, cfg)
				var name, isolation string
				require.NoError(t, db.Raw("SELECT current_database()").Scan(&name).Error)
				execAll(t, db, `ALTER DATABASE "`+name+`" SET default_transaction_isolation = 'repeatable read'`)
				require.NoError(t, openTarget(t, cfg).Raw("SHOW transaction_isolation").Scan(&isolation).Error)
				require.Equal(t, "repeatable read", isolation, "control: the database default")
			}

			renewal := connection(t, cfg)
			require.NoError(t, execOn(renewal, "BEGIN"))
			require.NoError(t, execOn(renewal, "SELECT oldest_step FROM server_requirement WHERE id = 1"+share))
			require.NoError(t, execOn(renewal, fmt.Sprintf("INSERT INTO running_servers (id, step, version, host, renewed_at) "+
				"VALUES ('late', %d, 'late', 'late', %s)", highestStep(), databaseNow(openTarget(t, cfg)))))

			AddStep(t, highestStep()+1, createProbeTable)
			upgrading, observer := openTarget(t, knowing(cfg, highestStep())), openTarget(t, cfg)
			logger := testLogger(t)
			done := make(chan error, 1)
			go func() { done <- upgradeDatabase(upgrading, logger, upgradeSteps(), 4*time.Second) }()
			require.Eventually(t, func() bool {
				var count int
				return observer.Raw(waiting).Scan(&count).Error == nil && count > 0
			}, 20*time.Second, 5*time.Millisecond, "the step never waited for the requirement")
			require.NoError(t, execOn(renewal, "COMMIT"))

			assert.ErrorContains(t, <-done, "too old for the next step")
			assert.False(t, openTarget(t, cfg).Migrator().HasTable("probe_step"))
		})
	}
}

// A start that read the requirement before another one raised it does not lower it.
func testARecordedNeedIsNeverLowered(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			startedAndGone(t, cfg)
			db := openTarget(t, cfg)
			wait := &upgradeWait{logger: testLogger(t), limit: time.Minute}
			require.NoError(t, recordNeed(db, wait, highestStep()+2))
			require.NoError(t, recordNeed(db, wait, highestStep()+1))
			assert.Equal(t, highestStep()+2, recordedOldest(t, cfg))
		})
	}
}

func TestUpgrade_ARecordedNeedIsNeverLowered(t *testing.T) {
	testARecordedNeedIsNeverLowered(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_ARecordedNeedIsNeverLowered(t *testing.T) {
	testARecordedNeedIsNeverLowered(t, serverUpgradeTargets())
}

// A requirement that another connection holds locked for a while is waited for.
func TestUpgradeProviders_ALockedRequirementIsWaitedFor(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			startedAndGone(t, cfg)
			AddStep(t, highestStep()+1, createProbeTable)
			upgrading, logger := openTarget(t, knowing(cfg, highestStep())), testLogger(t)
			unlock := lockTable(t, cfg, "server_requirement")

			done := make(chan error, 1)
			go func() { done <- upgradeDatabase(upgrading, logger, upgradeSteps(), time.Minute) }()
			select {
			case err := <-done:
				unlock()
				t.Fatalf("the upgrade ended beside the lock: %v", err)
			case <-time.After(3 * time.Second):
			}
			unlock()
			require.NoError(t, <-done)
			assert.True(t, openTarget(t, cfg).Migrator().HasTable("probe_step"))
		})
	}
}

const limitedUser, limitedPassword = "sm_limited", "sm_limited_1"

// withUser is dsn with another user: what stands before the "@", after the scheme where there is one.
func withUser(dsn, userAndPassword string) string {
	scheme, rest, found := strings.Cut(dsn, "://")
	if !found {
		scheme, rest = "", dsn
	} else {
		scheme += "://"
	}
	_, address, _ := strings.Cut(rest, "@")
	return scheme + userAndPassword + "@" + address
}

// limited is cfg with a user that owns its database and has no right over the server. The user is
// made here and removed after the database is.
func limited(t *testing.T, target upgradeTarget) (admin, user provider.DatabaseConfig) {
	t.Helper()
	var drop func()
	t.Cleanup(func() { // registered first, so it runs after the database is dropped
		if drop != nil {
			drop()
		}
	})
	admin = target.open(t)
	db := openTarget(t, admin)
	user = admin
	user.DSN = withUser(admin.DSN, limitedUser+":"+limitedPassword)
	dropOn := func(driver, dsn, statement string) func() {
		return func() {
			conn, err := sql.Open(driver, dsn)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			_, _ = conn.Exec(statement)
		}
	}
	switch admin.Provider {
	case "postgresql":
		execAll(t, db, "DROP ROLE IF EXISTS "+limitedUser,
			fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD '%s'", limitedUser, limitedPassword),
			"GRANT ALL ON SCHEMA public TO "+limitedUser)
		server, _, _ := strings.Cut(admin.DSN, "/shelly")
		drop = dropOn("pgx", server+"/postgres?sslmode=disable", "DROP ROLE IF EXISTS "+limitedUser)
	case "mysql":
		var name string
		require.NoError(t, db.Raw("SELECT DATABASE()").Scan(&name).Error)
		execAll(t, db, "DROP USER IF EXISTS "+limitedUser,
			fmt.Sprintf("CREATE USER %s IDENTIFIED BY '%s'", limitedUser, limitedPassword),
			fmt.Sprintf("GRANT ALL ON %s.* TO %s", name, limitedUser))
		drop = dropOn("mysql", admin.DSN, "DROP USER IF EXISTS "+limitedUser)
	}
	return admin, user
}

// The upgrade cannot see every connection of another database user, but such a server has its row,
// so a step waits for it while it runs.
func TestUpgradeProviders_ARunningServerOfAnotherUserHoldsBackAStep(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			admin, cfg := limited(t, target)
			ShortServerTimes(t)
			openServer(t, cfg)
			AddStep(t, highestStep()+1, createProbeTable)

			err := upgradeDatabase(openTarget(t, knowing(admin, highestStep())), testLogger(t), upgradeSteps(), 4*time.Second)
			assert.ErrorContains(t, err, "too old for the next step")
			assert.False(t, openTarget(t, admin).Migrator().HasTable("probe_step"))
			assert.Equal(t, keyStep, recordedOldest(t, admin), "the step that waits recorded nothing")
		})
	}
}

func TestUpgradeProviders_AUserWithoutServerRights(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name+"/ends its own connections", func(t *testing.T) {
			_, cfg := limited(t, target)
			ShortServerTimes(t)
			require.NoError(t, openServer(t, cfg).Close()) // its row expires within the wait of the step
			old := connection(t, knowing(cfg, highestStep()))
			require.NoError(t, execOn(old, "SELECT 1"))
			AddStep(t, highestStep()+1, createProbeTable)

			require.NoError(t, upgradeDatabase(openTarget(t, knowing(cfg, highestStep())), testLogger(t), upgradeSteps(), time.Minute))
			assert.Error(t, execOn(old, "SELECT 1"), "the old connection is still open")
		})

		if target.name != "postgresql" {
			continue
		}
		t.Run("postgresql/a connection of another user", func(t *testing.T) {
			admin, cfg := limited(t, target)
			ShortServerTimes(t)
			require.NoError(t, openServer(t, cfg).Close())
			old := connection(t, knowing(admin, highestStep()))
			require.NoError(t, execOn(old, "SELECT 1"))
			AddStep(t, highestStep()+1, createProbeTable)

			err := upgradeDatabase(openTarget(t, knowing(cfg, highestStep())), testLogger(t), upgradeSteps(), time.Minute)
			assert.ErrorContains(t, err, "pg_signal_backend")
			assert.False(t, openTarget(t, cfg).Migrator().HasTable("probe_step"))
		})
	}
}
