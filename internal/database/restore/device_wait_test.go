package restore

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A restored database never starts a send to a sleeping device by itself
// (ginsys/shelly-manager#1221).

func waitBackup(t *testing.T, statements ...string) (live, backup string) {
	t.Helper()
	dir := t.TempDir()
	live, backup = filepath.Join(dir, "shelly.db"), filepath.Join(dir, "backup.db")
	for _, path := range []string{live, backup} {
		db, err := sql.Open(sqlite.DriverName, path)
		require.NoError(t, err)
		_, err = db.Exec("CREATE TABLE devices (id integer)")
		require.NoError(t, err)
		if path == backup {
			for _, statement := range statements {
				_, err = db.Exec(statement)
				require.NoError(t, err, statement)
			}
		}
		require.NoError(t, db.Close())
	}
	return live, backup
}

func bytesOf(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

func TestStage_TakesTheWaitsOutOfItsCopy(t *testing.T) {
	// A header that says WAL, as a copy of a live database has: nothing may be left beside the copy.
	live, backup := waitBackup(t, "PRAGMA journal_mode=WAL",
		"CREATE TABLE device_waits (device_id integer)", "INSERT INTO device_waits VALUES (1)")

	require.NoError(t, Stage(context.Background(), live, backup, "backup-1", false))

	dir := Dir(live)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	assert.ElementsMatch(t, []string{stagedName, pendingName}, names)
	require.True(t, ApplyPending(live, testLogger(t)), "the recorded hash is not the staged file's")
	db, err := sql.Open(sqlite.DriverName, live)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	var waits int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM device_waits").Scan(&waits))
	assert.Zero(t, waits)
}

func TestStage_ABackupWithoutAWaitIsStagedAsItIs(t *testing.T) {
	for name, statements := range map[string][]string{
		"from before the table": nil,
		"with an empty table":   {"CREATE TABLE device_waits (device_id integer)"},
	} {
		t.Run(name, func(t *testing.T) {
			live, backup := waitBackup(t, statements...)
			require.NoError(t, Stage(context.Background(), live, backup, "backup-1", false))
			assert.Equal(t, bytesOf(t, backup), bytesOf(t, filepath.Join(Dir(live), stagedName)))
		})
	}
}

func TestStage_AWaitThatCannotBeTakenOutRefuses(t *testing.T) {
	// A delete that fails, and one that says it ran and left the row.
	for name, does := range map[string]string{"aborted": "RAISE(ABORT, 'held')", "ignored": "RAISE(IGNORE)"} {
		t.Run(name, func(t *testing.T) {
			live, backup := waitBackup(t, "CREATE TABLE device_waits (device_id integer)", "INSERT INTO device_waits VALUES (1)",
				"CREATE TRIGGER held BEFORE DELETE ON device_waits BEGIN SELECT "+does+"; END")
			before := bytesOf(t, live)

			err := Stage(context.Background(), live, backup, "backup-1", false)

			require.Error(t, err)
			assert.Equal(t, before, bytesOf(t, live))
			assert.NoDirExists(t, Dir(live))
		})
	}
}
