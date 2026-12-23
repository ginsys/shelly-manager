package database

import (
	"fmt"
	"os"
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
		return upgradeStep{number: 2, name: "rebuild", run: func(db *gorm.DB, _ *logging.Logger) error {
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
	assert.Equal(t, []int{1}, recordedSteps(t, db))
	assert.Equal(t, 1, foreignKeys())

	require.NoError(t, upgradeDatabase(db, testLogger(t), append(upgradeSteps(), rebuild("")), time.Minute))
	assert.Equal(t, []int{1, 2}, recordedSteps(t, db))
	assert.Equal(t, []int{1, 2}, children(), "the rebuild deleted child rows")
	assert.Equal(t, 1, foreignKeys())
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
	steps := append(upgradeSteps(), probeStep(2, func(*gorm.DB) error { return nil }))

	err := upgradeDatabase(db, testLogger(t), steps, 500*time.Millisecond)
	require.ErrorContains(t, err, "database upgrade step 2 (probe): gave up after waiting 500ms")

	require.NoError(t, holder.Rollback().Error)
	require.NoError(t, upgradeDatabase(db, testLogger(t), steps, time.Minute))
	assert.Equal(t, []int{1, 2}, recordedSteps(t, db))
}
