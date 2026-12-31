package database

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	// The pure-Go driver: the released binaries are built without CGO.
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/logging"
)

var (
	// ErrNotWholeBackup refuses an uploaded file that lacks a table or a column.
	ErrNotWholeBackup = errors.New("the file is not a whole backup")
	// ErrForeignObject refuses an uploaded file that holds something no backup holds.
	ErrForeignObject = errors.New("the file holds something a backup never holds")
)

// OpenUpload is OpenBackup for a file a person uploaded. Such a file can be anything, and putting it
// back empties every table it does not fill, so it must hold only tables and indexes, and all of what
// a backup of its own version holds. The oldest version a file is accepted from is v0.7.0-beta.0.
func OpenUpload(ctx context.Context, path, dir string, logger *logging.Logger) (*Manager, error) {
	return openChecked(ctx, path, dir, logger, checkUpload)
}

// RefuseForeignObjects returns ErrForeignObject for a file that holds more than tables and indexes:
// a trigger of it would run at a write.
func RefuseForeignObjects(db *gorm.DB) error {
	// Counted in the file: its catalog can be large. A table without a page of its own is virtual.
	var foreign int64
	if err := db.Raw("SELECT count(*) FROM sqlite_master WHERE type NOT IN ('table', 'index') " +
		"OR type = 'table' AND coalesce(rootpage, 0) = 0").Scan(&foreign).Error; err != nil {
		return fmt.Errorf("read what the file holds: %w", err)
	}
	if foreign > 0 {
		return ErrForeignObject
	}
	return nil
}

// checkUpload reads the unpacked file before anything writes to it.
func checkUpload(ctx context.Context, path string) error {
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		return fmt.Errorf("open the file: %w", err)
	}
	if pool, poolErr := db.DB(); poolErr == nil {
		defer func() { _ = pool.Close() }()
	}
	db = db.WithContext(ctx)

	if err = RefuseForeignObjects(db); err != nil {
		return err
	}

	recorded, err := finishedSteps(db)
	if err != nil {
		return err
	}
	asked := askedOfAFile(recorded)
	// The upgrade writes to the record of the steps, where the file has one.
	if db.Migrator().HasTable("schema_steps") {
		asked["schema_steps"] = map[string]bool{"number": true, "name": true, "finished_at": true}
	}
	for table, columns := range asked {
		var held []string
		// lower() of SQLite folds what SQLite takes as the same name: A to Z only.
		if err := db.Raw("SELECT lower(name) FROM pragma_table_info(?)", table).Scan(&held).Error; err != nil {
			return fmt.Errorf("read the columns of %s: %w", table, err)
		}
		found := 0
		for _, name := range held {
			if columns[name] {
				found++
			}
		}
		if found < len(columns) {
			return ErrNotWholeBackup
		}
	}
	return nil
}

// askedOfAFile names the tables and columns that a file with these finished steps holds: those of the
// models, without what a step added that the file does not record.
func askedOfAFile(recorded map[int]bool) map[string]map[string]bool {
	asked := map[string]map[string]bool{}
	add := func(table, column string) {
		if asked[table] == nil {
			asked[table] = map[string]bool{}
		}
		asked[table][column] = true
	}
	parsed := &sync.Map{}
	for _, model := range baseModels() {
		// A model that cannot be parsed asks for nothing: TestOpenUpload_EveryStepSaysWhatItAdds fails.
		if described, err := schema.Parse(model, parsed, schema.NamingStrategy{}); err == nil {
			for _, column := range described.DBNames {
				add(described.Table, column)
			}
		}
	}
	for _, step := range upgradeSteps() {
		for _, name := range step.adds {
			table, column, one := strings.Cut(name, ".")
			switch {
			case recorded[step.number] && one:
				add(table, column) // also a table that no model has
			case recorded[step.number]:
			case one:
				delete(asked[table], column)
			default:
				delete(asked, table)
			}
		}
	}
	return asked
}
