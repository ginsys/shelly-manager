package database

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// makeOldDatabase builds a filled database with tables step 1 has to repair and widen: the legacy
// config_templates and a devices table that lacks most columns.
func makeOldDatabase(t *testing.T, target upgradeTarget) provider.DatabaseConfig {
	t.Helper()
	cfg := target.open(t)
	execAll(t, openTarget(t, cfg), target.legacyDDL,
		insertLegacyTemplate("wildcard", "all", `{}`),
		insertLegacyTemplate("concrete", "SHSW-1", `{}`),
		"CREATE TABLE devices (id integer PRIMARY KEY, ip varchar(191), mac varchar(191) NOT NULL, type text, name text)",
		"INSERT INTO devices (id, ip, mac, type, name) VALUES (1, '192.0.2.1', 'AA0000000001', 'SHSW-1', 'kitchen')",
		"INSERT INTO devices (id, ip, mac, type, name) VALUES (2, '192.0.2.2', 'AA0000000002', 'SHPLG-S', 'plug')")
	return cfg
}

var oldRows = map[string]string{
	"SELECT name FROM devices ORDER BY id":             "[kitchen plug]",
	"SELECT scope FROM config_templates ORDER BY name": "[device_type global]",
}

// schemaOf lists every column with its type, its default and whether it takes NULL, every foreign
// key, and every index with what it covers and whether it is unique.
func schemaOf(t *testing.T, cfg provider.DatabaseConfig) []string {
	t.Helper()
	query := map[string]string{
		"sqlite": `SELECT m.name || '.' || c.name || ' ' || c.type || ' ' || c."notnull" || ' ' || COALESCE(c.dflt_value, '') FROM sqlite_master m JOIN pragma_table_info(m.name) c WHERE m.type = 'table'
			UNION ALL SELECT 'key ' || m.name || '.' || f."from" || ' ' || f."table" || '.' || COALESCE(f."to", '') || ' ' || f.on_delete || ' ' || f.on_update
			FROM sqlite_master m JOIN pragma_foreign_key_list(m.name) f WHERE m.type = 'table'
			UNION ALL SELECT 'index ' || m.name || '.' || i.name || ' unique=' || i."unique" || ' ' || c.seqno || ':' || COALESCE(c.name, '')
			FROM sqlite_master m JOIN pragma_index_list(m.name) i JOIN pragma_index_info(i.name) c WHERE m.type = 'table' ORDER BY 1`,
		"postgresql": `SELECT table_name || '.' || column_name || ' ' || udt_name || ' ' || COALESCE(character_maximum_length, 0) || ' ' || is_nullable || ' ' || COALESCE(column_default, '')
			FROM information_schema.columns WHERE table_schema = 'public'
			UNION ALL SELECT 'key ' || conname || ' ' || pg_get_constraintdef(oid) FROM pg_constraint WHERE connamespace = 'public'::regnamespace
			UNION ALL SELECT indexdef FROM pg_indexes WHERE schemaname = 'public' ORDER BY 1`,
		"mysql": `SELECT CONCAT(table_name, '.', column_name, ' ', column_type, ' ', is_nullable, ' ', COALESCE(column_default, ''), ' ', COALESCE(collation_name, ''))
			FROM information_schema.columns WHERE table_schema = DATABASE()
			UNION ALL SELECT CONCAT('key ', table_name, '.', constraint_name, ' ', column_name, ' ', referenced_table_name, '.', referenced_column_name)
			FROM information_schema.key_column_usage WHERE table_schema = DATABASE() AND referenced_table_name IS NOT NULL
			UNION ALL SELECT CONCAT('rule ', constraint_name, ' ', delete_rule, ' ', update_rule) FROM information_schema.referential_constraints WHERE constraint_schema = DATABASE()
			UNION ALL SELECT CONCAT('index ', table_name, '.', index_name, ' non_unique=', non_unique, ' ', seq_in_index, ':', COALESCE(column_name, ''))
			FROM information_schema.statistics WHERE table_schema = DATABASE() ORDER BY 1`,
	}[cfg.Provider]
	var schema []string
	require.NoError(t, openTarget(t, cfg).Raw(query).Scan(&schema).Error)
	require.NotEmpty(t, schema)
	return schema
}

func assertRecovered(t *testing.T, cfg provider.DatabaseConfig, want []string) {
	t.Helper()
	startOnce(t, cfg)
	db := openTarget(t, cfg)
	for query, rows := range oldRows {
		var got []string
		require.NoError(t, db.Raw(query).Scan(&got).Error)
		assert.Equal(t, rows, fmt.Sprint(got), query)
	}
	assert.Equal(t, want, schemaOf(t, cfg), "a step stayed half done")
	assertEveryStepRecordedOnce(t, cfg)
}

