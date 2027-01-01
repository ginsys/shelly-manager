package database

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/notification"
)

// Every value here is made up.
const (
	sealWord  = "made-up-word"
	sealLogin = "u:" + sealWord + "@h.example"
	// Compact: the json serializer of drift_detection_runs.results compacts what it is given.
	sealText = `{"pass":"` + sealWord + `","at":"` + sealLogin + `"}`
)

func TestSeal_SQLite(t *testing.T) { testSeal(t, sqliteUpgradeTargets()) }

func TestSealProviders(t *testing.T) { testSeal(t, serverUpgradeTargets()) }

func testSealKey(t *testing.T) *seal.Key {
	t.Helper()
	key, err := seal.NewKey(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	return key
}

func testSeal(t *testing.T, targets []upgradeTarget) {
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			// Each part gets an empty database, built by the real upgrade.
			open := func(t *testing.T) *gorm.DB {
				t.Helper()
				cfg := target.open(t)
				require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
				return openTarget(t, cfg)
			}
			keyed := func(t *testing.T) *gorm.DB {
				t.Helper()
				db := open(t)
				require.NoError(t, seal.Use(db, testSealKey(t), baseModels()...))
				return db
			}
			t.Run("every sealed column", func(t *testing.T) {
				for _, column := range writeSealedRows(t, keyed(t)) {
					assert.NotContains(t, column.stored, sealWord, column.name)
					assert.Contains(t, column.stored, "enc:v1:", column.name)
				}
			})
			t.Run("without a key", func(t *testing.T) {
				columns := writeSealedRows(t, open(t))
				require.Greater(t, len(columns), 40, "the walk found too few sealed columns to mean anything")
				for _, column := range columns {
					assert.Equal(t, column.written, column.stored, column.name)
					if target.name == "sqlite" && column.text {
						assert.Equal(t, "text", column.kind, column.name)
					}
				}
			})
			t.Run("writes of one column and of maps", func(t *testing.T) { testSealWrites(t, keyed(t), true) })
			t.Run("writes of one column and of maps without a key", func(t *testing.T) { testSealWrites(t, open(t), false) })
			if target.name == "postgresql" {
				t.Run("exec modes", func(t *testing.T) { testSealExecModes(t, target.open(t)) })
			}
			t.Run("views of a device", func(t *testing.T) { testSealViews(t, keyed(t)) })
			t.Run("copy and put back", func(t *testing.T) {
				from := keyed(t)
				columns := writeSealedRows(t, from)
				path := filepath.Join(t.TempDir(), "copy.db")
				copied, err := CopyToSQLite(context.Background(), from, path, testLogger(t))
				require.NoError(t, err)
				t.Cleanup(func() { _ = copied.Close() })
				for _, column := range columns {
					assert.Equal(t, column.stored, column.read(t, copied.GetDB()), "copy of %s", column.name)
				}

				// Put back over the same database, after every sealed column of it got another value.
				for _, column := range columns {
					require.NoError(t, from.Exec("UPDATE "+column.table+" SET "+column.column+" = '{}'").Error, column.name)
				}
				require.NoError(t, PutBack(context.Background(), from, copied.GetDB()))
				for _, column := range columns {
					if !keptOnPutBack(column.model) {
						assert.Equal(t, column.stored, column.read(t, from), "put back of %s", column.name)
					}
				}
			})
		})
	}
}

