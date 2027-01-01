package database

import (
	"context"
	"database/sql"
	"fmt"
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

// A start whose first read of the step record hangs takes the way of the upgrade lock, which says
// that it waits.
func TestUpgradeProviders_ALockedStepRecordIsWaitedFor(t *testing.T) {
	cfg := serverUpgradeTargets()[0].open(t)
	require.NoError(t, openServer(t, cfg).Close())
	limit := recordReadLimit
	recordReadLimit = time.Second
	t.Cleanup(func() { recordReadLimit = limit })
	path := filepath.Join(t.TempDir(), "upgrade.log")
	logger, err := logging.New(logging.Config{Level: "info", Format: "text", Output: path})
	require.NoError(t, err)

	holder := openTarget(t, cfg).Begin()
	require.NoError(t, holder.Exec("LOCK TABLE schema_steps IN ACCESS EXCLUSIVE MODE").Error)
	done := make(chan error, 1)
	go func() { done <- upgradeDatabase(openTarget(t, cfg), logger, upgradeSteps(), time.Minute) }()
	assert.Eventually(t, func() bool {
		logged, err := os.ReadFile(path)
		return err == nil && strings.Contains(string(logged), "Database upgrade is waiting")
	}, 20*time.Second, 100*time.Millisecond, "the start waits and says nothing")
	require.NoError(t, holder.Rollback().Error)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the start did not finish after the lock was released")
	}
}

func createProbeTable(db *gorm.DB) error {
	return db.Exec("CREATE TABLE IF NOT EXISTS probe_step (id integer)").Error
}

// highestStep is the highest step this program knows, with the steps a test added.
func highestStep() int { return nextStep() - 1 }

// knowing is cfg as a server that knows step connects with it.
func knowing(cfg provider.DatabaseConfig, step int) provider.DatabaseConfig {
	cfg.ServerStep = step
	return cfg
}

// openServer is a server start in this process.
func openServer(t *testing.T, cfg provider.DatabaseConfig) *Manager {
	t.Helper()
	cfg.LogLevel = "silent"
	manager, err := NewManagerWithLogger(cfg, testLogger(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	return manager
}

func refusedStart(t *testing.T, cfg provider.DatabaseConfig) error {
	t.Helper()
	cfg.LogLevel = "silent"
	manager, err := NewManagerWithLogger(cfg, testLogger(t))
	if manager != nil {
		_ = manager.Close()
	}
	require.Error(t, err)
	return err
}

func listedServers(t *testing.T, cfg provider.DatabaseConfig) []runningServer {
	t.Helper()
	servers, err := runningServers(openTarget(t, cfg))
	require.NoError(t, err)
	return servers
}

// connection is one connection of cfg that stays the same until the test ends.
func connection(t *testing.T, cfg provider.DatabaseConfig) *sql.Conn {
	t.Helper()
	pool, err := openTarget(t, cfg).DB()
	require.NoError(t, err)
	pool.SetMaxIdleConns(0) // the connection below is a new one
	conn, err := pool.Conn(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func execOn(conn *sql.Conn, statement string) error {
	_, err := conn.ExecContext(context.Background(), statement)
	return err
}

// zoned gives the connections of cfg a session time zone, 26 hours apart for the two sides.
func zoned(cfg provider.DatabaseConfig, east bool) provider.DatabaseConfig {
	switch {
	case cfg.Provider == "postgresql" && east:
		cfg.DSN += "?timezone=Etc%2FGMT-14"
	case cfg.Provider == "postgresql":
		cfg.DSN += "?timezone=Etc%2FGMT%2B12"
	case cfg.Provider == "mysql" && east:
		cfg.DSN += "&time_zone=%27%2B14%3A00%27"
	case cfg.Provider == "mysql":
		cfg.DSN += "&time_zone=%27-12%3A00%27"
	}
	return cfg
}

// A running server is listed with its step, stays listed while it runs, and is gone some time after
// it stopped, whatever time zone its database session has.
func testRunningServersAreListed(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			ShortServerTimes(t)
			cfg := target.open(t)
			east := openServer(t, zoned(cfg, true))
			west := openServer(t, zoned(cfg, false))
			if cfg.Provider != "sqlite" {
				query := map[string]string{"postgresql": "SHOW timezone", "mysql": "SELECT @@session.time_zone"}[cfg.Provider]
				var a, b string
				require.NoError(t, east.GetDB().Raw(query).Scan(&a).Error)
				require.NoError(t, west.GetDB().Raw(query).Scan(&b).Error)
				require.NotEqual(t, a, b, "control: the two sessions have one time zone")
			}
			host, err := os.Hostname()
			require.NoError(t, err)

			time.Sleep(2 * serverGoneAfter)
			servers := listedServers(t, cfg)
			require.Len(t, servers, 2)
			for _, server := range servers {
				assert.Equal(t, highestStep(), server.Step)
				assert.Equal(t, host, server.Host)
				assert.NotEmpty(t, server.Version)
			}

			require.NoError(t, west.Close())
			assert.Len(t, listedServers(t, cfg), 1, "a server that stopped cleanly is still listed")
		})
	}
}

func TestUpgrade_RunningServersAreListed(t *testing.T) {
	testRunningServersAreListed(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_RunningServersAreListed(t *testing.T) {
	testRunningServersAreListed(t, serverUpgradeTargets())
}

func killedStart(t *testing.T, child upgradeChild) {
	t.Helper()
	cmd, out := upgradeCommand(t, child)
	err := cmd.Run()
	noPrintedRace(t, out.String())
	require.Error(t, err, "the start was not killed at %q:\n%s", child.KillAt, lastLines(out.String()))
	require.Contains(t, err.Error(), "killed", "%s", lastLines(out.String()))
}

// A start killed between the table and its row leaves the next start to add the row.
func TestUpgradeProviders_KilledMakingTheServerList(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			killedStart(t, upgradeChild{Config: cfg, KillAt: "inside server list"})
			startOnce(t, cfg)

			var rows int64
			require.NoError(t, openTarget(t, cfg).Table("server_requirement").Count(&rows).Error)
			assert.EqualValues(t, 1, rows)
		})
	}
}