// wasKilled starts a server that ends itself as asked. It reports false when the start finished,
// which means that the upgrade never reached the point.
func wasKilled(t *testing.T, child upgradeChild) bool {
	t.Helper()
	cmd, out := upgradeCommand(t, child)
	err := cmd.Run()
	noPrintedRace(t, out.String())
	if err == nil {
		return false
	}
	require.Equal(t, -1, cmd.ProcessState.ExitCode(), "the start failed by itself:\n%s", lastLines(out.String()))
	return true
}

// noPrintedRace reads the output of a killed start for a race report: its exit status does not show one.
func noPrintedRace(t *testing.T, out string) {
	t.Helper()
	if at := strings.Index(out, "WARNING: DATA RACE"); at >= 0 {
		t.Fatalf("data race in the server start:\n%.3000s", out[at:])
	}
}

func testKilledUpgrade(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		var want []string
		writes := 0
		require.True(t, t.Run(target.name+"/uninterrupted", func(t *testing.T) {
			cfg := makeOldDatabase(t, target)
			_, writes = startCounting(t, cfg)
			want = schemaOf(t, cfg)
		}))
		if want == nil {
			continue // no such database here: the subtest was skipped, so no start would ever be killed
		}

		// "after step" is before the record, "after record" is inside the transaction on SQLite and
		// PostgreSQL, "committed" is after the step.
		for _, point := range []string{"locked", "before step", "after step", "after record", "committed"} {
			t.Run(target.name+"/"+point, func(t *testing.T) {
				cfg := makeOldDatabase(t, target)
				require.True(t, wasKilled(t, upgradeChild{Config: cfg, KillAt: point}), "the point was not reached")
				assertRecovered(t, cfg, want)
			})
		}

		// One start on a server database takes seconds, so CI takes every fifth statement there to
		// stay inside the job's time limit. A run elsewhere takes all.
		stride := 1
		if target.name != "sqlite" && os.Getenv("CI") != "" {
			stride = 5
		}
		killBeforeEachWrite(t, target.name+"/write %d", writes, stride, sideBySide(target), func(t *testing.T, write int) bool {
			cfg := makeOldDatabase(t, target)
			killed := wasKilled(t, upgradeChild{Config: cfg, KillWrite: write})
			if killed {
				assertRecovered(t, cfg, want)
			}
			return killed
		})
		if t.Failed() {
			return
		}
		t.Logf("%s: %d writing statements, step %d", target.name, writes, stride)
		assert.Greater(t, writes, 20, "the statements of step 1 were not counted")
	}
}

func TestUpgrade_KilledProcessRecovers(t *testing.T) {
	testKilledUpgrade(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_KilledProcessRecovers(t *testing.T) {
	testKilledUpgrade(t, serverUpgradeTargets())
}

// probeStep creates a table and then does what the test asks.
func probeStep(number int, then func(db *gorm.DB) error) upgradeStep {
	return upgradeStep{number: number, name: "probe", run: func(db *gorm.DB, _ *logging.Logger) error {
		if err := db.Exec("CREATE TABLE IF NOT EXISTS probe (id integer)").Error; err != nil {
			return err
		}
		return then(db)
	}}
}

func recordedSteps(t *testing.T, db *gorm.DB) []int {
	t.Helper()
	var numbers []int
	require.NoError(t, db.Raw("SELECT number FROM schema_steps ORDER BY number").Scan(&numbers).Error)
	return numbers
}

func testFailingStep(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			db := openTarget(t, target.open(t))
			logger := testLogger(t)
			failing := append(upgradeSteps(), probeStep(nextStep(), func(*gorm.DB) error { return errors.New("no luck") }))

			err := upgradeDatabase(db, logger, failing, time.Minute)
			require.ErrorContains(t, err, fmt.Sprintf("database upgrade step %d (probe): no luck", nextStep()))
			assert.Equal(t, stepNumbers(), recordedSteps(t, db))
			// MySQL commits the table; the others undo the whole step.
			assert.Equal(t, target.name == "mysql", db.Migrator().HasTable("probe"))

			var ran []string
			upgradeHook = func(point string, _ *gorm.DB) { ran = append(ran, point) }
			t.Cleanup(func() { upgradeHook = nil })
			fixed := append(upgradeSteps(), probeStep(nextStep(), func(*gorm.DB) error { return nil }))
			require.NoError(t, upgradeDatabase(db, logger, fixed, time.Minute))
			// "committed" follows every step, a recorded one included.
			want := []string{"locked"}
			for range upgradeSteps() {
				want = append(want, "committed")
			}
			assert.Equal(t, append(want, "before step", "after step", "after record", "committed"), ran,
				"only the added step runs")
			assert.Equal(t, append(stepNumbers(), nextStep()), recordedSteps(t, db))

			// A record from a newer server stops nothing here.
			require.NoError(t, db.Exec("INSERT INTO schema_steps (number, name, finished_at) VALUES (99, 'later', 0)").Error)
			ran = nil
			require.NoError(t, upgradeDatabase(db, logger, fixed, time.Minute))
			assert.Empty(t, ran, "an up-to-date database takes no lock")
		})
	}
}