// In two of its modes pgx takes the type from the Go value, so sealed bytes would be stored as the hex
// of a bytea. The modes are those of testRawExecModes.
func testSealExecModes(t *testing.T, cfg provider.DatabaseConfig) {
	require.NoError(t, upgradeDatabase(openTarget(t, cfg), testLogger(t), upgradeSteps(), time.Minute))
	// A text is the right thing to hand over only while every sealed column is a text one.
	columns, err := SealedColumns(openTarget(t, cfg))
	require.NoError(t, err)
	for table, names := range columns {
		for _, name := range names {
			var kind string
			require.NoError(t, openTarget(t, cfg).Raw("SELECT data_type FROM information_schema.columns "+
				"WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?", table, name).Row().Scan(&kind))
			assert.Contains(t, []string{"text", "character varying"}, kind, "%s.%s", table, name)
		}
	}
	for _, mode := range []string{"cache_statement", "cache_describe", "describe_exec", "exec", "simple_protocol"} {
		withMode := cfg
		withMode.Options = map[string]string{"default_query_exec_mode": mode}
		maps.Copy(withMode.Options, cfg.Options)
		db := openTarget(t, withMode)
		require.NoError(t, seal.Use(db, testSealKey(t), baseModels()...))
		row := notification.NotificationChannel{Name: mode, Type: "webhook", Config: json.RawMessage(`{}`)}
		require.NoError(t, db.Create(&row).Error)
		check := func(name, what string) {
			t.Helper()
			var stored string
			require.NoError(t, db.Raw("SELECT config FROM notification_channels WHERE name = ?", name).Row().Scan(&stored))
			assert.True(t, json.Valid([]byte(stored)), "%s: %.20q", what, stored)
			assert.Contains(t, stored, "enc:v1:", what)
		}
		for kind, value := range map[string]any{"bytes": []byte(sealText), "raw": json.RawMessage(sealText)} {
			require.NoError(t, db.Model(&row).Update("config", value).Error)
			check(row.Name, mode+" write of "+kind)
			name := mode + " " + kind
			require.NoError(t, db.Model(&notification.NotificationChannel{}).
				Create(map[string]any{"name": name, "type": "webhook", "config": value}).Error)
			check(name, mode+" create of "+kind)
		}
	}
}

type sealedColumn struct {
	name, table, column, key string
	model                    any
	id                       any
	text                     bool // a column of plain text, which the database took as it was
	written, stored, kind    string
}

// read gives the column as it is stored.
func (c sealedColumn) read(t *testing.T, db *gorm.DB) string {
	t.Helper()
	var stored string
	require.NoError(t, db.Raw("SELECT "+c.column+" FROM "+c.table+" WHERE "+c.key+" = ?", c.id).Row().Scan(&stored), c.name)
	return stored
}

// sealedValue is a value of the field's type that holds the made-up word at a secret place.
func sealedValue(t *testing.T, field *schema.Field) any {
	t.Helper()
	switch {
	case field.IndirectFieldType == reflect.TypeOf(json.RawMessage(nil)):
		return json.RawMessage(sealText)
	case field.FieldType.Kind() == reflect.Pointer:
		text := sealText
		return &text
	case field.FieldType.Kind() == reflect.String:
		return sealText
	case field.FieldType == reflect.TypeOf(map[string]string(nil)):
		return map[string]string{"token": sealWord}
	case field.FieldType == reflect.TypeOf(map[string]any(nil)):
		return map[string]any{"pass": sealWord}
	case field.FieldType == reflect.TypeOf([]string(nil)):
		return []string{sealLogin}
	}
	require.Equal(t, reflect.Slice, field.FieldType.Kind(), "a sealed column of a new type: %s", field.Name)
	element := reflect.New(field.FieldType.Elem()).Elem()
	for i := range element.NumField() {
		if element.Field(i).Kind() == reflect.String {
			element.Field(i).SetString(sealLogin)
		}
	}
	return reflect.Append(reflect.MakeSlice(field.FieldType, 0, 1), element).Interface()
}

