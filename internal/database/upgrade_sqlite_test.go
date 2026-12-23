package database

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// Step 1 builds the current models, so a database that already has it never sees a later model
// change unless a step brings it. This test holds the models as the last step left them.
func TestUpgrade_ModelsMatchTheSteps(t *testing.T) {
	var lines []string
	cache := &sync.Map{}
	for _, model := range baseModels() {
		parsed, err := schema.Parse(model, cache, schema.NamingStrategy{})
		require.NoError(t, err)
		for _, field := range parsed.Fields {
			lines = append(lines, fmt.Sprintf("%s.%s %s %q", parsed.Table, field.Name, field.FieldType, field.Tag.Get("gorm")))
		}
	}
	slices.Sort(lines)
	got := strings.Join(lines, "\n") + "\n"

	steps := upgradeSteps()
	golden := fmt.Sprintf("testdata/schema-step-%d.txt", steps[len(steps)-1].number)
	if os.Getenv("UPDATE_SCHEMA_GOLDEN") != "" {
		require.NoError(t, os.WriteFile(golden, []byte(got), 0o644))
	}
	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	require.Equal(t, string(want), got, "a model changed: add an upgrade step that makes the change, "+
		"then write its golden file with UPDATE_SCHEMA_GOLDEN=1")
}

// SQLite alters a table by replacing it. A step must neither delete the child rows of the replaced
// table nor refuse a database whose references were broken before.
func TestUpgrade_SQLiteForeignKeys(t *testing.T) {
	db := openTarget(t, sqliteUpgradeTargets()[0].open(t))
	execAll(t, db,
		"PRAGMA foreign_keys = OFF",
		"CREATE TABLE parent (id integer PRIMARY KEY)",
		"CREATE TABLE child (id integer PRIMARY KEY, parent_id integer REFERENCES parent(id) ON DELETE CASCADE)",
		"INSERT INTO parent VALUES (1)",
		"INSERT INTO child VALUES (1, 1)",
		"INSERT INTO child VALUES (2, 7)", // broken before the upgrade
		"PRAGMA foreign_keys = ON")

	rebuild := func(keep string) upgradeStep {
		return upgradeStep{number: nextStep(), name: "rebuild", run: func(db *gorm.DB, _ *logging.Logger) error {
			for _, statement := range []string{
				"CREATE TABLE parent_new (id integer PRIMARY KEY)",
				"INSERT INTO parent_new SELECT id FROM parent " + keep,
				"DROP TABLE parent",
				"ALTER TABLE parent_new RENAME TO parent",
			} {
				if err := db.Exec(statement).Error; err != nil {
					return err
				}
			}
			return nil
		}}
	}
	children := func() (rows []int) {
		require.NoError(t, db.Raw("SELECT id FROM child ORDER BY id").Scan(&rows).Error)
		return rows
	}
	foreignKeys := func() (on int) {
		require.NoError(t, db.Raw("PRAGMA foreign_keys").Scan(&on).Error)
		return on
	}

	err := upgradeDatabase(db, testLogger(t), append(upgradeSteps(), rebuild("WHERE 0")), time.Minute)
	require.ErrorContains(t, err, "broke references from child to parent")
	assert.Equal(t, stepNumbers(), recordedSteps(t, db))
	assert.Equal(t, 1, foreignKeys())

	require.NoError(t, upgradeDatabase(db, testLogger(t), append(upgradeSteps(), rebuild("")), time.Minute))
	assert.Equal(t, append(stepNumbers(), nextStep()), recordedSteps(t, db))
	assert.Equal(t, []int{1, 2}, children(), "the rebuild deleted child rows")
	assert.Equal(t, 1, foreignKeys())
}

// With a rollback journal a reader keeps the step from committing, and SQLite then leaves the
// transaction open. The step must be run again, not be taken as recorded.
func TestUpgrade_SQLiteBusyCommit(t *testing.T) {
	cfg := sqliteUpgradeTargets()[0].open(t)
	cfg.Options = map[string]string{"journal_mode": "DELETE", "busy_timeout": "50"}
	db, other := openTarget(t, cfg), openTarget(t, cfg)
	require.NoError(t, upgradeDatabase(db, testLogger(t), upgradeSteps(), time.Minute))
	runs := 0
	steps := append(upgradeSteps(), probeStep(nextStep(), func(*gorm.DB) error { runs++; return nil }))
	read := func() *gorm.DB {
		reader := other.Begin()
		require.NoError(t, reader.Raw("SELECT number FROM schema_steps").Scan(&[]int{}).Error)
		return reader
	}
	foreignKeys := func() (on int) {
		require.NoError(t, db.Raw("PRAGMA foreign_keys").Scan(&on).Error)
		return on
	}

	reader := read()
	err := upgradeDatabase(db, testLogger(t), steps, 500*time.Millisecond)
	require.ErrorContains(t, err, fmt.Sprintf("database upgrade step %d (probe): gave up after waiting", nextStep()))
	require.NoError(t, reader.Rollback().Error)
	assert.Equal(t, stepNumbers(), recordedSteps(t, other))
	assert.Equal(t, stepNumbers(), recordedSteps(t, db), "the step's transaction stayed open")
	assert.Equal(t, 1, foreignKeys())

	reader = read()
	released := make(chan error, 1)
	time.AfterFunc(500*time.Millisecond, func() { released <- reader.Rollback().Error })
	runs = 0
	require.NoError(t, upgradeDatabase(db, testLogger(t), steps, time.Minute))
	require.NoError(t, <-released)
	assert.Greater(t, runs, 1, "the step was not run again")
	assert.Equal(t, append(stepNumbers(), nextStep()), recordedSteps(t, other))
	assert.True(t, other.Migrator().HasTable("probe"))
	assert.Equal(t, 1, foreignKeys())
}

