package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
			checkBaseTemplateMark(t, configuration.NewGormConfigRepository(openTarget(t, cfg), testLogger(t)))
		})
	}
}

// The mark is written, moved and deleted with each provider's own SQL.
func checkBaseTemplateMark(t *testing.T, repo *configuration.GormConfigRepository) {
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

	previous, err := repo.SetBaseTemplate(first)
	require.NoError(t, err)
	assert.Zero(t, previous)
	previous, err = repo.SetBaseTemplate(second)
	require.NoError(t, err)
	assert.Equal(t, first, previous)
	require.NoError(t, repo.ClearBaseTemplate(first))
	assert.Equal(t, second, marked())
	require.NoError(t, repo.DeleteTemplate(second))
	assert.Zero(t, marked())
	_, err = repo.SetBaseTemplate(second)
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
