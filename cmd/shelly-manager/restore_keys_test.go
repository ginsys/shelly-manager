package main

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// Every key and password here is made up.

const (
	keyVar    = "SHELLY_SECURITY_ENCRYPTION_KEY"
	oldKeyVar = "SHELLY_SECURITY_ENCRYPTION_KEY_OLD"
	savedWord = "made-up-password-1220"
)

// commandKey is a key and the text an operator writes for it.
func commandKey(t *testing.T, fill byte) (*seal.Key, string) {
	t.Helper()
	raw := bytes.Repeat([]byte{fill}, 32)
	key, err := seal.NewKey(raw)
	require.NoError(t, err)
	return key, base64.StdEncoding.EncodeToString(raw)
}

// keyedDatabase makes a database that holds one device with a password, encrypted under key, or
// readable and with no key table where key is nil.
func keyedDatabase(t *testing.T, path string, key *seal.Key) {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	config := provider.DatabaseConfig{Provider: "sqlite", DSN: path, LogLevel: "silent"}
	if key != nil {
		unkeyed, openErr := database.NewManagerWithLogger(config, logger)
		require.NoError(t, openErr)
		require.NoError(t, unkeyed.GetDB().AutoMigrate(&database.EncryptionKey{}))
		require.NoError(t, unkeyed.Close())
		config.Key = key
	}
	manager, err := database.NewManagerWithLogger(config, logger)
	require.NoError(t, err)
	require.NoError(t, manager.AddDevice(&database.Device{IP: "192.0.2.1", MAC: "AA0000000001", Type: "SHSW-1",
		Name: "cellar", Settings: `{"auth_pass":"` + savedWord + `"}`, LastSeen: time.Now()}))
	require.NoError(t, manager.Close())
}

type commandRig struct{ dir, config, live string }

func newCommandRig(t *testing.T) commandRig {
	t.Helper()
	t.Setenv(keyVar, "")
	t.Setenv(oldKeyVar, "")
	dir := t.TempDir()
	r := commandRig{dir: dir, config: filepath.Join(dir, "config.yaml"), live: filepath.Join(dir, "shelly.db")}
	require.NoError(t, os.WriteFile(r.config, []byte("database:\n  provider: sqlite\n  path: "+r.live+
		"\nlogging:\n  level: error\n  format: text\n"), 0o600))
	return r
}

// backup makes a backup file of a database under key.
func (r commandRig) backup(t *testing.T, name string, key *seal.Key) string {
	t.Helper()
	from := filepath.Join(r.dir, name+".db")
	keyedDatabase(t, from, key)
	path := filepath.Join(r.dir, name+".sqlite")
	sqliteExec(t, from, "VACUUM INTO '"+path+"'")
	return path
}

func (r commandRig) restore(backup string, without bool) (string, error) {
	var out bytes.Buffer
	err := runRestore(&out, r.config, backup, without)
	return out.String(), err
}

func (r commandRig) refused(t *testing.T, backup string, without bool, want string) {
	t.Helper()
	before, err := os.ReadFile(r.live)
	require.NoError(t, err)
	out, err := r.restore(backup, without)
	require.Error(t, err, out)
	assert.Contains(t, err.Error(), want)
	after, err := os.ReadFile(r.live)
	require.NoError(t, err)
	assert.Equal(t, before, after, "a refused restore changed the database")
	assert.NoFileExists(t, r.live+".pre-restore")
}

func assertStored(t *testing.T, path string, key *seal.Key) {
	t.Helper()
	stored := settingsOf(t, path, "cellar")
	assert.NotContains(t, stored, savedWord)
	assert.Contains(t, string(key.OpenText([]byte(stored))), savedWord)
}

