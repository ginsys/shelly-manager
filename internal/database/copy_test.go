package database

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/notification"
)

// seededTime has no finer part than the milliseconds that MySQL keeps.
var seededTime = time.Date(2025, 3, 4, 5, 6, 7, 123000000, time.UTC)

// fill gives v a value that is not the zero value of its type, so a column that a copy drops shows.
// The value holds n, the column's position, so two columns that a copy swaps show as well; a row
// number or a reference to one stays 7, so the references hold. A new column of a model gets a value
// without a change here.
func fill(v reflect.Value, name string, n int) {
	switch {
	case v.Type() == reflect.TypeOf(time.Time{}):
		v.Set(reflect.ValueOf(seededTime.Add(time.Duration(n) * time.Millisecond)))
	case v.Type() == reflect.TypeOf(json.RawMessage{}):
		v.SetBytes([]byte(`{"a":"é ' ?","n":` + strconv.Itoa(n) + `}`))
	default:
		number := 7 + n
		if strings.HasSuffix(name, "ID") {
			number = 7
		}
		switch v.Kind() {
		case reflect.String:
			// Short enough for the columns of 16 characters.
			v.SetString(`{"a":"é ' ?"}` + strconv.Itoa(n))
		case reflect.Bool:
			v.SetBool(true)
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			v.SetInt(int64(number))
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			v.SetUint(uint64(number))
		case reflect.Float32, reflect.Float64:
			v.SetFloat(1.5 + float64(n))
		case reflect.Pointer:
			v.Set(reflect.New(v.Type().Elem()))
			fill(v.Elem(), name, n)
		case reflect.Slice:
			v.Set(reflect.MakeSlice(v.Type(), 1, 1))
			fill(v.Index(0), name, n)
		case reflect.Map:
			key, value := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
			fill(key, name, n)
			fill(value, name, n)
			v.Set(reflect.MakeMap(v.Type()))
			v.SetMapIndex(key, value)
		case reflect.Struct:
			for i := range v.NumField() {
				if v.Type().Field(i).IsExported() {
					fill(v.Field(i), v.Type().Field(i).Name, n)
				}
			}
		case reflect.Interface:
			v.Set(reflect.ValueOf("v"))
		}
	}
}

// seed writes one row into the table of every model, each column with a value, and a second device
// that holds NULL and empty texts. It writes as the program does, through the models.
func seed(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, model := range baseModels() {
		statement := &gorm.Statement{DB: db}
		require.NoError(t, statement.Parse(model))
		row := reflect.New(reflect.TypeOf(model).Elem())
		for n, field := range statement.Schema.Fields {
			if field.DBName != "" {
				fill(field.ReflectValueOf(context.Background(), row.Elem()), field.Name, n)
			}
		}
		// An upgrade step can have written a row here.
		require.NoError(t, db.Exec("DELETE FROM "+statement.Schema.Table).Error)
		require.NoError(t, db.Omit(clause.Associations).Create(row.Interface()).Error, statement.Schema.Table)
		// The columns a create leaves out (gorm "->") are written by name.
		for n, field := range statement.Schema.Fields {
			if field.DBName != "" && !field.Creatable {
				value := reflect.New(field.FieldType).Elem()
				fill(value, field.Name, n)
				require.NoError(t, db.Exec("UPDATE "+statement.Schema.Table+" SET "+field.DBName+" = ?",
					reflect.Indirect(value).Interface()).Error)
			}
		}
	}
	// A column left empty here would hide that a copy drops it.
	for _, model := range baseModels() {
		table, rows := tableContent(t, db, model)
		require.Len(t, rows, 1, table)
		require.NotContains(t, rows[0], "=NULL", table)
	}
	require.NoError(t, db.Exec("INSERT INTO devices (id, mac, name, settings, created_at, updated_at) VALUES (8, NULL, '', NULL, ?, ?)",
		seededTime, seededTime).Error)
}

