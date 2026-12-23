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

// templateUpdate is one of the two ways a template is updated. update is given no creation time, as
// the callers of both have none to give.
type templateUpdate struct {
	name   string
	update func(t *testing.T, db *gorm.DB, id uint, description string) error
}

func templateUpdates() []templateUpdate {
	return []templateUpdate{
		{"repository", func(t *testing.T, db *gorm.DB, id uint, description string) error {
			return configuration.NewGormConfigRepository(db, testLogger(t)).UpdateTemplate(
				&configuration.ServiceConfigTemplate{ID: id, Name: "kept", Scope: "global",
					Description: description, Config: json.RawMessage(`{"a":2}`)})
		}},
		{"service", func(t *testing.T, db *gorm.DB, id uint, description string) error {
			return configuration.NewService(db, testLogger(t)).UpdateTemplate(
				&configuration.ConfigTemplate{ID: id, Name: "kept", Scope: "global",
					Description: description, Config: json.RawMessage(`{"a":2}`)})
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
				require.NoError(t, way.update(t, still, template.ID, "changed"))
				check(template.ID, "changed")
				require.NoError(t, way.update(t, still, template.ID, "changed"))
				check(template.ID, "changed")
				var rows int64
				require.NoError(t, db.Model(&ConfigTemplate{}).Count(&rows).Error)
				assert.EqualValues(t, 1, rows)

				// An id with no row is inserted, as before, with a creation time of its own.
				require.NoError(t, db.Delete(&ConfigTemplate{}, template.ID).Error)
				require.NoError(t, way.update(t, still, template.ID+100, "new"))
				var inserted ConfigTemplate
				require.NoError(t, db.First(&inserted, template.ID+100).Error)
				assert.Equal(t, "new", inserted.Description)
				assert.False(t, inserted.CreatedAt.IsZero(), "an inserted row has no creation time")
			})
		}
	}
}
