package database

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// Every key and value here is made up.

// backupWith is a backup of a database with a made-up word in every sealed column: encrypted with key,
// or readable where key is nil.
func backupWith(t *testing.T, key *seal.Key) (string, []sealedColumn) {
	t.Helper()
	cfg, columns := filled(t, sqliteUpgradeTargets()[0])
	if key != nil {
		started(t, keyed(cfg, key, nil, ""))
	}
	db := openTarget(t, cfg)
	defer closeTarget(t, db)
	return backupFileOf(t, db), columns
}

func changedCopy(t *testing.T, path string, statements ...string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	copied := filepath.Join(t.TempDir(), "file.sqlite")
	require.NoError(t, os.WriteFile(copied, data, 0o600))
	if len(statements) > 0 {
		cfg := sqliteConfig(t)
		cfg.DSN = copied
		db := openTarget(t, cfg)
		for _, statement := range statements {
			require.NoError(t, db.Exec(statement).Error, statement)
		}
		closeTarget(t, db)
	}
	return copied
}

// assertPrepared asserts that the file holds every sealed column under key, or marked as lost.
func assertPrepared(t *testing.T, db *gorm.DB, columns []sealedColumn, key *seal.Key, lost bool) {
	t.Helper()
	for _, column := range columns {
		text := column.read(t, db)
		assert.NotContains(t, text, sealWord, column.name)
		if lost {
			assert.Equal(t, lostForm(column), text, column.name)
		} else {
			assert.Equal(t, column.written, string(key.OpenText([]byte(text))), column.name)
		}
	}
	row, err := readEncryptionKey(db)
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, key.ID(), row.KeyID)
	var status string
	require.NoError(t, db.Raw("SELECT status FROM provisioning_tasks WHERE task_id = 'made-up-waits'").Row().Scan(&status))
	assert.Equal(t, lost, status != "pending", "the waiting task is %s", status)
}

