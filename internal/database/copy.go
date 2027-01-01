package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// ErrNewerDatabase reports that the database holds an upgrade step this server does not know, so a
// copy made here would lack what that step added.
var ErrNewerDatabase = errors.New("the database is of a newer version than this server")

// CopyToSQLite makes a new SQLite database at path that holds what the database db holds, and returns
// it open. The caller closes it. The tables are those of the models, built by our own upgrade, and
// every column of a model is copied as it is stored: no model hook, serializer or default changes a
// value. Stored exports are left out: they are copies, and can be large.
//
// The rows are read in one transaction, so the copy holds one moment of the database. Servers go on
// reading and writing rows, and a change to a table not read yet goes on: copyRows checks for one.
func CopyToSQLite(ctx context.Context, db *gorm.DB, path string, logger *logging.Logger) (*Manager, error) {
	if strings.Contains(path, "?") {
		return nil, fmt.Errorf("the path %s holds a \"?\", which the SQLite driver reads as its end: "+
			"change sync.export_base_dir or export.output_directory", path)
	}
	copied, err := openBackupFile(provider.DatabaseConfig{
		Provider: "sqlite", DSN: path, LogLevel: "silent",
		// Rows are written table by table, as the source holds them.
		Options: map[string]string{"foreign_keys": "OFF"},
	}, logger)
	if err != nil {
		return nil, fmt.Errorf("make an empty database: %w", err)
	}
	reached("copy upgraded", copied.GetDB())
	if err = copyRows(ctx, db.WithContext(ctx), copied.GetDB().WithContext(ctx)); err != nil {
		_ = copied.Close()
		if errors.Is(err, ErrNewerDatabase) {
			return nil, ErrNewerDatabase
		}
		return nil, provider.SealOperationError(err)
	}
	return copied, nil
}

func copyRows(ctx context.Context, from, to *gorm.DB) error {
	var options []*sql.TxOptions
	if from.Name() != "sqlite" {
		options = append(options, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	}
	err := from.Transaction(func(read *gorm.DB) error {
		// The first read fixes the moment.
		if err := knownSteps(read); err != nil {
			return err
		}
		return to.Transaction(func(write *gorm.DB) error {
			for _, model := range baseModels() {
				if err := copyTable(read, write, model, nil); err != nil {
					return err
				}
			}
			return copyKeyTable(read, write)
		})
	}, options...)
	if err != nil {
		return err
	}
	// Asked again after the transaction: a step that rewrites a table during the copy can leave it
	// empty for the transaction (PostgreSQL).
	return knownSteps(from.WithContext(ctx))
}

// copyKeyTable copies the key row of an encrypted database: without it no server can open the values of
// the copy. The table is not one of the models, so it is made here where the source has it.
func copyKeyTable(from, to *gorm.DB) error {
	if table, err := hasKeyTable(from); err != nil || !table {
		return err
	}
	if err := to.AutoMigrate(&EncryptionKey{}); err != nil {
		return err
	}
	return copyTable(from, to, &EncryptionKey{}, nil)
}

// knownSteps refuses a database whose record of upgrade steps is not the one this server makes.
func knownSteps(db *gorm.DB) error {
	var found []int
	if err := db.Raw("SELECT number FROM schema_steps ORDER BY number").Scan(&found).Error; err != nil {
		return fmt.Errorf("read the finished upgrade steps: %w", err)
	}
	var known []int
	for _, step := range upgradeSteps() {
		known = append(known, step.number)
	}
	if !slices.Equal(found, known) {
		return ErrNewerDatabase
	}
	return nil
}

// copyTable replaces the rows of the model's table in to, where an upgrade step may have written
// some, by those in from. ExportContent's table stays empty, and the history rows of those exports
// stay behind too. A zero time is written as NULL into the columns named in nullForZero.
func copyTable(from, to *gorm.DB, model any, nullForZero map[string]bool) error {
	statement := &gorm.Statement{DB: from}
	if err := statement.Parse(model); err != nil {
		return err
	}
	table := statement.Schema.Table
	quoted := to.Statement.Quote(table)
	if err := to.Exec("DELETE FROM " + quoted).Error; err != nil {
		return fmt.Errorf("empty %s: %w", table, err)
	}
	if _, stored := model.(*ExportContent); stored {
		return nil
	}

	names := statement.Schema.DBNames
	columns := make([]clause.Column, len(names))
	targets := make([]string, len(names))
	for i, name := range names {
		columns[i] = clause.Column{Name: name}
		targets[i] = to.Statement.Quote(name)
	}
	insert := "INSERT INTO " + quoted + " (" + strings.Join(targets, ",") + ") VALUES (" +
		strings.TrimSuffix(strings.Repeat("?,", len(names)), ",") + ")"

	query := from.Table(table).Clauses(clause.Select{Columns: columns})
	if _, history := model.(*ExportHistory); history {
		query = query.Where("export_id NOT IN (?)", from.Model(&ExportContent{}).Select("export_id"))
	}
	rows, err := query.Rows()
	if err != nil {
		return fmt.Errorf("read %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	values := make([]any, len(names))
	pointers := make([]any, len(names))
	for i := range values {
		pointers[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			return fmt.Errorf("read %s: %w", table, err)
		}
		for i, name := range names {
			field := statement.Schema.FieldsByDBName[name]
			values[i] = asSQLiteStores(field, values[i])
			// In two of pgx's modes a value's type comes from its Go type: bytes would be stored as hex.
			if text, ok := values[i].([]byte); ok && to.Name() == "postgres" && field.TagSettings["SERIALIZER"] == "rawtext" {
				values[i] = string(text)
			}
			if at, ok := values[i].(time.Time); ok && at.IsZero() && nullForZero[name] {
				values[i] = nil
			}
		}
		if err := to.Exec(insert, values...).Error; err != nil {
			return &RefusedRowError{Table: table, err: err}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read %s: %w", table, err)
	}
	reached("copied table", from)
	return nil
}

// writtenInUTC are the time columns that the server writes in UTC. A SQLite database holds a time as
// a text with its offset, and the drift scheduler compares these texts with UTC ones.
var writtenInUTC = map[string]bool{
	"drift_detection_schedules.next_run": true, "drift_detection_schedules.last_run": true,
	"drift_detection_runs.started_at": true, "drift_detection_runs.completed_at": true,
	"desired_config_history.created_at": true,
}

// asSQLiteStores gives a value the type that a SQLite installation's own write of the field has. The
// drivers differ: one returns a text as bytes, and a time in its own zone.
func asSQLiteStores(field *schema.Field, value any) any {
	// Raw bytes are stored as bytes, except by the json serializer, which writes a text.
	bytes := field.IndirectFieldType.Kind() == reflect.Slice && field.IndirectFieldType.Elem().Kind() == reflect.Uint8 &&
		field.TagSettings["SERIALIZER"] != "json"
	switch v := value.(type) {
	case int64:
		// SQLite and MySQL hand out a yes or no as a number, which PostgreSQL does not take.
		if field.DataType == schema.Bool {
			return v != 0
		}
	case []byte:
		if !bytes {
			return string(v)
		}
	case string:
		if bytes {
			return []byte(v)
		}
	case time.Time:
		// SQLite's text keeps no seconds of an offset, and old local offsets have them. The zero time
		// stays in UTC in every zone: west of Greenwich its local form is in the year 0.
		if _, offset := v.Local().Zone(); v.IsZero() || offset%60 != 0 || writtenInUTC[field.Schema.Table+"."+field.DBName] {
			return v.UTC()
		}
		return v.Local()
	}
	return value
}
