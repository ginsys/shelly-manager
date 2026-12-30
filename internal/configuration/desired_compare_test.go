package configuration

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// An encrypted column holds another text at each write (ginsys/shelly-manager#1220), so no write of the
// desired configuration may compare one in its SQL condition.
func TestDesiredWrites_CompareNoTextInSQL(t *testing.T) {
	db := historyDB(t)
	addHistoryDevice(t, db, 1, `{"a":1}`, "{}")
	var conditions []string
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:conditions", func(tx *gorm.DB) {
		if _, condition, ok := strings.Cut(tx.Statement.SQL.String(), " WHERE "); ok && tx.Statement.Table == "devices" {
			conditions = append(conditions, condition)
		}
	}))
	repo := NewGormConfigRepository(db, nil)
	read := DesiredRead{TemplateIDs: "[]", Overrides: "{}", Desired: `{"a":1}`}

	require.NoError(t, repo.SetDeviceDesiredConfigPending(1, read, json.RawMessage(`{"a":2}`)))
	read.Desired = `{"a":2}`
	require.NoError(t, repo.RollbackDeviceDesired(1, read,
		DesiredWrite{TemplateIDs: "[]", Overrides: `{"b":1}`, Desired: `{"a":3}`}, 5))
	set, err := repo.SetDeviceConfigAppliedIfDesired(1, `{"a":3}`)
	require.NoError(t, err)
	assert.True(t, set)

	require.Len(t, conditions, 3)
	for _, condition := range conditions {
		for _, column := range []string{"template_ids", "overrides", "desired_config"} {
			assert.NotContains(t, condition, column)
		}
	}
}

// A recompute that finds its own result already stored and pending has nothing left to do: another writer
// made the same change first.
func TestDesiredWrites_TheSameChangeStoredFirstIsDone(t *testing.T) {
	db := historyDB(t)
	addHistoryDevice(t, db, 1, `{"a":2}`, "{}")
	read := DesiredRead{TemplateIDs: "[]", Overrides: "{}", Desired: `{"a":1}`}

	require.NoError(t, NewGormConfigRepository(db, nil).SetDeviceDesiredConfigPending(1, read, json.RawMessage(`{"a":2}`)))

	assert.Empty(t, historyRows(t, db, 1))
}

// Another program writes the same SQLite file right after a write of the desired configuration read the
// device. SQLite has no row lock: it refuses the late write, the transaction runs again and reads the new
// row, so the other program's change is not lost.
func TestDesiredWrites_ASecondWriterIsNotOverwritten(t *testing.T) {
	read := DesiredRead{TemplateIDs: "[]", Overrides: "{}", Desired: `{"a":1}`}
	cases := []struct {
		name  string
		other map[string]any
		write func(t *testing.T, repo *GormConfigRepository)
	}{
		{name: "recompute", other: map[string]any{"overrides": `{"x":1}`}, write: func(t *testing.T, repo *GormConfigRepository) {
			assert.ErrorIs(t, repo.SetDeviceDesiredConfigPending(1, read, json.RawMessage(`{"a":2}`)), ErrDesiredChanged)
		}},
		{name: "rollback", other: map[string]any{"overrides": `{"x":1}`}, write: func(t *testing.T, repo *GormConfigRepository) {
			write := DesiredWrite{TemplateIDs: "[]", Overrides: `{"b":1}`, Desired: `{"a":2}`}
			assert.ErrorIs(t, repo.RollbackDeviceDesired(1, read, write, 5), ErrDesiredChanged)
		}},
		{name: "apply", other: map[string]any{"desired_config": `{"a":9}`}, write: func(t *testing.T, repo *GormConfigRepository) {
			set, err := repo.SetDeviceConfigAppliedIfDesired(1, `{"a":1}`)
			require.NoError(t, err)
			assert.False(t, set)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "devices.db")
			open := func() *gorm.DB {
				db, err := gorm.Open(sqlite.Open(path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"),
					&gorm.Config{Logger: logger.Discard})
				require.NoError(t, err)
				sqlDB, err := db.DB()
				require.NoError(t, err)
				t.Cleanup(func() { _ = sqlDB.Close() })
				return db
			}
			db, second := open(), open()
			require.NoError(t, db.AutoMigrate(&DbDevice{}, &DesiredConfigHistory{}))
			addHistoryDevice(t, db, 1, `{"a":1}`, "{}")
			written := false
			require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:second_writer", func(tx *gorm.DB) {
				if written || tx.Statement.Table != "devices" {
					return
				}
				written = true
				assert.NoError(t, second.Model(&DbDevice{}).Where("id = ?", 1).Updates(c.other).Error)
			}))

			c.write(t, NewGormConfigRepository(db, nil))

			require.True(t, written, "the second writer ran between the read and the write")
			row := deviceRow(t, second, 1)
			for column, value := range c.other {
				got := map[string]string{"overrides": row.Overrides, "desired_config": row.DesiredConfig}[column]
				assert.Equal(t, value, got, column)
			}
			assert.False(t, row.ConfigApplied)
			assert.Empty(t, historyRows(t, second, 1))
		})
	}
}
