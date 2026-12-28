package database

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
)

// ginsys/shelly-manager#1120: a database from before the base template's step gets its table, and a
// server without that step still starts on it.
func checkBaseTemplateStep(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			cfg := target.open(t)
			var before []upgradeStep
			for _, step := range upgradeSteps() {
				if step.number < 9 {
					before = append(before, step)
				}
			}
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), before, time.Minute))
			// Step 1 builds the current models, so the table is taken away again.
			require.NoError(t, openTarget(t, cfg).Migrator().DropTable("base_templates"))

			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
			assertEveryStepRecordedOnce(t, cfg)
			assert.True(t, openTarget(t, cfg).Migrator().HasTable("base_templates"))
			require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), before, time.Minute))
			checkBaseTemplateMark(t, openTarget(t, cfg), openTarget(t, cfg))
		})
	}
}

// The mark is written, moved and deleted with each provider's own SQL. other is a second server.
func checkBaseTemplateMark(t *testing.T, db, other *gorm.DB) {
	repo := configuration.NewGormConfigRepository(db, testLogger(t))
	create := func(name string) uint {
		template := &configuration.ServiceConfigTemplate{Name: name, Scope: "global", Config: []byte(`{}`)}
		require.NoError(t, repo.CreateTemplate(template))
		return template.ID
	}
	marked := func() uint {
		id, err := repo.BaseTemplateID()
		require.NoError(t, err)
		return id
	}
	first, second := create("made-up a"), create("made-up b")

	// The pause holds each judgement open, so that two writers meet.
	mark := func(id uint) (uint, error) {
		return repo.SetBaseTemplate(id, func(*configuration.ServiceConfigTemplate, uint) error {
			time.Sleep(20 * time.Millisecond)
			return nil
		})
	}
	together := func(one, other func()) {
		var wg sync.WaitGroup
		for _, do := range []func(){one, other} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				do()
			}()
		}
		wg.Wait()
	}

	previous, err := mark(first)
	require.NoError(t, err)
	assert.Zero(t, previous)
	previous, err = mark(second)
	require.NoError(t, err)
	assert.Equal(t, first, previous)
	require.NoError(t, repo.ClearBaseTemplate(first))
	assert.Equal(t, second, marked())

	third := create("made-up c")

	// The mark row is held from the statement that makes it: an unmark waits for the move, which
	// names what it took the mark from.
	elsewhere := configuration.NewGormConfigRepository(other, testLogger(t))
	var unmarked chan error
	require.NoError(t, db.Callback().Create().After("gorm:create").Register("test:unmark", func(tx *gorm.DB) {
		if tx.Statement.Table != "base_templates" || unmarked != nil {
			return
		}
		done := make(chan error, 1)
		unmarked = done
		go func() { done <- elsewhere.ClearBaseTemplate(second) }()
		select {
		case failed := <-done:
			done <- failed
		case <-time.After(300 * time.Millisecond):
		}
	}))
	previous, err = mark(third)
	require.NoError(t, db.Callback().Create().Remove("test:unmark"))
	require.NoError(t, err)
	require.NotNil(t, unmarked, "the unmark ran")
	require.NoError(t, <-unmarked)
	assert.Equal(t, second, previous)
	assert.Equal(t, third, marked())

	// Two marks at once, as two servers make them: each names the template it took the mark from.
	for range 5 {
		_, err = mark(first)
		require.NoError(t, err)
		var fromSecond, fromThird uint
		together(func() {
			var failed error
			fromSecond, failed = mark(second)
			assert.NoError(t, failed)
		}, func() {
			var failed error
			fromThird, failed = mark(third)
			assert.NoError(t, failed)
		})
		if marked() == third {
			assert.Equal(t, []uint{first, second}, []uint{fromSecond, fromThird})
		} else {
			assert.Equal(t, []uint{third, first}, []uint{fromSecond, fromThird})
		}
	}

	// A mark and a delete at once leave no mark on the deleted template.
	for i := range 5 {
		gone := create(fmt.Sprintf("made-up gone %d", i))
		together(func() {
			if _, failed := mark(gone); failed != nil {
				assert.ErrorIs(t, failed, configuration.ErrTemplateNotFound)
			}
		}, func() {
			assert.NoError(t, repo.DeleteTemplate(gone))
		})
		assert.NotEqual(t, gone, marked())
	}

	_, err = mark(second)
	require.NoError(t, err)
	require.NoError(t, repo.DeleteTemplate(second))
	assert.Zero(t, marked())
	_, err = mark(second)
	assert.ErrorIs(t, err, configuration.ErrTemplateNotFound)
}

func TestUpgrade_BaseTemplate(t *testing.T) {
	checkBaseTemplateStep(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_BaseTemplate(t *testing.T) {
	checkBaseTemplateStep(t, serverUpgradeTargets())
}

// The mark names a template by its number, so a new template must never get the number of a deleted
// one: on a new database, on an upgraded release and on a repaired legacy table.
func checkTemplateNumbers(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		for _, from := range []string{"new", "release", "legacy"} {
			t.Run(target.name+"/"+from, func(t *testing.T) {
				cfg := target.open(t)
				switch from {
				case "release":
					makeReleaseDatabase(t, cfg)
				case "legacy":
					execAll(t, openTarget(t, cfg), target.legacyDDL,
						"INSERT INTO config_templates (name, device_type, config, is_default) VALUES ('wildcard', 'all', '{}', FALSE)")
				}
				require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
				repo := configuration.NewGormConfigRepository(openTarget(t, cfg), testLogger(t))
				create := func(name string) uint {
					template := &configuration.ServiceConfigTemplate{Name: name, Scope: "global", Config: []byte(`{}`)}
					require.NoError(t, repo.CreateTemplate(template))
					return template.ID
				}

				gone := create("made-up a")
				require.NoError(t, repo.DeleteTemplate(gone))

				assert.Greater(t, create("made-up b"), gone)
			})
		}
	}
}

func TestUpgrade_TemplateNumbersAreNotReused(t *testing.T) {
	checkTemplateNumbers(t, sqliteUpgradeTargets())
}

func TestUpgradeProviders_TemplateNumbersAreNotReused(t *testing.T) {
	checkTemplateNumbers(t, serverUpgradeTargets())
}