// A table whose references cannot be checked does not switch the check off for the others.
func TestUpgrade_SQLiteForeignKeysWithAnUncheckableTable(t *testing.T) {
	db := openTarget(t, sqliteUpgradeTargets()[0].open(t))
	execAll(t, db,
		"PRAGMA foreign_keys = OFF",
		"CREATE TABLE odd_parent (name text)",
		"CREATE TABLE odd_child (name text REFERENCES odd_parent(name))", // no unique key to refer to
		"CREATE TABLE parent (id integer PRIMARY KEY)",
		"CREATE TABLE child (id integer PRIMARY KEY, parent_id integer REFERENCES parent(id))",
		"INSERT INTO parent VALUES (1)",
		"INSERT INTO child VALUES (1, 1)",
		"PRAGMA foreign_keys = ON")
	lose := upgradeStep{number: nextStep(), name: "lose", run: func(db *gorm.DB, _ *logging.Logger) error {
		return db.Exec("DELETE FROM parent").Error
	}}
	file := filepath.Join(t.TempDir(), "upgrade.log")
	logger, err := logging.New(logging.Config{Level: "warn", Format: "text", Output: file})
	require.NoError(t, err)

	err = upgradeDatabase(db, logger, append(upgradeSteps(), lose), time.Minute)
	require.ErrorContains(t, err, "broke references from child to parent")
	assert.Equal(t, stepNumbers(), recordedSteps(t, db))

	// The uncheckable table alone stops nothing.
	require.NoError(t, upgradeDatabase(db, logger, append(upgradeSteps(), probeStep(nextStep(), func(*gorm.DB) error { return nil })), time.Minute))
	assert.Equal(t, append(stepNumbers(), nextStep()), recordedSteps(t, db))
	logged, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Contains(t, string(logged), "odd_child", "the log does not name the unchecked table")
}

// A pause never ends after the limit, however long it was asked to be.
func TestUpgrade_WaitStopsAtTheLimit(t *testing.T) {
	wait := &upgradeWait{logger: testLogger(t), limit: 100 * time.Millisecond}
	started := time.Now()
	assert.False(t, wait.pause("a test", 0, 10*time.Second), "a try would start after the limit")
	assert.Less(t, time.Since(started), time.Second)
	assert.False(t, wait.pause("a test", 0, time.Second))
}

// The time a pause really took counts against the limit, not the time that was asked for.
func TestUpgrade_WaitCountsTheTimeItSlept(t *testing.T) {
	wait := &upgradeWait{logger: testLogger(t), limit: 100 * time.Millisecond,
		sleep: func(time.Duration) { time.Sleep(150 * time.Millisecond) }} // a stalled process
	assert.False(t, wait.pause("a test", 0, time.Millisecond))
}

// The second of two processes waits for the first one's step and does not run it again. Without a
// limit left it gives up and names the step.
func TestUpgrade_SQLiteWaitsForTheOtherProcess(t *testing.T) {
	cfg := sqliteUpgradeTargets()[0].open(t)
	cfg.Options = map[string]string{"busy_timeout": "50"}
	db, other := openTarget(t, cfg), openTarget(t, cfg)
	require.NoError(t, upgradeDatabase(db, testLogger(t), upgradeSteps(), time.Minute))

	holder := other.Begin()
	require.NoError(t, holder.Exec("DELETE FROM schema_steps WHERE 1 = 0").Error)
	steps := append(upgradeSteps(), probeStep(nextStep(), func(*gorm.DB) error { return nil }))

	err := upgradeDatabase(db, testLogger(t), steps, 500*time.Millisecond)
	require.ErrorContains(t, err, fmt.Sprintf("database upgrade step %d (probe): gave up after waiting 500ms", nextStep()))

	require.NoError(t, holder.Rollback().Error)
	require.NoError(t, upgradeDatabase(db, testLogger(t), steps, time.Minute))
	assert.Equal(t, append(stepNumbers(), nextStep()), recordedSteps(t, db))
}