// tableContent reads every row of a table, each value in a form that does not depend on the driver.
func tableContent(t *testing.T, db *gorm.DB, model any) (table string, rows []string) {
	t.Helper()
	statement := &gorm.Statement{DB: db}
	require.NoError(t, statement.Parse(model))
	columns := make([]clause.Column, len(statement.Schema.DBNames))
	for i, name := range statement.Schema.DBNames {
		columns[i] = clause.Column{Name: name}
	}
	result, err := db.Table(statement.Schema.Table).Clauses(clause.Select{Columns: columns}).Rows()
	require.NoError(t, err)
	defer func() { require.NoError(t, result.Close()) }()
	for result.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		require.NoError(t, result.Scan(pointers...))
		parts := make([]string, len(values))
		for i, value := range values {
			field := statement.Schema.FieldsByDBName[columns[i].Name]
			switch v := value.(type) {
			case nil:
				value = "NULL"
			case []byte:
				value = fmt.Sprintf("%q", v)
			case string:
				value = fmt.Sprintf("%q", v)
				// PostgreSQL hands out a numeric column as its digits, which the server reads as a number.
				if field.DataType == schema.Float {
					number, parseErr := strconv.ParseFloat(v, 64)
					require.NoError(t, parseErr)
					value = number
				}
			case time.Time:
				value = v.UTC().Format(time.RFC3339Nano)
			case bool:
				value = map[bool]int{false: 0, true: 1}[v]
			}
			// A text column holds a number's digits as a text, never as a number.
			parts[i] = fmt.Sprintf("%s=%v", field.DBName, value)
		}
		rows = append(rows, strings.Join(parts, " "))
	}
	require.NoError(t, result.Err())
	sort.Strings(rows)
	return statement.Schema.Table, rows
}

// columnTypes is the storage class of every column of a SQLite database's first rows.
func columnTypes(t *testing.T, db *gorm.DB) map[string]string {
	t.Helper()
	types := map[string]string{}
	for _, model := range baseModels() {
		if _, ok := model.(*ExportContent); ok {
			continue
		}
		statement := &gorm.Statement{DB: db}
		require.NoError(t, statement.Parse(model))
		for _, column := range statement.Schema.DBNames {
			var found []string
			require.NoError(t, db.Raw("SELECT typeof("+column+") FROM "+statement.Schema.Table+" ORDER BY 1").Scan(&found).Error)
			types[statement.Schema.Table+"."+column] = strings.Join(found, ",")
		}
	}
	return types
}

type copySource struct {
	name string
	open func(t *testing.T) provider.DatabaseConfig
}

func copySources() []copySource {
	sources := []copySource{{name: "sqlite", open: func(t *testing.T) provider.DatabaseConfig {
		return provider.DatabaseConfig{Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "source.db")}
	}}}
	for _, target := range serverUpgradeTargets() {
		sources = append(sources, copySource{name: target.name, open: target.open})
	}
	return sources
}

func copyOf(t *testing.T, db *gorm.DB) (*Manager, error) {
	t.Helper()
	copied, err := CopyToSQLite(context.Background(), db, filepath.Join(t.TempDir(), "copy.db"), testLogger(t))
	if copied != nil {
		t.Cleanup(func() { _ = copied.Close() })
	}
	return copied, err
}

// atPoint runs do once, the first time the copy reaches point.
func atPoint(t *testing.T, point string, do func(db *gorm.DB)) {
	t.Helper()
	t.Cleanup(func() { upgradeHook = nil })
	done := false
	upgradeHook = func(at string, db *gorm.DB) {
		if at == point && !done {
			done = true
			do(db)
		}
	}
}

func TestCopyToSQLite_EveryTableAndColumn(t *testing.T) {
	native := openServer(t, copySources()[0].open(t)).GetDB()
	seed(t, native)
	wantTypes := columnTypes(t, native)

	for _, source := range copySources() {
		t.Run(source.name, func(t *testing.T) {
			db := openServer(t, source.open(t)).GetDB()
			seed(t, db)
			copied, err := copyOf(t, db)
			require.NoError(t, err)

			for _, model := range baseModels() {
				table, want := tableContent(t, db, model)
				_, got := tableContent(t, copied.GetDB(), model)
				require.NotEmpty(t, want, table)
				if table == "export_contents" {
					assert.Empty(t, got, "stored exports are copies and are left out")
					continue
				}
				assert.Equal(t, want, got, table)
			}
			assert.Equal(t, wantTypes, columnTypes(t, copied.GetDB()))

			have, err := db.Migrator().GetTables()
			require.NoError(t, err)
			tables, err := copied.GetDB().Migrator().GetTables()
			require.NoError(t, err)
			assert.Subset(t, append(have, "sqlite_sequence"), tables)
			// A table without a model is not copied, so each one is named here with a reason: the upgrade
			// writes the first two, the third says who runs now, the fourth is SQLite's own, and the key
			// table is copied by copyKeyTable.
			known := []string{"schema_steps", "server_requirement", "running_servers", "sqlite_sequence", "encryption_key"}
			for _, model := range baseModels() {
				table, _ := tableContent(t, db, model)
				known = append(known, table)
			}
			assert.Subset(t, known, have)
			var running int64
			require.NoError(t, copied.GetDB().Table("running_servers").Count(&running).Error)
			assert.Zero(t, running)

			// The restore of a SQLite installation takes the file, and a server on it answers.
			file := filepath.Join(t.TempDir(), "backup.sqlite")
			out, err := os.Create(file)
			require.NoError(t, err)
			backups, ok := copied.GetProvider().(provider.BackupProvider)
			require.True(t, ok)
			_, err = backups.CreateBackup(context.Background(), provider.BackupConfig{BackupPath: file, Output: out})
			require.NoError(t, err)
			require.NoError(t, out.Close())
			live := filepath.Join(t.TempDir(), "shelly.db")
			require.NoError(t, restore.Stage(context.Background(), live, file, "copy", false))
			require.True(t, restore.ApplyPending(live, testLogger(t)))
			restored := openServer(t, provider.DatabaseConfig{Provider: "sqlite", DSN: live})
			for _, model := range []any{&Device{}, &ConfigTemplate{}, &notification.NotificationChannel{}} {
				table, want := tableContent(t, db, model)
				_, got := tableContent(t, restored.GetDB(), model)
				assert.Equal(t, want, got, table)
			}
		})
	}
}

