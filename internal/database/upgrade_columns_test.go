package database

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Reads list their columns, so a column that a newer server adds interrupts no running server:
// PostgreSQL refuses a kept SELECT * once its table has one column more (SQLSTATE 0A000).
func TestUpgradeProviders_ReadsSurviveAnAddedColumn(t *testing.T) {
	for _, target := range serverUpgradeTargets() {
		t.Run(target.name, func(t *testing.T) {
			db := openServer(t, target.open(t)).GetDB()
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(1) // the second read finds what the first one left on the connection
			read := func(model any) error {
				rows := reflect.New(reflect.SliceOf(reflect.TypeOf(model).Elem()))
				return db.Find(rows.Interface()).Error
			}
			var tables []string
			for _, model := range baseModels() {
				require.NoError(t, read(model), "%T", model)
				statement := &gorm.Statement{DB: db}
				require.NoError(t, statement.Parse(model))
				tables = append(tables, statement.Table)
			}
			for _, table := range tables {
				if !db.Migrator().HasColumn(table, "probe") {
					require.NoError(t, db.Exec("ALTER TABLE "+table+" ADD COLUMN probe integer").Error)
				}
			}
			for _, model := range baseModels() {
				assert.NoError(t, read(model), "%T", model)
			}
		})
	}
}