func TestUpgrade_FailingStep(t *testing.T) { testFailingStep(t, sqliteUpgradeTargets()) }

func TestUpgradeProviders_FailingStep(t *testing.T) { testFailingStep(t, serverUpgradeTargets()) }

// PostgreSQL ends the transaction of a COMMIT that fails, so the next try starts clean on the same
// connection. MySQL holds no transaction around a step.
func TestUpgradeProviders_FailedCommit(t *testing.T) {
	db := openTarget(t, serverUpgradeTargets()[0].open(t))
	insert := "INSERT INTO probe_unique VALUES (1), (1)"
	steps := append(upgradeSteps(), probeStep(nextStep(), func(db *gorm.DB) error {
		if err := db.Exec("CREATE TABLE probe_unique (id integer UNIQUE DEFERRABLE INITIALLY DEFERRED)").Error; err != nil {
			return err
		}
		return db.Exec(insert).Error // refused only at COMMIT
	}))

	require.ErrorContains(t, upgradeDatabase(db, testLogger(t), steps, time.Minute),
		fmt.Sprintf("database upgrade step %d (probe)", nextStep()))
	assert.Equal(t, stepNumbers(), recordedSteps(t, db))
	assert.False(t, db.Migrator().HasTable("probe"))

	insert = "INSERT INTO probe_unique VALUES (1)"
	require.NoError(t, upgradeDatabase(db, testLogger(t), steps, time.Minute))
	assert.Equal(t, append(stepNumbers(), nextStep()), recordedSteps(t, db))
}

// A DSN may switch autocommit off. The record of a step must still be kept: the connection that
// wrote it is thrown away.
func TestUpgradeProviders_MySQLWithoutAutocommit(t *testing.T) {
	cfg := serverUpgradeTargets()[1].open(t)
	other := openTarget(t, cfg)
	cfg.DSN += "&autocommit=0"
	require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
	assert.Equal(t, stepNumbers(), recordedSteps(t, other))
}

// endConnection ends the upgrade's own connection from another one, as a network fault would.
func endConnection(t *testing.T, conn, other *gorm.DB) {
	t.Helper()
	id, end := "SELECT pg_backend_pid()", "SELECT pg_terminate_backend(%d)"
	if conn.Name() == "mysql" {
		id, end = "SELECT CONNECTION_ID()", "KILL %d"
	}
	var connection int64
	require.NoError(t, conn.Raw(id).Scan(&connection).Error)
	require.NoError(t, other.Exec(fmt.Sprintf(end, connection)).Error)
}

// A server that lost the connection that holds the lock does not go on: not in a step, not between
// steps. SQLite has no such connection.
func TestUpgradeProviders_LostLock(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		for _, where := range []string{"in a step", "between steps"} {
			t.Run(target.name+"/"+where, func(t *testing.T) {
				cfg := target.open(t)
				db, other := openTarget(t, cfg), openTarget(t, cfg)
				logger := testLogger(t)
				base := len(upgradeSteps())
				steps := append(upgradeSteps(), probeStep(nextStep(), func(conn *gorm.DB) error {
					if where == "in a step" {
						endConnection(t, conn, other)
					}
					return nil // as a step that did not notice
				}), probeStep(nextStep()+1, func(*gorm.DB) error { return nil }))
				if where == "between steps" {
					upgradeHook = func(point string, conn *gorm.DB) {
						if point == "committed" && len(recordedSteps(t, other)) == base+1 {
							endConnection(t, conn, other)
						}
					}
					t.Cleanup(func() { upgradeHook = nil })
				}

				require.Error(t, upgradeDatabase(db, logger, steps, time.Minute))
				assert.Len(t, recordedSteps(t, other), map[string]int{"in a step": base, "between steps": base + 1}[where])

				upgradeHook = nil
				steps[base] = probeStep(nextStep(), func(*gorm.DB) error { return nil })
				require.NoError(t, upgradeDatabase(db, logger, steps, time.Minute))
				assert.Equal(t, append(stepNumbers(), nextStep(), nextStep()+1), recordedSteps(t, other))
			})
		}
	}
}