// A database that needs a newer server refuses this one, which changes nothing.
func testNewerDatabaseRefusesTheServer(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			running := openServer(t, cfg)
			db := openTarget(t, cfg)

			require.NoError(t, db.Exec("INSERT INTO schema_steps (number, name, finished_at) VALUES (99, 'newer', 0)").Error)
			openServer(t, cfg) // a newer step that only adds refuses nobody

			require.NoError(t, db.Exec("UPDATE server_requirement SET oldest_step = ?", highestStep()+2).Error)
			assert.Error(t, running.Ready(context.Background()), "a running server stays ready")
			AddStep(t, 0, createProbeTable) // the refused server has a step of its own
			before := listedServers(t, cfg)
			assert.ErrorContains(t, refusedStart(t, cfg), "newer version")
			assert.False(t, db.Migrator().HasTable("probe_step"))
			assert.Equal(t, before, listedServers(t, cfg))

			require.NoError(t, db.Exec("DELETE FROM server_requirement").Error)
			assert.ErrorContains(t, refusedStart(t, cfg), "lost the record")
			assert.False(t, db.Migrator().HasTable("probe_step"))
			if cfg.Provider != "sqlite" {
				factory := provider.NewFactory(testLogger(t))
				dbProvider, err := factory.Create(cfg.Provider)
				require.NoError(t, err)
				assert.Error(t, dbProvider.Connect(knowing(cfg, highestStep())), "a connection without the row was let in")
				_ = dbProvider.Close()
			}
		})
	}
}

func TestUpgrade_NewerDatabaseRefusesTheServer(t *testing.T) {
	testNewerDatabaseRefusesTheServer(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_NewerDatabaseRefusesTheServer(t *testing.T) {
	testNewerDatabaseRefusesTheServer(t, serverUpgradeTargets())
}

// A server list that another connection holds locked ends a start instead of hanging it.
func TestUpgradeProviders_ALockedServerListEndsTheStart(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			limit := serverRenewLimit
			serverRenewLimit = time.Second
			t.Cleanup(func() { serverRenewLimit = limit })
			cfg := target.open(t)
			require.NoError(t, openServer(t, cfg).Close())
			unlock := lockTable(t, cfg, "running_servers")

			start := cfg
			start.LogLevel = "silent"
			logger := testLogger(t)
			started := make(chan error, 1)
			go func() {
				manager, err := NewManagerWithLogger(start, logger)
				if manager != nil {
					_ = manager.Close()
				}
				started <- err
			}()
			select {
			case err := <-started:
				assert.ErrorContains(t, err, "server list")
				unlock()
			case <-time.After(20 * time.Second):
				t.Error("the start hangs on the locked list")
				unlock()
				assert.NoError(t, <-started)
			}
		})
	}
}