// Before 1892 Brussels was 17 minutes and 30 seconds east of Greenwich, and SQLite's text keeps no
// seconds of an offset.
func TestCopyToSQLite_AZeroTimeStaysZero(t *testing.T) {
	old := time.Date(1880, 1, 1, 12, 0, 0, 0, time.UTC)
	brussels, err := time.LoadLocation("Europe/Brussels")
	require.NoError(t, err)
	local := time.Local
	t.Cleanup(func() { time.Local = local })

	// The second zone is west of Greenwich with no seconds: its local zero time is in the year 0.
	for _, zone := range []*time.Location{brussels, time.FixedZone("west", -5*60*60)} {
		for _, source := range copySources() {
			// MySQL refuses to store a zero time (error 1292), so a copy meets none there.
			if source.name == "mysql" {
				continue
			}
			t.Run(zone.String()+"/"+source.name, func(t *testing.T) {
				time.Local = zone
				db := openServer(t, source.open(t)).GetDB()
				require.NoError(t, db.Create(&Device{IP: "192.0.2.1", MAC: "AA0000000001", Name: "kitchen"}).Error)
				require.NoError(t, db.Create(&Device{IP: "192.0.2.2", MAC: "AA0000000002", Name: "hall", LastSeen: old}).Error)

				copied, err := copyOf(t, db)
				require.NoError(t, err)

				var devices []Device
				require.NoError(t, copied.GetDB().Order("mac").Find(&devices).Error)
				require.Len(t, devices, 2)
				assert.True(t, devices[0].LastSeen.IsZero(), devices[0].LastSeen)
				assert.True(t, old.Equal(devices[1].LastSeen), devices[1].LastSeen)
				// A year 0 would read back as zero too, so the stored text is read.
				var stored string
				require.NoError(t, copied.GetDB().Raw("SELECT CAST(last_seen AS TEXT) FROM devices ORDER BY mac LIMIT 1").
					Scan(&stored).Error)
				assert.Contains(t, stored, "0001-01-01")
			})
		}
	}
}

// The SQLite driver reads a path only up to a "?", so the copy would be written somewhere else.
func TestCopyToSQLite_RefusesAPathTheDriverWouldCut(t *testing.T) {
	db := openServer(t, copySources()[0].open(t)).GetDB()
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "a?b"), 0o700))

	_, err := CopyToSQLite(context.Background(), db, filepath.Join(dir, "a?b", "copy.db"), testLogger(t))

	require.ErrorContains(t, err, "sync.export_base_dir")
	assert.NoFileExists(t, filepath.Join(dir, "a"))
}

func TestCopyToSQLite_HoldsOneMoment(t *testing.T) {
	for _, source := range copySources() {
		t.Run(source.name, func(t *testing.T) {
			cfg := source.open(t)
			db := openServer(t, cfg).GetDB()
			seed(t, db)
			other := openTarget(t, cfg)
			wrote := false
			atPoint(t, "copied table", func(*gorm.DB) {
				// The last table that is copied, written while the first is done.
				require.NoError(t, other.Exec("UPDATE base_templates SET template_id = 99").Error)
				require.NoError(t, other.Exec("DELETE FROM drift_trends").Error)
				wrote = true
			})

			copied, err := copyOf(t, db)
			require.NoError(t, err)
			require.True(t, wrote)
			var trends, template int64
			require.NoError(t, copied.GetDB().Table("drift_trends").Count(&trends).Error)
			assert.Equal(t, int64(1), trends)
			require.NoError(t, copied.GetDB().Table("base_templates").Select("template_id").Scan(&template).Error)
			assert.Equal(t, int64(7), template)
		})
	}
}

