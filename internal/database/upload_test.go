package database

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	// The pure-Go driver, as the server uses.
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
)

// backupOf changes the database at path and writes it to one file, as a backup does.
func backupOf(t *testing.T, path string, change ...string) string {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: gormlogger.Discard})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer func() { require.NoError(t, pool.Close()) }()
	for _, statement := range change {
		require.NoError(t, db.Exec(statement).Error, statement)
	}
	file := filepath.Join(t.TempDir(), "file.sqlite")
	require.NoError(t, db.Exec("VACUUM INTO ?", file).Error)
	return file
}

// wholeBackup is a backup of a fresh database of this version, changed.
func wholeBackup(t *testing.T, change ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "live.db")
	manager, err := NewManagerKeepingRestore(provider.DatabaseConfig{Provider: "sqlite", DSN: path, LogLevel: "silent"}, testLogger(t))
	require.NoError(t, err)
	require.NoError(t, manager.Close())
	return backupOf(t, path, change...)
}

func openUpload(t *testing.T, file string) error {
	t.Helper()
	opened, err := OpenUpload(context.Background(), file, t.TempDir(), testLogger(t))
	if err == nil {
		require.NoError(t, opened.Close())
	}
	return err
}

func TestOpenUpload(t *testing.T) {
	require.NoError(t, openUpload(t, wholeBackup(t)))
	// A backup of an installation can hold a table that an earlier version left.
	require.NoError(t, openUpload(t, wholeBackup(t, "CREATE TABLE left_over (id integer)", "CREATE INDEX left_over_id ON left_over (id)")))

	for name, c := range map[string]struct {
		change []string
		want   error
	}{
		"a column is missing": {[]string{"ALTER TABLE devices DROP COLUMN firmware"}, ErrNotWholeBackup},
		// SQLite folds only A to Z, so this name is not "firmware" to it.
		"a column that only looks like one": {[]string{`ALTER TABLE devices RENAME COLUMN firmware TO "fİrmware"`}, ErrNotWholeBackup},
		// The upgrade writes to the record of the steps.
		"the record of the steps is not whole": {[]string{"ALTER TABLE schema_steps DROP COLUMN finished_at"}, ErrNotWholeBackup},
		"a table is missing":                   {[]string{"DROP TABLE config_templates"}, ErrNotWholeBackup},
		"no list of servers":                   {[]string{"DROP TABLE server_requirement"}, ErrNotWholeBackup},
		"no table of the key":                  {[]string{"DROP TABLE encryption_key"}, ErrNotWholeBackup},
		// Renamed, not dropped: SQLite drops no primary key column.
		"no id of the key":     {[]string{"ALTER TABLE encryption_key RENAME COLUMN id TO gone"}, ErrNotWholeBackup},
		"no key id of the key": {[]string{"ALTER TABLE encryption_key RENAME COLUMN key_id TO gone"}, ErrNotWholeBackup},
		"no word of the key":   {[]string{"ALTER TABLE encryption_key RENAME COLUMN word TO gone"}, ErrNotWholeBackup},
		"no cleanup mark of the key": {[]string{"ALTER TABLE encryption_key RENAME COLUMN cleanup_owed TO gone"},
			ErrNotWholeBackup},
		"a trigger":            {[]string{"CREATE TRIGGER t AFTER INSERT ON devices BEGIN DELETE FROM config_templates; END"}, ErrForeignObject},
		"a view":               {[]string{"CREATE VIEW v AS SELECT 1"}, ErrForeignObject},
		"a virtual table":      {[]string{"CREATE VIRTUAL TABLE v USING fts5(a)"}, ErrForeignObject},
		"from a newer version": {[]string{"INSERT INTO schema_steps (number, name, finished_at) VALUES (999, 'later', 0)"}, ErrNewerDatabase},
	} {
		t.Run(name, func(t *testing.T) {
			assert.ErrorIs(t, openUpload(t, wholeBackup(t, c.change...)), c.want)
		})
	}

	t.Run("only a devices table", func(t *testing.T) {
		file := backupOf(t, filepath.Join(t.TempDir(), "hollow.db"), "CREATE TABLE devices (id integer)")
		assert.ErrorIs(t, openUpload(t, file), ErrNotWholeBackup)
	})
	t.Run("damaged", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "damaged.sqlite")
		require.NoError(t, os.WriteFile(file, []byte("made up, no database"), 0o600))
		var refused *restore.CheckError
		assert.ErrorAs(t, openUpload(t, file), &refused)
	})
}

// The oldest version a file is accepted from: its schema is the one that release made.
func TestOpenUpload_TheOldestRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	makeReleaseDatabase(t, provider.DatabaseConfig{Provider: "sqlite", DSN: path})
	require.NoError(t, openUpload(t, backupOf(t, path)))
}

// A file of a server that stopped at step k holds what schema-step-k.txt names, and no more is asked
// of it. A new step whose additions nobody wrote beside it makes this fail.
func TestOpenUpload_EveryStepSaysWhatItAdds(t *testing.T) {
	cache := &sync.Map{}
	models := map[string]*schema.Schema{}
	for _, model := range baseModels() {
		parsed, err := schema.Parse(model, cache, schema.NamingStrategy{})
		require.NoError(t, err)
		models[parsed.Table] = parsed
	}
	columnsAt := func(step int) []string {
		golden, err := os.ReadFile(fmt.Sprintf("testdata/schema-step-%d.txt", step))
		require.NoError(t, err)
		var columns []string
		for _, line := range strings.Split(strings.TrimSpace(string(golden)), "\n") {
			table, field, found := strings.Cut(strings.SplitN(line, " ", 2)[0], ".")
			require.True(t, found, line)
			if parsed := models[table]; parsed != nil {
				if f := parsed.LookUpField(field); f != nil && f.DBName != "" {
					columns = append(columns, table+"."+f.DBName)
				}
			}
		}
		slices.Sort(columns)
		return slices.Compact(columns)
	}

	steps := stepNumbers()
	for i, step := range steps {
		recorded := map[int]bool{}
		for _, number := range steps[:i+1] {
			recorded[number] = true
		}
		var asked []string
		for table, columns := range askedOfAFile(recorded) {
			if models[table] == nil {
				continue // the list of servers, which no model has
			}
			for column := range columns {
				asked = append(asked, table+"."+column)
			}
		}
		slices.Sort(asked)
		assert.Equal(t, columnsAt(step), asked, "a file that stopped at step %d", step)
	}
}