// writeSealedRows stores one record of every table with a sealed column through its model, reads it
// back the same way, and returns the columns with what is stored.
func writeSealedRows(t *testing.T, db *gorm.DB) []sealedColumn {
	t.Helper()
	ctx := context.Background()
	var columns []sealedColumn
	for _, model := range baseModels() {
		parsed, err := schema.Parse(model, &sync.Map{}, schema.NamingStrategy{})
		require.NoError(t, err)
		var sealed []*schema.Field
		for _, field := range parsed.Fields {
			if field.DBName != "" && seal.Sealed(field) {
				sealed = append(sealed, field)
			}
		}
		// The devices row is there for the references of the others.
		if len(sealed) == 0 && parsed.Table != "devices" {
			continue
		}
		row := reflect.New(parsed.ModelType)
		for _, field := range parsed.Fields {
			if field.DBName == "" || field.PrimaryKey {
				continue
			}
			var set any
			switch {
			case seal.Sealed(field):
				set = sealedValue(t, field)
			case field.FieldType == reflect.TypeOf(time.Time{}):
				set = time.Now()
			case field.FieldType.Kind() == reflect.String:
				set = "x"
			case field.FieldType.Kind() == reflect.Uint || field.FieldType.Kind() == reflect.Int:
				set = 1
			default:
				continue
			}
			require.NoError(t, field.Set(ctx, row.Elem(), set), "%s.%s", parsed.Table, field.DBName)
		}
		require.NoError(t, db.Omit(clause.Associations).Create(row.Interface()).Error, parsed.Table)
		id, _ := parsed.PrioritizedPrimaryField.ValueOf(ctx, row.Elem())
		key := parsed.PrioritizedPrimaryField.DBName

		read := reflect.New(parsed.ModelType)
		require.NoError(t, db.First(read.Interface(), key+" = ?", id).Error, "read of %s", parsed.Table)
		for _, field := range sealed {
			want := sealedValue(t, field)
			assert.Equal(t, want, field.ReflectValueOf(ctx, read.Elem()).Interface(), "%s.%s", parsed.Table, field.DBName)
			column := sealedColumn{name: parsed.Table + "." + field.DBName, table: parsed.Table, column: field.DBName,
				key: key, model: model, id: id, text: field.IndirectFieldType.Kind() == reflect.String}
			switch v := want.(type) {
			case json.RawMessage:
				column.written = string(v)
			case string:
				column.written = v
			case *string:
				column.written = *v
			default:
				text, err := json.Marshal(v)
				require.NoError(t, err)
				column.written = string(text)
			}
			column.stored = column.read(t, db)
			if db.Name() == "sqlite" {
				require.NoError(t, db.Raw("SELECT typeof("+field.DBName+") FROM "+parsed.Table+" WHERE "+key+" = ?", id).
					Row().Scan(&column.kind))
			}
			columns = append(columns, column)
		}
	}
	return columns
}

// The other structs that read a device's text open it too.
func testSealViews(t *testing.T, db *gorm.DB) {
	// MySQL takes no zero time.
	device := Device{MAC: "AA0000000001", Name: "made up", Settings: sealText, Overrides: sealText, DesiredConfig: sealText,
		LastSeen: time.Now()}
	require.NoError(t, db.Create(&device).Error)

	var plain configuration.Device
	require.NoError(t, db.First(&plain, device.ID).Error)
	assert.Equal(t, sealText, plain.Settings)

	var stored configuration.DbDevice
	require.NoError(t, db.First(&stored, device.ID).Error)
	assert.Equal(t, []string{sealText, sealText}, []string{stored.Overrides, stored.DesiredConfig})

	var listed []configuration.ListedDevice
	require.NoError(t, db.Table("devices").Select("id", "settings", "desired_config").Find(&listed).Error)
	require.Len(t, listed, 1)
	assert.Equal(t, []string{sealText, sealText}, []string{listed[0].Settings, listed[0].DesiredConfig})

	stored.Overrides = sealText
	require.NoError(t, db.Model(&configuration.DbDevice{ID: device.ID}).Updates(stored).Error)
	for _, column := range []string{"settings", "overrides", "desired_config"} {
		text := sealedColumn{name: column, table: "devices", column: column, key: "id", id: device.ID}.read(t, db)
		assert.NotContains(t, text, sealWord, column)
	}

	// The numbers of a run's result are read through its own struct.
	schedule := configuration.DriftDetectionSchedule{Name: "made up", CronSpec: "0 * * * *"}
	require.NoError(t, db.Create(&schedule).Error)
	require.NoError(t, db.Create(&configuration.DriftDetectionRun{ScheduleID: schedule.ID, Status: "completed",
		StartedAt: time.Now(), Results: json.RawMessage(`{"total":3,"in_sync":2,"drifted":1,"results":[{"pass":"` + sealWord + `"}]}`),
	}).Error)
	runs, err := configuration.NewService(db, testLogger(t)).ListDriftScheduleRuns(schedule.ID, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	require.NotNil(t, runs[0].Counts)
}
