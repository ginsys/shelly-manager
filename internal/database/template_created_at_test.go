package database

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
)

func TestTemplateCreatedAt_SQLite(t *testing.T) {
	testTemplateCreatedAt(t, sqliteUpgradeTargets())
}

func TestTemplateCreatedAtProviders(t *testing.T) { testTemplateCreatedAt(t, serverUpgradeTargets()) }

// templateUpdate is one of the two ways a template is updated. A caller has no creation time to give,
// or whatever its request held: sent. update returns the one the updated struct has afterwards.
type templateUpdate struct {
	name   string
	update func(t *testing.T, db *gorm.DB, id uint, description string, sent time.Time) (time.Time, error)
}

func templateUpdates() []templateUpdate {
	return []templateUpdate{
		{"repository", func(t *testing.T, db *gorm.DB, id uint, description string, sent time.Time) (time.Time, error) {
			template := &configuration.ServiceConfigTemplate{ID: id, Name: "kept", Scope: "global",
				Description: description, Config: json.RawMessage(`{"a":2}`), CreatedAt: sent}
			err := configuration.NewGormConfigRepository(db, testLogger(t)).UpdateTemplate(template)
			return template.CreatedAt, err
		}},
		{"service", func(t *testing.T, db *gorm.DB, id uint, description string, sent time.Time) (time.Time, error) {
			template := &configuration.ConfigTemplate{ID: id, Name: "kept", Scope: "global",
				Description: description, Config: json.RawMessage(`{"a":2}`), CreatedAt: sent}
			err := configuration.NewService(db, testLogger(t)).UpdateTemplate(template)
			return template.CreatedAt, err
		}},
	}
}

// An update of a template stores its fields and leaves the creation time alone.
func testTemplateCreatedAt(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		for _, way := range templateUpdates() {
			t.Run(target.name+"/"+way.name, func(t *testing.T) {
				cfg := target.open(t)
				require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
				db := openTarget(t, cfg)

				created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
				template := &ConfigTemplate{Name: "kept", Scope: "global",
					Config: json.RawMessage(`{"a":1}`), CreatedAt: created}
				require.NoError(t, db.Create(template).Error)
				check := func(id uint, description string) {
					t.Helper()
					var stored ConfigTemplate
					require.NoError(t, db.First(&stored, id).Error)
					assert.Equal(t, description, stored.Description)
					assert.JSONEq(t, `{"a":2}`, string(stored.Config))
					assert.True(t, stored.CreatedAt.Equal(created), "created_at is %s", stored.CreatedAt)
				}

				// A clock that stands still makes the second update change nothing, which MySQL counts
				// as no row.
				now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
				still := db.Session(&gorm.Session{NowFunc: func() time.Time { return now }})
				update := func(id uint, description string, sent time.Time) time.Time {
					t.Helper()
					answered, err := way.update(t, still, id, description, sent)
					require.NoError(t, err)
					return answered
				}
				answered := update(template.ID, "changed", time.Time{})
				check(template.ID, "changed")
				assert.True(t, answered.Equal(created), "the answer says created_at is %s", answered)
				update(template.ID, "changed", time.Time{})
				check(template.ID, "changed")
				var rows int64
				require.NoError(t, db.Model(&ConfigTemplate{}).Count(&rows).Error)
				assert.EqualValues(t, 1, rows)

				// A row with no creation time keeps none: the zero time would store year 1, and MySQL
				// refuses it.
				require.NoError(t, db.Exec("UPDATE config_templates SET created_at = NULL WHERE id = ?", template.ID).Error)
				answered = update(template.ID, "no time", now)
				assert.True(t, answered.IsZero(), "the answer says created_at is %s", answered)
				var without int64
				require.NoError(t, db.Raw("SELECT COUNT(*) FROM config_templates WHERE id = ? AND created_at IS NULL "+
					"AND description = 'no time'", template.ID).Row().Scan(&without))
				assert.EqualValues(t, 1, without)

				count := func() (n int64) {
					t.Helper()
					require.NoError(t, db.Model(&ConfigTemplate{}).Count(&n).Error)
					return n
				}
				// An id with no row stores nothing, also when the request has the name of another
				// template: MySQL applied the insert to that row.
				refused := func(id uint) {
					t.Helper()
					_, err := way.update(t, still, id, "unwanted", time.Time{})
					assert.ErrorIs(t, err, configuration.ErrTemplateNotFound)
				}
				refused(template.ID + 100)
				assert.EqualValues(t, 1, count())
				var kept ConfigTemplate
				require.NoError(t, db.First(&kept, template.ID).Error)
				assert.Equal(t, "no time", kept.Description)

				// A row that is deleted between the read and the save stays deleted, with and without a
				// creation time.
				deletedBeforeSave := func(id uint) {
					t.Helper()
					require.NoError(t, still.Callback().Update().Before("gorm:update").Register("test:delete",
						func(d *gorm.DB) {
							assert.NoError(t, d.Session(&gorm.Session{NewDB: true}).
								Exec("DELETE FROM config_templates WHERE id = ?", id).Error)
						}))
					defer func() { require.NoError(t, still.Callback().Update().Remove("test:delete")) }()
					refused(id)
					assert.Zero(t, count())
				}
				deletedBeforeSave(template.ID)
				stamped := &ConfigTemplate{Name: "kept", Scope: "global",
					Config: json.RawMessage(`{"a":1}`), CreatedAt: created}
				require.NoError(t, db.Create(stamped).Error)
				deletedBeforeSave(stamped.ID)

				// Save inserts for a zero id, also when a row has that id. MySQL gives this row another
				// id, so it has no such row.
				require.NoError(t, db.Exec("INSERT INTO config_templates (id, name, scope, config) "+
					"VALUES (0, 'zero', 'global', '{}')").Error)
				refused(0)
				assert.EqualValues(t, 1, count())
			})
		}
	}
}