func TestRestorePreparation(t *testing.T) {
	keyA, keyB, keyC := passKey(t, 'a'), passKey(t, 'b'), passKey(t, 'c')
	old := passKeyBytes['b']
	readable, readableColumns := backupWith(t, nil)
	sameKey, _ := backupWith(t, keyA)
	otherKey, otherColumns := backupWith(t, keyB)
	newer := "INSERT INTO schema_steps (number, name, finished_at) VALUES (999, 'later', CURRENT_TIMESTAMP)"
	// An upgrade makes the index again, so a file that stays byte for byte was not upgraded.
	index := "DROP INDEX idx_devices_mac"
	trigger := "CREATE TRIGGER extra AFTER UPDATE ON devices BEGIN SELECT 1; END"

	server := RestoreKeys{Table: true, Server: keyA}
	with := func(old string, without bool) RestoreKeys {
		k := server
		k.Old, k.Without = Secret(old), without
		return k
	}
	const only = "Only a backup encrypted with another key can be restored without its passwords."
	for name, c := range map[string]struct {
		file    string
		keys    RestoreKeys
		change  []string
		refused string
		columns []sealedColumn // nil: the file stays as it is
		lost    bool
	}{
		"readable":                          {file: readable, keys: server, columns: readableColumns},
		"readable, without passwords":       {file: readable, keys: with("", true), refused: only},
		"readable, no key table here":       {file: readable, keys: RestoreKeys{Server: keyA}},
		"readable, no key set here":         {file: readable, keys: RestoreKeys{Table: true}},
		"same key":                          {file: sameKey, keys: server},
		"same key, an old key too":          {file: sameKey, keys: with(old, false)},
		"same key, without passwords":       {file: sameKey, keys: with("", true), refused: only},
		"same key, newer version":           {file: sameKey, keys: server, change: []string{newer}},
		"other key, its old key":            {file: otherKey, keys: with(old, false), columns: otherColumns},
		"other key, without passwords":      {file: otherKey, keys: with("", true), columns: otherColumns, lost: true},
		"other key, no old key":             {file: otherKey, keys: server, change: []string{index}, refused: "Give the old key"},
		"other key, a wrong old key":        {file: otherKey, keys: with(passKeyBytes['c'], false), change: []string{index}, refused: "is not the key of this backup"},
		"other key, no key in the field":    {file: otherKey, keys: with("made-up-no-key", false), change: []string{index}, refused: "not 32 random bytes"},
		"other key, both choices":           {file: otherKey, keys: with(old, true), refused: "Only one of the two can be given"},
		"other key, no key set here":        {file: otherKey, keys: RestoreKeys{Table: true, Old: Secret(old)}, refused: "has no encryption key"},
		"other key, no key table here":      {file: otherKey, keys: RestoreKeys{Server: keyC}},
		"other key, newer version":          {file: otherKey, keys: with(old, false), change: []string{newer}, refused: "from a newer version"},
		"readable, newer version":           {file: readable, keys: server, change: []string{newer}, refused: "from a newer version"},
		"other key, a trigger":              {file: otherKey, keys: with(old, false), change: []string{trigger}, refused: "never holds"},
		"a key row with a made-up id":       {file: otherKey, keys: server, change: []string{"UPDATE encryption_key SET key_id = 'x y'"}, refused: "is damaged"},
		"the server's id with another word": {file: otherKey, keys: server, change: []string{"UPDATE encryption_key SET key_id = '" + keyA.ID() + "'"}, refused: "is damaged"},
		// The server's key opens it, so nothing of it may be given up.
		"the server's word under another id": {file: sameKey, keys: with("", true), change: []string{"UPDATE encryption_key SET key_id = '" + keyC.ID() + "'"}, refused: "is damaged"},
		"another text of the server's key under another id": {file: sameKey, keys: with("", true), change: []string{"UPDATE encryption_key SET key_id = '" + keyC.ID() +
			"', word = '" + strings.Trim(string(keyA.Seal([]byte("made-up-word-2"))), `"`) + "'"}, refused: "is damaged"},
		"a word that no key made": {file: otherKey, keys: with("", true), change: []string{"UPDATE encryption_key SET word = ''"}, refused: "is damaged"},
		// The old key is right, so the row is not: the person is not told to look for another key.
		"the old key's word under another id": {file: otherKey, keys: with(old, false), change: []string{"UPDATE encryption_key SET key_id = '" + keyC.ID() + "'"}, refused: "is damaged"},
		"the old key's id with another word": {file: otherKey, keys: with(old, false), change: []string{"UPDATE encryption_key SET word = '" +
			strings.Trim(string(keyC.Seal([]byte("made-up-word-3"))), `"`) + "'"}, refused: "is damaged"},
	} {
		prepare := map[string]func(t *testing.T, path string) (*gorm.DB, error){
			"at the next start": func(t *testing.T, path string) (*gorm.DB, error) {
				err := c.keys.PrepareFile(context.Background(), path, testLogger(t))
				for _, side := range []string{"-wal", "-journal", ".lock"} {
					assert.NoFileExists(t, path+side)
				}
				return nil, err
			},
			"while the server runs": func(t *testing.T, path string) (*gorm.DB, error) {
				db := openBackup(t, path)
				return db, c.keys.PrepareOpened(context.Background(), db)
			},
		}
		for how, run := range prepare {
			// The put back opens the file first, which refuses a newer version and upgrades it.
			if how == "while the server runs" && len(c.change) > 0 {
				continue
			}
			t.Run(name+", "+how, func(t *testing.T) {
				path := changedCopy(t, c.file, c.change...)
				before := readFile(t, path)

				db, err := run(t, path)

				if c.refused != "" {
					var reason *restore.CheckError
					require.ErrorAs(t, err, &reason)
					assert.Contains(t, reason.Reason, c.refused)
					assert.Contains(t, reason.Reason, "Nothing was changed.")
					if c.keys.Old != "" {
						assert.NotContains(t, err.Error(), string(c.keys.Old))
					}
				} else {
					require.NoError(t, err)
				}
				if db == nil && c.columns == nil {
					assert.Equal(t, before, readFile(t, path), "the file changed")
				}
				if c.columns == nil {
					return
				}
				if db == nil {
					assert.NotContains(t, string(readFile(t, path)), sealWord, "the word is left in the file")
					cfg := sqliteConfig(t)
					cfg.DSN = path
					db = openTarget(t, cfg)
					defer closeTarget(t, db)
				}
				assertPrepared(t, db, c.columns, c.keys.Server, c.lost)
			})
		}
	}
}

// A value that holds the old key is never printed.
func TestRestoreKeys_ShowNoOldKey(t *testing.T) {
	keys := RestoreKeys{Table: true, Server: passKey(t, 'a'), Old: "made-up-old-key"}
	marshalled, err := json.Marshal(keys)
	require.NoError(t, err)
	for _, said := range []string{fmt.Sprintf("%v %+v %#v", keys, keys, keys), fmt.Sprintf("%+v %#v", &keys, &keys),
		fmt.Sprintf("%v %q %x", keys.Old, keys.Old, keys.Old), string(marshalled)} {
		assert.NotContains(t, said, "made-up-old-key")
	}
}

