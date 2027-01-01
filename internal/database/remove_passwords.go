package database

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/notification"
)

// removeBatch is how many rows are held at once.
const removeBatch = 200

// RemovePasswords takes every password, key and token out of the SQLite copy of a backup, and marks
// the copy. It changes the rows in place, so it is for a copy and never for a database that serves.
// The values that are left out stay in unused parts of this file: the backup is a new file made of it.
func RemovePasswords(ctx context.Context, db *gorm.DB) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, model := range baseModels() {
			parsed, err := schema.Parse(model, &sync.Map{}, tx.NamingStrategy)
			if err != nil {
				return err
			}
			for _, field := range parsed.Fields {
				if field.DBName == "" || !seal.Sealed(field) {
					continue
				}
				if err := removeFromColumn(tx, parsed.Table, field.DBName); err != nil {
					return fmt.Errorf("%s.%s: %w", parsed.Table, field.DBName, err)
				}
			}
		}
		// An old failed send quotes the address it was sent to.
		if _, err := notification.RemoveLegacyDeliveryErrors(tx); err != nil {
			return err
		}
		// Nothing encrypted is left, so a restore must not ask for the key. The table stays: the step that
		// made it does not run again, and without it no start would encrypt.
		table, err := hasKeyTable(tx)
		if err != nil {
			return err
		}
		if table {
			if err := tx.Exec("DELETE FROM encryption_key").Error; err != nil {
				return err
			}
		}
		return tx.Exec(fmt.Sprintf("PRAGMA application_id = %d", restore.NoPasswordsMark)).Error
	})
}

// removeFromColumn rewrites each value of a sealed column that holds something secret.
func removeFromColumn(db *gorm.DB, table, column string) error {
	rules := seal.RulesFor(table, column)
	query := "SELECT rowid, " + column + " FROM " + table + " WHERE rowid > ? ORDER BY rowid LIMIT ?"
	update := "UPDATE " + table + " SET " + column + " = ? WHERE rowid = ?"
	for last := int64(math.MinInt64); ; {
		rows, err := db.Raw(query, last, removeBatch).Rows()
		if err != nil {
			return err
		}
		// The new values by row, of the same Go type: a driver stores a text and bytes apart.
		changed := map[int64]any{}
		read := 0
		for rows.Next() {
			var value any
			if err = rows.Scan(&last, &value); err != nil {
				break
			}
			read++
			switch v := value.(type) {
			case string:
				if without := string(seal.Remove([]byte(v), rules)); without != v {
					changed[last] = without
				}
			case []byte:
				if without := seal.Remove(v, rules); string(without) != string(v) {
					changed[last] = without
				}
			}
		}
		// The rows are read to the end before the first write: a SQLite database has one connection.
		if readErr := errors.Join(err, rows.Err(), rows.Close()); readErr != nil {
			return readErr
		}
		for row, value := range changed {
			if err := db.Exec(update, value, row).Error; err != nil {
				return err
			}
		}
		if read < removeBatch {
			return nil
		}
	}
}

// forgetNoPasswords takes the mark of a file without passwords from a database that serves: it holds
// passwords again as soon as somebody types one, and so does each backup of it.
func forgetNoPasswords(db *gorm.DB) error {
	if db.Name() != "sqlite" {
		return nil
	}
	var mark int64
	if err := db.Raw("PRAGMA application_id").Scan(&mark).Error; err != nil || mark != restore.NoPasswordsMark {
		return err
	}
	return db.Exec("PRAGMA application_id = 0").Error
}