// A step may write a row into the new file; the copy holds the source's rows, not that one.
func TestCopyToSQLite_ReplacesRowsOfTheUpgrade(t *testing.T) {
	db := openServer(t, copySources()[0].open(t)).GetDB()
	require.NoError(t, db.Create(&WebSocketKey{Hash: "switch", ExpiresAt: 2}).Error)
	wrote := false
	atPoint(t, "copy upgraded", func(fresh *gorm.DB) {
		require.NoError(t, fresh.Create(&WebSocketKey{Hash: "switch", ExpiresAt: 1}).Error)
		require.NoError(t, fresh.Create(&WebSocketKey{Hash: "of the new file", ExpiresAt: 1}).Error)
		wrote = true
	})

	copied, err := copyOf(t, db)
	require.NoError(t, err)
	require.True(t, wrote)
	_, want := tableContent(t, db, &WebSocketKey{})
	_, got := tableContent(t, copied.GetDB(), &WebSocketKey{})
	assert.Equal(t, want, got)
}

// The server writes these times in UTC and compares a SQLite database's texts with UTC ones, so a
// copy that wrote them in the local zone would run each schedule early or late by the offset.
func TestCopyToSQLite_KeepsTimesInUTC(t *testing.T) {
	local := time.Local
	t.Cleanup(func() { time.Local = local })
	for _, source := range copySources() {
		t.Run(source.name, func(t *testing.T) {
			time.Local = time.FixedZone("east", 2*60*60)
			db := openServer(t, source.open(t)).GetDB()
			at := seededTime.UTC()
			require.NoError(t, db.Create(&configuration.DriftDetectionSchedule{
				Name: "nightly", CronSpec: "0 3 * * *", NextRun: &at, LastRun: &at}).Error)
			require.NoError(t, db.Create(&configuration.DriftDetectionRun{ScheduleID: 1, StartedAt: at, CompletedAt: &at}).Error)
			require.NoError(t, db.Create(&configuration.DesiredConfigHistory{DeviceID: 1, Action: "import", ChangedBy: "system", CreatedAt: at}).Error)

			copied, err := copyOf(t, db)
			require.NoError(t, err)

			for _, column := range []string{
				"drift_detection_schedules.next_run", "drift_detection_schedules.last_run",
				"drift_detection_runs.started_at", "drift_detection_runs.completed_at",
				"desired_config_history.created_at",
			} {
				table, name, _ := strings.Cut(column, ".")
				var stored string
				// The row of the scheduled check, which every database has, holds no time yet.
				require.NoError(t, copied.GetDB().Raw(
					"SELECT CAST("+name+" AS TEXT) FROM "+table+" WHERE "+name+" IS NOT NULL").Scan(&stored).Error)
				assert.Contains(t, stored, "05:06:07.123+00:00", column)
			}
		})
	}
}

// The copy leaves the stored export files out, so it leaves out their history rows too: after a
// restore they would offer a download that is not there.
func TestCopyToSQLite_LeavesOutHistoryOfStoredExports(t *testing.T) {
	for _, source := range copySources() {
		t.Run(source.name, func(t *testing.T) {
			db := openServer(t, source.open(t)).GetDB()
			require.NoError(t, db.Create(&ExportHistory{ExportID: "stored", PluginName: "backup", Success: true}).Error)
			require.NoError(t, db.Create(&ExportContent{ExportID: "stored", Content: []byte("x")}).Error)
			require.NoError(t, db.Create(&ExportHistory{ExportID: "on disk", PluginName: "backup", Success: true}).Error)

			copied, err := copyOf(t, db)
			require.NoError(t, err)

			var ids []string
			require.NoError(t, copied.GetDB().Model(&ExportHistory{}).Pluck("export_id", &ids).Error)
			assert.Equal(t, []string{"on disk"}, ids)
		})
	}
}

// A database that a newer server has upgraded holds what this server does not copy.
func TestCopyToSQLite_RefusesANewerDatabase(t *testing.T) {
	const newer = "INSERT INTO schema_steps (number, name, finished_at) VALUES (999, 'later', 0)"
	for _, source := range copySources() {
		for _, moment := range []string{"before the copy", "during the copy"} {
			t.Run(source.name+"/"+moment, func(t *testing.T) {
				cfg := source.open(t)
				db := openServer(t, cfg).GetDB()
				seed(t, db)
				other := openTarget(t, cfg)
				upgrade := func(*gorm.DB) { require.NoError(t, other.Exec(newer).Error) }
				if moment == "before the copy" {
					upgrade(nil)
				} else {
					atPoint(t, "copied table", upgrade)
				}

				copied, err := copyOf(t, db)
				require.ErrorIs(t, err, ErrNewerDatabase)
				assert.Nil(t, copied)
			})
		}
	}
}
