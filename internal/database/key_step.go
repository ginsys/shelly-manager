package database

import (
	"fmt"
	"regexp"
	"strings"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// keyStep is the step that lets stored passwords be encrypted. A server without it does not know the
// key row, so from v0.7.0-beta.1 on it does not join a database that has the step.
const keyStep = 22

// createKeyTable is step 22: the table of the key row, without which nothing is encrypted. A sealed
// value is longer than its text, so on MySQL each sealed column becomes LONGTEXT.
func createKeyTable(db *gorm.DB, _ *logging.Logger) error {
	if err := db.AutoMigrate(&EncryptionKey{}); err != nil {
		return provider.SealOperationError(err)
	}
	if db.Name() != "mysql" {
		return nil
	}
	return provider.SealOperationError(widenSealedColumns(db, true))
}

// widenSealedColumns changes the type of every sealed column that is not LONGTEXT, one statement for
// each table. MySQL drops what MODIFY does not name, so the column is written back as MySQL itself
// shows it, with the type changed. It commits each statement, so a step that stops runs again.
// With all, a table or column that is not there is an error.
func widenSealedColumns(db *gorm.DB, all bool) error {
	columns, err := sealedColumns(db)
	if err != nil {
		return err
	}
	var tables []string
	named := map[string][]string{}
	for _, c := range columns {
		if named[c.table] == nil {
			tables = append(tables, c.table)
		}
		named[c.table] = append(named[c.table], c.name)
	}
	for _, table := range tables {
		// Step 1 comes here before the new tables and columns are there.
		if !all && !db.Migrator().HasTable(table) {
			continue
		}
		var name, shown string
		if err := db.Raw("SHOW CREATE TABLE "+db.Statement.Quote(table)).Row().Scan(&name, &shown); err != nil {
			return err
		}
		var changes []string
		for _, column := range named[table] {
			// The name is quoted with " where the server's SQL mode has ANSI_QUOTES, and not at all
			// where sql_quote_show_create is off.
			line := regexp.MustCompile("(?m)^ *[`\"]?" + regexp.QuoteMeta(column) + "[`\"]? ([^ \n]+?)((?: [^\n]*?)?),?$").
				FindStringSubmatch(shown)
			switch {
			case line == nil && (all || db.Migrator().HasColumn(table, column)):
				return fmt.Errorf("the table %s shows no column %s", table, column)
			case line != nil && line[1] != "longtext":
				changes = append(changes, "MODIFY "+db.Statement.Quote(column)+" longtext"+line[2])
			}
		}
		if len(changes) == 0 {
			continue
		}
		if err := db.Exec("ALTER TABLE " + db.Statement.Quote(table) + " " + strings.Join(changes, ", ")).Error; err != nil {
			return err
		}
		reached("widened", db)
	}
	return nil
}