// lockTable holds table against every other connection until unlock is called.
func lockTable(t *testing.T, cfg provider.DatabaseConfig, table string) (unlock func()) {
	t.Helper()
	holder := connection(t, cfg)
	release := "ROLLBACK"
	if cfg.Provider == "mysql" {
		release = "UNLOCK TABLES"
		require.NoError(t, execOn(holder, "LOCK TABLES "+table+" WRITE"))
	} else {
		require.NoError(t, execOn(holder, "BEGIN"))
		require.NoError(t, execOn(holder, "LOCK TABLE "+table+" IN ACCESS EXCLUSIVE MODE"))
	}
	return func() { require.NoError(t, execOn(holder, release)) }
}

// A requirement that another connection holds locked ends the readiness check instead of hanging it.
func TestUpgradeProviders_ALockedRequirementEndsReadiness(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			limit := serverRenewLimit
			serverRenewLimit = time.Second
			t.Cleanup(func() { serverRenewLimit = limit })
			cfg := target.open(t)
			server := openServer(t, cfg)
			require.NoError(t, server.Ready(context.Background()))
			unlock := lockTable(t, cfg, "server_requirement")

			ready := make(chan error, 1)
			go func() { ready <- server.Ready(context.Background()) }()
			select {
			case err := <-ready:
				assert.Error(t, err)
				unlock()
			case <-time.After(20 * time.Second):
				t.Error("the readiness check hangs on the locked requirement")
				unlock()
				assert.Error(t, <-ready)
			}
		})
	}
}

// A MySQL DSN may switch autocommit off.
func TestUpgradeProviders_MySQLServerWithoutAutocommit(t *testing.T) {
	target := serverUpgradeTargets()[1]

	// A renewal still commits by itself: others see the row stay, and no lock is left behind.
	t.Run("renewal", func(t *testing.T) {
		ShortServerTimes(t)
		cfg := target.open(t)
		off := cfg
		off.DSN += "&autocommit=0"
		openServer(t, off)
		time.Sleep(2 * serverGoneAfter)
		require.Len(t, listedServers(t, cfg), 1)

		limited, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		assert.NoError(t, openTarget(t, cfg).WithContext(limited).Exec("UPDATE server_requirement SET oldest_step = 1").Error)
	})

	// With completion_type CHAIN each commit opens the next transaction, which keeps what it first
	// read and leaves writes uncommitted.
	t.Run("completion type chain", func(t *testing.T) {
		cfg := target.open(t)
		openServer(t, cfg)
		chained := cfg
		chained.DSN += "&completion_type=CHAIN"
		conn := connection(t, knowing(chained, highestStep()))
		require.NoError(t, execOn(conn, "BEGIN"))
		require.NoError(t, execOn(conn, "COMMIT"))
		read := func() (oldest int) {
			require.NoError(t, conn.QueryRowContext(context.Background(), "SELECT oldest_step FROM server_requirement").Scan(&oldest))
			return oldest
		}
		require.Equal(t, keyStep, read())
		require.NoError(t, openTarget(t, cfg).Exec("UPDATE server_requirement SET oldest_step = 1").Error)
		assert.Equal(t, 1, read(), "a commit opened the next transaction")
	})

	t.Run("readiness", func(t *testing.T) {
		cfg := target.open(t)
		off := cfg
		off.DSN += "&autocommit=0"
		server := openServer(t, off)
		pool, err := server.GetDB().DB()
		require.NoError(t, err)
		pool.SetMaxIdleConns(0) // the two reads below share one new connection
		pool.SetMaxOpenConns(1)
		pool.SetMaxIdleConns(1)

		require.NoError(t, server.Ready(context.Background()))
		require.NoError(t, openTarget(t, cfg).Exec("UPDATE server_requirement SET oldest_step = ?", highestStep()+1).Error)
		assert.ErrorContains(t, server.Ready(context.Background()), "newer version")
	})
}

// A database that has the steps before the server list gets the list and keeps its rows.
func testDatabaseWithoutTheListGetsIt(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			makeReleaseDatabase(t, cfg)
			before := upgradeSteps()[:provider.ServerListStep-1]
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), before, time.Minute))
			require.False(t, openTarget(t, cfg).Migrator().HasTable("server_requirement"))

			startOnce(t, cfg)

			assertReleaseRowsKept(t, cfg)
			assertEveryStepRecordedOnce(t, cfg)
			var oldest []int
			require.NoError(t, openTarget(t, cfg).Raw("SELECT oldest_step FROM server_requirement").Scan(&oldest).Error)
			assert.Equal(t, []int{keyStep}, oldest)
			assert.Zero(t, needsOf(t, provider.ServerListStep), "the list itself keeps no older server out")
		})
	}
}