func TestRestoreCommand_Keys(t *testing.T) {
	keyA, textA := commandKey(t, 1)
	keyB, textB := commandKey(t, 2)

	t.Run("a backup of another key needs the old key, and a repeat changes nothing", func(t *testing.T) {
		r := newCommandRig(t)
		keyedDatabase(t, r.live, keyA)
		other := r.backup(t, "elsewhere", keyB)
		original, err := os.ReadFile(r.live)
		require.NoError(t, err)
		t.Setenv(keyVar, textA)
		r.refused(t, other, false, "Set SHELLY_SECURITY_ENCRYPTION_KEY_OLD, or run again with --without-passwords.")

		t.Setenv(oldKeyVar, textB)
		out, err := r.restore(other, false)
		require.NoError(t, err, out)
		assert.NotContains(t, out, textB)
		assertStored(t, r.live, keyA)

		out, err = r.restore(other, false)
		require.NoError(t, err, out)
		assert.Contains(t, out, "already holds this backup")
		kept, err := os.ReadFile(r.live + ".pre-restore")
		require.NoError(t, err)
		assert.Equal(t, original, kept, "the repeat replaced the kept original")

		// Another choice is another restore.
		t.Setenv(oldKeyVar, "")
		out, err = r.restore(other, true)
		require.NoError(t, err, out)
		assert.NotContains(t, out, "already holds")
		assert.Contains(t, settingsOf(t, r.live, "cellar"), seal.Lost)
	})

	t.Run("without the passwords only a backup of another key, and not with the old key set", func(t *testing.T) {
		r := newCommandRig(t)
		keyedDatabase(t, r.live, keyA)
		other := r.backup(t, "elsewhere", keyB)
		same := r.backup(t, "same", keyA)
		t.Setenv(keyVar, textA)
		r.refused(t, same, true, "Only a backup encrypted with another key")
		t.Setenv(oldKeyVar, textB)
		r.refused(t, other, true, "Only one of the two can be given")
		t.Setenv(oldKeyVar, "")
		out, err := r.restore(other, true)
		require.NoError(t, err, out)

		// Also where it is a repeat of a restore that is in place.
		t.Setenv(oldKeyVar, textB)
		out, err = r.restore(other, true)
		require.ErrorContains(t, err, "Only one of the two can be given", out)
		t.Setenv(oldKeyVar, "")
		out, err = r.restore(other, true)
		require.NoError(t, err, out)
		assert.Contains(t, settingsOf(t, r.live, "cellar"), seal.Lost)
	})

	t.Run("a readable backup is encrypted, and no key refuses", func(t *testing.T) {
		r := newCommandRig(t)
		keyedDatabase(t, r.live, keyA)
		readable := r.backup(t, "readable", nil)
		r.refused(t, readable, false, "no encryption key is set")
		file := filepath.Join(r.dir, "key")
		require.NoError(t, os.WriteFile(file, []byte(textA+"\n"), 0o600))
		t.Setenv(keyVar+"_FILE", file)
		out, err := r.restore(readable, false)
		require.NoError(t, err, out)
		assertStored(t, r.live, keyA)
		out, err = r.restore(readable, false)
		require.NoError(t, err, out)
		assert.Contains(t, out, "already holds this backup")
		assert.NotContains(t, out, "cannot tell")

		// A repeat that cannot look, here because something is in the way of its copy, still succeeds.
		require.NoError(t, os.MkdirAll(filepath.Join(restore.Dir(r.live), "staged.sqlite.tmp", "in-the-way"), 0o700))
		out, err = r.restore(readable, false)
		require.NoError(t, err, out)
		assert.Contains(t, out, "already holds this backup")
		assert.Contains(t, out, "cannot tell whether something needs a password")
	})

	t.Run("a change of key that is not done keeps the saved passwords", func(t *testing.T) {
		r := newCommandRig(t)
		keyedDatabase(t, r.live, keyB)
		bare := r.backup(t, "bare", nil)
		removePasswords(t, bare)
		t.Setenv(keyVar, textA)
		t.Setenv(oldKeyVar, textB)
		out, err := r.restore(bare, false)
		require.NoError(t, err, out)
		assert.NotContains(t, out, "These need a password")
		assertStored(t, r.live, keyA)
	})

	t.Run("with no database, a backup that has a key row is prepared and a readable one is not", func(t *testing.T) {
		r := newCommandRig(t)
		other := r.backup(t, "elsewhere", keyB)
		readable := r.backup(t, "readable", nil)
		t.Setenv(keyVar, textA)
		out, err := r.restore(readable, false)
		require.NoError(t, err, out)
		assert.Contains(t, settingsOf(t, r.live, "cellar"), savedWord)
		require.NoError(t, os.Remove(r.live))

		_, err = r.restore(other, false)
		require.ErrorContains(t, err, "encrypted with another key")
		assert.NoFileExists(t, r.live)
		t.Setenv(oldKeyVar, textB)
		out, err = r.restore(other, false)
		require.NoError(t, err, out)
		assertStored(t, r.live, keyA)
	})

	t.Run("a database that cannot be read is replaced, and that is said", func(t *testing.T) {
		r := newCommandRig(t)
		readable := r.backup(t, "readable", nil)
		require.NoError(t, os.WriteFile(r.live, []byte("SQLite format 3\x00 and then no database"), 0o600))
		out, err := r.restore(readable, false)
		require.NoError(t, err, out)
		assert.True(t, strings.Contains(out, "could not be read"), out)
	})

	t.Run("a database with a hot rollback journal counts as one that cannot be read", func(t *testing.T) {
		r := newCommandRig(t)
		readable := r.backup(t, "readable", nil)
		hotJournal(t, r.live)
		out, err := r.restore(readable, false)
		require.NoError(t, err, out)
		assert.Contains(t, out, "could not be read")
		assert.Contains(t, settingsOf(t, r.live, "cellar"), savedWord)
		assert.FileExists(t, r.live+".pre-restore-journal")
	})
}

// hotJournal leaves at path what a program leaves that is killed inside a transaction with a rollback
// journal: the database file and the journal that takes the change back. Without syncs SQLite writes the
// journal's header at once; else that waits until pages leave the cache, which other open databases of
// this process can delay.
func hotJournal(t *testing.T, path string) {
	t.Helper()
	from := filepath.Join(t.TempDir(), "writing.db")
	db, err := sql.Open(sqlite.DriverName, from)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	db.SetMaxOpenConns(1)
	for _, statement := range []string{
		"PRAGMA journal_mode=DELETE",
		"PRAGMA synchronous=OFF",
		"CREATE TABLE devices (id INTEGER PRIMARY KEY, filler BLOB)",
		"INSERT INTO devices (filler) WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 200) SELECT zeroblob(2000) FROM n",
		"PRAGMA cache_size=1",
		"BEGIN",
		"UPDATE devices SET filler = randomblob(2000)",
	} {
		_, err = db.Exec(statement)
		require.NoError(t, err, statement)
	}
	for _, side := range []string{"", "-journal"} {
		data, err := os.ReadFile(from + side) // #nosec G304 -- a file of this test
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path+side, data, 0o600))
	}
}