// A change that fails in the middle leaves no file with the readable passwords, and the restore staged
// before stays.
func TestRestorePreparation_AFailureLeavesNothing(t *testing.T) {
	key := passKey(t, 'a')
	readable, _ := backupWith(t, nil)
	// An index that errors on the first encrypted template: the change is part way then.
	failing := changedCopy(t, readable, "CREATE INDEX made_up_failure ON config_templates "+
		"((CASE WHEN config LIKE '%enc:v1:%' THEN abs(-9223372036854775808) END))")
	live := filepath.Join(t.TempDir(), "shelly.db")
	keys := RestoreKeys{Table: true, Server: key}
	stage := func(path, id string) error {
		return restore.Stage(context.Background(), live, path, id, false, func(ctx context.Context, unpacked string) error {
			return keys.PrepareFile(ctx, unpacked, testLogger(t))
		})
	}
	require.NoError(t, stage(readable, "earlier"))

	err := stage(failing, "failing")

	require.ErrorContains(t, err, "config_templates.config: database operation failed")
	pending, err := restore.Pending(live)
	require.NoError(t, err)
	require.NotNil(t, pending)
	assert.Equal(t, "earlier", pending.BackupID)
	files, err := os.ReadDir(restore.Dir(live))
	require.NoError(t, err)
	for _, file := range files {
		assert.NotContains(t, string(readFile(t, filepath.Join(restore.Dir(live), file.Name()))), sealWord, file.Name())
	}
	assert.Len(t, files, 2, "the staged file and its marker")
}

// The rewrite of a large backup must not take the disk room of the running database.
func TestRestorePreparation_NoRoomToRewrite(t *testing.T) {
	readable, _ := backupWith(t, nil)
	path := changedCopy(t, readable)
	// A sparse file: SQLite reads the size in its header, the check reads the size on disk.
	require.NoError(t, os.Truncate(path, 1<<43))
	err := RestoreKeys{Table: true, Server: passKey(t, 'a')}.PrepareFile(context.Background(), path, testLogger(t))
	var refused *restore.CheckError
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, refused.Reason, "not enough free space beside the database")
}

// Between staging and the next start the operator can replace the server's key. The staged file then has
// the row of the old one.
func TestRestorePreparation_TheKeyIsReplacedBeforeTheStart(t *testing.T) {
	keyA, keyB := passKey(t, 'a'), passKey(t, 'b')
	readable, columns := backupWith(t, nil)
	staged := func(t *testing.T, statements ...string) (live string) {
		t.Helper()
		cfg := encrypted(t, sqliteUpgradeTargets()[0].open(t), keyA)
		require.NoError(t, restore.Stage(context.Background(), cfg.DSN, readable, "backup-1", false,
			func(ctx context.Context, unpacked string) error {
				if err := (RestoreKeys{Table: true, Server: keyA}).PrepareFile(ctx, unpacked, testLogger(t)); err != nil {
					return err
				}
				return onFile(ctx, unpacked, func(db *gorm.DB) error {
					for _, statement := range statements {
						if err := db.Exec(statement).Error; err != nil {
							return err
						}
					}
					return nil
				})
			}))
		return cfg.DSN
	}
	sqlite := func(path string) provider.DatabaseConfig {
		cfg := sqliteConfig(t)
		cfg.DSN = path
		return cfg
	}

	t.Run("with the old key beside the new one", func(t *testing.T) {
		cfg := keyed(sqlite(staged(t)), keyB, keyA, "")
		started(t, cfg)
		opened(t, cfg, columns, keyB, keyA)
		assert.Equal(t, keyB.ID(), keyRow(t, cfg).KeyID)
		result, err := restore.LastResult(cfg.DSN)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, restore.StatusApplied, result.Status)
	})
	// Both files are of the old key, which the server still has: going back gives a server that starts.
	t.Run("a restored database that fails to start", func(t *testing.T) {
		cfg := keyed(sqlite(staged(t, "CREATE TRIGGER stop BEFORE UPDATE ON "+columns[0].table+
			" BEGIN SELECT RAISE(ABORT, 'stop'); END")), keyB, keyA, "")
		started(t, cfg)
		assert.Equal(t, keyB.ID(), keyRow(t, cfg).KeyID)
		assert.NoFileExists(t, cfg.DSN+".pre-restore")
		result, err := restore.LastResult(cfg.DSN)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, restore.StatusFailed, result.Status)
	})
	// Going back would give no server that starts: the previous database needs the current key too.
	t.Run("with the old key alone", func(t *testing.T) {
		live := staged(t)
		_, _, err := start(t, keyed(sqlite(live), nil, keyA, ""))
		require.ErrorContains(t, err, "No encryption key")
		assert.FileExists(t, live+".pre-restore")
		result, err := restore.LastResult(live)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, restore.StatusApplied, result.Status)
	})
	t.Run("with the new key alone", func(t *testing.T) {
		live := staged(t)
		_, _, err := start(t, keyed(sqlite(live), keyB, nil, ""))
		require.Error(t, err)
		// The restored file is the live one and the previous one lies beside it, or the other way
		// round: a start with both keys then opens the restored rows.
		started(t, keyed(sqlite(live), keyB, keyA, ""))
		opened(t, keyed(sqlite(live), keyB, nil, ""), columns, keyB, keyA)
		assert.FileExists(t, live+".pre-restore")
	})
}
