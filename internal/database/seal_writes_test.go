package database

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// testSealWrites writes the columns that take a text in every form gorm has for a single column or a
// map, which it builds without the serializers.
func testSealWrites(t *testing.T, db *gorm.DB, keyed bool) {
	text := sealText
	values := map[string]any{"string": sealText, "pointer": &text, "bytes": []byte(sealText), "raw": json.RawMessage(sealText)}
	where := func(c sealedColumn) *gorm.DB {
		return db.Model(reflect.New(reflect.TypeOf(c.model).Elem()).Interface()).Where(c.key+" = ?", c.id)
	}
	forms := map[string]func(c sealedColumn, value any) error{
		"Update":        func(c sealedColumn, v any) error { return where(c).Update(c.column, v).Error },
		"UpdateColumn":  func(c sealedColumn, v any) error { return where(c).UpdateColumn(c.column, v).Error },
		"Updates":       func(c sealedColumn, v any) error { return where(c).Updates(map[string]any{c.column: v}).Error },
		"UpdateColumns": func(c sealedColumn, v any) error { return where(c).UpdateColumns(map[string]any{c.column: v}).Error },
		"table only": func(c sealedColumn, v any) error {
			return db.Table(c.table).Where(c.key+" = ?", c.id).Updates(map[string]any{c.column: v}).Error
		},
	}
	// check reads the column as it is stored, and puts another value there for the next write.
	check := func(c sealedColumn, what string) {
		t.Helper()
		stored := c.read(t, db)
		if keyed {
			assert.NotContains(t, stored, sealWord, "%s %s", c.name, what)
			assert.Contains(t, stored, "enc:v1:", "%s %s", c.name, what)
		} else {
			assert.Equal(t, sealText, stored, "%s %s", c.name, what)
		}
		require.NoError(t, db.Exec("UPDATE "+c.table+" SET "+c.column+" = '{}' WHERE "+c.key+" = ?", c.id).Error)
	}
	tested := 0
	for _, column := range writeSealedRows(t, db) {
		// The other sealed columns take no text in a map.
		if column.written != sealText {
			continue
		}
		tested++
		for form, write := range forms {
			for kind, value := range values {
				require.NoError(t, write(column, value), "%s %s of a %s", column.name, form, kind)
				// SQLite keeps a text and bytes apart: a key changes nothing of that.
				if db.Name() == "sqlite" {
					var stored string
					require.NoError(t, db.Raw("SELECT typeof("+column.column+") FROM "+column.table+
						" WHERE "+column.key+" = ?", column.id).Row().Scan(&stored))
					want := "text"
					if kind == "bytes" || kind == "raw" {
						want = "blob"
					}
					assert.Equal(t, want, stored, "%s %s of a %s", column.name, form, kind)
				}
				check(column, form+" of a "+kind)
				assert.Equal(t, sealText, text, "the caller's value changed")
			}
		}
	}
	require.Greater(t, tested, 15, "too few columns take a text to mean anything")

	// A map that creates rows, one and several, and the caller's own map and model.
	template := func(name string) map[string]any {
		return map[string]any{"name": name, "scope": "global", "device_type": "all", "config": sealText}
	}
	one := template("made-up-1")
	several := []map[string]any{template("made-up-2"), template("made-up-3")}
	require.NoError(t, db.Model(&ConfigTemplate{}).Create(one).Error)
	require.NoError(t, db.Table("config_templates").Create(&several).Error)
	var created []string
	require.NoError(t, db.Raw("SELECT config FROM config_templates WHERE name LIKE 'made-up-%'").Scan(&created).Error)
	require.Len(t, created, 3)
	for _, stored := range created {
		if keyed {
			assert.NotContains(t, stored, sealWord, "create from a map")
		} else {
			assert.Equal(t, sealText, stored, "create from a map")
		}
	}
	assert.Equal(t, sealText, one["config"], "the caller's map changed")
	assert.Equal(t, sealText, several[0]["config"], "the caller's map changed")

	device := Device{MAC: "AA0000000002", Name: "made up"}
	device.LastSeen = device.CreatedAt
	require.NoError(t, db.Omit("LastSeen").Create(&device).Error)
	stored := sealedColumn{name: "devices.overrides", table: "devices", column: "overrides", key: "id", id: device.ID}
	held := configuration.DbDevice{ID: device.ID}
	require.NoError(t, db.Model(&held).Update("overrides", sealText).Error)
	assert.Equal(t, sealText, held.Overrides, "the caller's model does not hold what was written")
	check(stored, "the caller's model")

	// A struct that is not the model's has fields without the serializers.
	type other struct{ Overrides string }
	require.NoError(t, db.Model(&held).Updates(other{Overrides: sealText}).Error)
	check(stored, "a struct that is not the model's")
	require.NoError(t, db.Table("devices").Where("id = ?", device.ID).Updates(&other{Overrides: sealText}).Error)
	check(stored, "such a struct, table only")
	type otherTemplate struct{ Name, Scope, DeviceType, Config string }
	require.NoError(t, db.Table("config_templates").Create(&otherTemplate{"other-1", "global", "all", sealText}).Error)
	var config string
	require.NoError(t, db.Raw("SELECT config FROM config_templates WHERE name = 'other-1'").Row().Scan(&config))
	if keyed {
		assert.NotContains(t, config, sealWord, "create from another struct")
	} else {
		assert.Equal(t, sealText, config, "create from another struct")
	}

	// A SET that the caller built goes in encrypted, and once, also where the chain is used again.
	chain := db.Model(&held).Where("id = ?", device.ID).
		Clauses(clause.Set{{Column: clause.Column{Name: "overrides"}, Value: sealText}}).Session(&gorm.Session{})
	for range 2 {
		require.NoError(t, chain.Updates(&configuration.DbDevice{}).Error)
	}
	var again configuration.DbDevice
	require.NoError(t, db.First(&again, device.ID).Error)
	assert.Equal(t, sealText, again.Overrides, "encrypted twice")
	check(stored, "a SET of the caller")

	// NULL and the empty text stay as they are.
	for _, value := range []any{nil, (*string)(nil), []byte(nil), json.RawMessage(nil), ""} {
		require.NoError(t, db.Model(&held).Update("overrides", value).Error)
		var got *string
		require.NoError(t, db.Raw("SELECT overrides FROM devices WHERE id = ?", device.ID).Row().Scan(&got))
		if value == "" {
			require.NotNil(t, got)
			assert.Empty(t, *got)
		} else {
			assert.Nil(t, got)
		}
	}

	// MySQL also takes a column named with its table.
	if db.Name() == "mysql" {
		require.NoError(t, db.Table("devices").Where("id = ?", device.ID).Updates(map[string]any{"devices.overrides": sealText}).Error)
		check(stored, "a name with its table")
	}

	// FirstOrCreate builds what Assign gives from a struct before the callbacks, so no key to seal is with
	// it: on a row that is there the write fails, and stores nothing. A row read leaves a key that only
	// opens.
	scanned := db.Table("devices").Select("id").Scan(new(uint))
	require.NoError(t, scanned.Error)
	for what, from := range map[string]*gorm.DB{"as it is": db, "after a row read": db.WithContext(scanned.Statement.Context)} {
		require.NoError(t, db.Model(&held).Update("overrides", "{}").Error)
		early := from.Where("id = ?", device.ID).Assign(configuration.DbDevice{Overrides: sealText}).
			FirstOrCreate(&configuration.DbDevice{}).Error
		if !keyed {
			require.NoError(t, early, what)
			assert.Equal(t, sealText, stored.read(t, db), what)
			continue
		}
		assert.NotContains(t, stored.read(t, db), sealWord, "a value built before the callbacks, %s", what)
		require.ErrorContains(t, early, "devices.overrides", what)
		assert.NotContains(t, early.Error(), sealWord, what)
	}

	// SQLite and MySQL also take a column name in capitals.
	if db.Name() != "postgres" {
		require.NoError(t, db.Table("devices").Where("id = ?", device.ID).Updates(map[string]any{"Overrides": sealText}).Error)
		check(stored, "a name in capitals")
	}
	if !keyed {
		return
	}

	// What cannot be encrypted is not written, and the error says nothing of the value.
	require.NoError(t, db.Model(&held).Update("overrides", "{}").Error)
	for kind, value := range map[string]any{"an expression": gorm.Expr("?", sealText), "a number": 5,
		"a map": map[string]any{"pass": sealWord}} {
		err := db.Model(&held).Updates(map[string]any{"overrides": value}).Error
		require.Error(t, err, kind)
		assert.Contains(t, err.Error(), "devices.overrides", kind)
		assert.NotContains(t, err.Error(), sealWord, kind)
		assert.Equal(t, "{}", stored.read(t, db), kind)
	}

	// Nor does a serializer of gorm's own, which would store the word as it is.
	type gobbed struct {
		Overrides string `gorm:"serializer:gob"`
	}
	err := db.Model(&held).Updates(gobbed{Overrides: sealText}).Error
	require.Error(t, err)
	assert.Contains(t, err.Error(), "devices.overrides")
	assert.Equal(t, "{}", stored.read(t, db))

	// A transaction that is repeated writes the same values again: they are encrypted once.
	tries := 0
	require.NoError(t, provider.RepeatTransaction(db, func(tx *gorm.DB) error {
		tries++
		values := map[string]any{"overrides": sealText}
		for range 2 {
			if err := tx.Model(&configuration.DbDevice{}).Where("id = ?", device.ID).Updates(values).Error; err != nil {
				return err
			}
		}
		if tries == 1 {
			return busy{}
		}
		return nil
	}))
	require.Equal(t, 2, tries)
	var read configuration.DbDevice
	require.NoError(t, db.First(&read, device.ID).Error)
	assert.Equal(t, sealText, read.Overrides)
}

// busy is SQLite's lock error, which RepeatTransaction tries again.
type busy struct{}

func (busy) Error() string { return "database is locked" }
func (busy) Code() int     { return 5 }