func TestUpgrade_DatabaseWithoutTheListGetsIt(t *testing.T) {
	testDatabaseWithoutTheListGetsIt(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_DatabaseWithoutTheListGetsIt(t *testing.T) {
	testDatabaseWithoutTheListGetsIt(t, serverUpgradeTargets())
}

// taggedSessions counts the sessions on the database that carry the tag of a server of this program.
// The lock name is written out: it is what a newer server looks for.
func taggedSessions(t *testing.T, db *gorm.DB) int {
	t.Helper()
	query := "SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name LIKE 'shelly-manager/%'"
	if db.Name() == "mysql" {
		query = fmt.Sprintf("SELECT COUNT(*) FROM information_schema.processlist WHERE DB = DATABASE() "+
			"AND IS_USED_LOCK(CONCAT('sm-conn:', ID, ':%d')) = ID", highestStep())
	}
	var count int
	require.NoError(t, db.Raw(query).Scan(&count).Error)
	return count
}

func TestUpgradeProviders_TheConnection(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name+"/tag", func(t *testing.T) {
			cfg := target.open(t)
			openServer(t, cfg)
			if cfg.Provider == "postgresql" {
				want := fmt.Sprintf("shelly-manager/%d", highestStep())
				cfg.DSN += "?application_name=mine"
				var name string
				require.NoError(t, openTarget(t, knowing(cfg, highestStep())).Raw("SHOW application_name").Scan(&name).Error)
				assert.Equal(t, want, name)
				return
			}
			var holds bool
			require.NoError(t, openTarget(t, knowing(cfg, highestStep())).Raw(fmt.Sprintf(
				"SELECT IFNULL(IS_USED_LOCK(CONCAT('sm-conn:', CONNECTION_ID(), ':%d')) = CONNECTION_ID(), 0)",
				highestStep())).Scan(&holds).Error)
			assert.True(t, holds, "the connection holds no tag lock")
		})

		t.Run(target.name+"/refused leaves no session", func(t *testing.T) {
			cfg := target.open(t)
			server := openServer(t, cfg)
			db := openTarget(t, cfg)
			require.Positive(t, taggedSessions(t, db), "control: the sessions of a server are counted")
			require.NoError(t, server.Close())
			require.Eventually(t, func() bool { return taggedSessions(t, db) == 0 }, 10*time.Second, 50*time.Millisecond)

			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				return tx.Exec("UPDATE server_requirement SET oldest_step = ?", highestStep()+1).Error
			}))
			factory := provider.NewFactory(testLogger(t))
			dbProvider, err := factory.Create(cfg.Provider)
			require.NoError(t, err)
			t.Cleanup(func() { _ = dbProvider.Close() })
			assert.ErrorContains(t, dbProvider.Connect(knowing(cfg, highestStep())), "newer version")
			assert.Eventually(t, func() bool { return taggedSessions(t, db) == 0 }, 10*time.Second, 50*time.Millisecond)
		})

		if target.name != "mysql" {
			continue
		}
		// Every connection of a server has autocommit on, whatever the DSN says, and the check leaves
		// no transaction open: its snapshot would hide what is written afterwards.
		for name, parameter := range map[string]string{"server default": "", "off": "&autocommit=0", "off, other case": "&AutoCommit=0"} {
			t.Run("mysql/autocommit "+name, func(t *testing.T) {
				cfg := target.open(t)
				openServer(t, cfg)
				given := cfg
				given.DSN += parameter
				conn := connection(t, knowing(given, highestStep()))
				var on int
				require.NoError(t, conn.QueryRowContext(context.Background(), "SELECT @@session.autocommit").Scan(&on))
				assert.Equal(t, 1, on)
				require.NoError(t, openTarget(t, cfg).Transaction(func(tx *gorm.DB) error {
					return tx.Exec("UPDATE server_requirement SET oldest_step = 1").Error
				}))
				var oldest int
				require.NoError(t, conn.QueryRowContext(context.Background(), "SELECT oldest_step FROM server_requirement").Scan(&oldest))
				assert.Equal(t, 1, oldest)
			})
		}
	}
}
