package database

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

func TestPass(t *testing.T) { testPass(t, sqliteUpgradeTargets()) }

func TestPassProviders(t *testing.T) { testPass(t, serverUpgradeTargets()) }

// Made-up keys.
var passKeyBytes = map[byte]string{}

func passKey(t *testing.T, b byte) *seal.Key {
	t.Helper()
	passKeyBytes[b] = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32))
	return keyOf(t, b)
}

// sealWordKept is a task of the pass tests that has ended, which the pass leaves as a task.
const endedTask = "made-up-ended"

// filled is a database with a made-up word at a secret place of every sealed column, an old delivery
// error, a task that waits and one that ended, and the key table with no row.
func filled(t *testing.T, target upgradeTarget) (provider.DatabaseConfig, []sealedColumn) {
	t.Helper()
	cfg := target.open(t)
	require.NoError(t, openServer(t, cfg).Close())
	db := openTarget(t, cfg)
	columns := writeSealedRows(t, db)
	// The task of that list is one that ended, so that a lost key leaves its column as written but marked.
	require.NoError(t, db.Exec("UPDATE provisioning_tasks SET status = 'completed'").Error)
	require.NoError(t, db.Exec("INSERT INTO notification_histories (rule_id, channel_id, error) VALUES "+
		"((SELECT MIN(id) FROM notification_rules), (SELECT MIN(id) FROM notification_channels), ?)",
		"failed to send webhook: https://h.example/"+sealWord).Error)
	for id, status := range map[string]string{"made-up-waits": "pending", endedTask: "completed"} {
		require.NoError(t, db.Create(&ProvisioningTask{TaskID: id, Type: "setup", Status: status,
			Config: map[string]any{"wifi_password": sealWord, "ssid": "home"}, CreatedAt: time.Now(), UpdatedAt: time.Now()}).Error)
	}
	require.NoError(t, db.AutoMigrate(&EncryptionKey{}))
	closeTarget(t, db)
	return cfg, columns
}

// start is a server start, with what it logged.
func start(t *testing.T, cfg provider.DatabaseConfig) (*Manager, string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "start.log")
	logger, err := logging.New(logging.Config{Level: "info", Format: "text", Output: path})
	require.NoError(t, err)
	cfg.LogLevel = "silent"
	m, err := NewManagerWithLogger(cfg, logger)
	if m != nil {
		t.Cleanup(func() { _ = m.Close() })
	}
	logged, readErr := os.ReadFile(path)
	require.NoError(t, readErr)
	said := string(logged)
	if err != nil {
		said += err.Error()
	}
	// Neither key is ever in what a start says.
	for _, key := range passKeyBytes {
		assert.NotContains(t, said, key)
	}
	return m, string(logged), err
}

// started is a server start that works; it is closed again.
func started(t *testing.T, cfg provider.DatabaseConfig) string {
	t.Helper()
	m, logged, err := start(t, cfg)
	require.NoError(t, err)
	require.NoError(t, m.Close())
	return logged
}

func keyed(cfg provider.DatabaseConfig, key, old *seal.Key, lost string) provider.DatabaseConfig {
	cfg.Key, cfg.OldKey, cfg.LostKeyID = key, old, lost
	return cfg
}

// stored reads each column as it is stored.
func stored(t *testing.T, cfg provider.DatabaseConfig, columns []sealedColumn) map[string]string {
	t.Helper()
	db := openTarget(t, cfg)
	defer closeTarget(t, db)
	read := map[string]string{}
	for _, column := range columns {
		read[column.name] = column.read(t, db)
	}
	return read
}

// opened asserts that key opens every column back to what was written, and that other opens nothing.
func opened(t *testing.T, cfg provider.DatabaseConfig, columns []sealedColumn, key, other *seal.Key) {
	t.Helper()
	read := stored(t, cfg, columns)
	for _, column := range columns {
		text := read[column.name]
		assert.NotContains(t, text, sealWord, column.name)
		assert.Equal(t, column.written, string(key.OpenText([]byte(text))), column.name)
		if other != nil {
			assert.Equal(t, text, string(other.OpenText([]byte(text))), "the other key opens %s", column.name)
		}
	}
}

// lostForm is written with the mark of a lost value at every secret place.
func lostForm(column sealedColumn) string {
	text := []byte(column.written)
	places := seal.Places(text, seal.RulesFor(column.table, column.column))
	slices.Reverse(places)
	for _, place := range places {
		text = slices.Concat(text[:place.Start], []byte(`"`+seal.Lost+`"`), text[place.End:])
	}
	return string(text)
}

func keyRow(t *testing.T, cfg provider.DatabaseConfig) *EncryptionKey {
	t.Helper()
	db := openTarget(t, cfg)
	defer closeTarget(t, db)
	row, err := readEncryptionKey(db)
	require.NoError(t, err)
	return row
}

func deliveryError(t *testing.T, cfg provider.DatabaseConfig) string {
	t.Helper()
	db := openTarget(t, cfg)
	defer closeTarget(t, db)
	var text string
	require.NoError(t, db.Raw("SELECT error FROM notification_histories WHERE error LIKE 'failed to%'").Row().Scan(&text))
	return text
}

// noWordInFile asserts that the SQLite files hold the made-up word nowhere.
func noWordInFile(t *testing.T, cfg provider.DatabaseConfig) {
	t.Helper()
	if cfg.Provider != "sqlite" {
		return
	}
	for _, path := range []string{cfg.DSN, cfg.DSN + "-wal", cfg.DSN + "-journal"} {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		require.NoError(t, err)
		assert.NotContains(t, string(data), sealWord, "old text is left in %s", filepath.Base(path))
	}
}

func setHook(t *testing.T, at string, do func(db *gorm.DB)) {
	t.Helper()
	upgradeHook = func(point string, db *gorm.DB) {
		if point == at {
			do(db)
		}
	}
	t.Cleanup(func() { upgradeHook = nil })
}

const (
	encryptedSaid = "Stored passwords are now encrypted with key "
	replacedSaid  = "Passwords encrypted again with key "
	removedSaid   = "are removed. Remove SHELLY_SECURITY_ENCRYPTION_KEY_OLD and start again."
	removeOldSaid = "Remove SHELLY_SECURITY_ENCRYPTION_KEY_OLD and start again."
	notNeededSaid = "SHELLY_SECURITY_ENCRYPTION_KEY_OLD is set and not needed. Remove it."
)

func testPass(t *testing.T, targets []upgradeTarget) {
	keyA, keyB, keyC := passKey(t, 'a'), passKey(t, 'b'), passKey(t, 'c')
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			sqlite := target.name == "sqlite"

			t.Run("first encryption, another key, a lost key", func(t *testing.T) {
				cfg, columns := filled(t, target)
				db := openTarget(t, cfg)
				// The test holds a value of every column the pass rewrites.
				rewritten, err := sealedColumns(db)
				require.NoError(t, err)
				listed := map[secretColumn]bool{}
				for _, c := range rewritten {
					assert.False(t, listed[c], "%s.%s is listed twice: it would be encrypted twice", c.table, c.name)
					listed[c] = true
					assert.True(t, slices.ContainsFunc(columns, func(have sealedColumn) bool {
						return have.table == c.table && have.column == c.name
					}), "no value in %s.%s", c.table, c.name)
				}
				// More rows than one page of the pass.
				many := make([]ConfigTemplate, 2*passPage+1)
				for i := range many {
					many[i] = ConfigTemplate{Name: fmt.Sprintf("page-%d", i), Scope: "global", DeviceType: "all",
						Config: json.RawMessage(`{"pass":"` + sealWord + `"}`)}
				}
				require.NoError(t, db.CreateInBatches(many, 50).Error)
				closeTarget(t, db)

				started(t, cfg) // without a key: a start fills in what old rows leave empty
				written := loaded(t, cfg, columns, nil)
				logged := started(t, keyed(cfg, keyA, nil, ""))
				assert.Contains(t, logged, encryptedSaid+keyA.ID()+". Keep a copy of that key: without it the passwords cannot be read.")
				opened(t, cfg, columns, keyA, nil)
				assert.Equal(t, written, loaded(t, cfg, columns, keyA), "what a model reads after the first encryption")
				assert.Equal(t, keyA.ID(), keyRow(t, cfg).KeyID)
				assert.False(t, keyRow(t, cfg).CleanupOwed)
				assert.Equal(t, "failed to send webhook: details removed", deliveryError(t, cfg))
				noWordInFile(t, cfg)
				db = openTarget(t, cfg)
				var readable int64
				require.NoError(t, db.Table("config_templates").Where("config LIKE ?", "%"+sealWord+"%").Count(&readable).Error)
				assert.Zero(t, readable, "rows of a later page are left readable")
				closeTarget(t, db)

				// A second start finds the work done, and says so of an old key that stayed set.
				assert.NotContains(t, started(t, keyed(cfg, keyA, nil, "")), encryptedSaid)
				assert.Contains(t, started(t, keyed(cfg, keyA, keyB, "")), notNeededSaid)

				logged = started(t, keyed(cfg, keyB, keyA, ""))
				assert.Contains(t, logged, replacedSaid+keyB.ID()+". Remove SHELLY_SECURITY_ENCRYPTION_KEY_OLD.")
				opened(t, cfg, columns, keyB, keyA)
				assert.Equal(t, written, loaded(t, cfg, columns, keyB), "what a model reads after another key")
				assert.Equal(t, keyB.ID(), keyRow(t, cfg).KeyID)

				_, _, err = start(t, keyed(cfg, keyC, nil, keyB.ID()))
				require.Error(t, err)
				assert.Contains(t, err.Error(), "The passwords stored with key "+keyB.ID()+" "+removedSaid)
				read := stored(t, cfg, columns)
				for _, column := range columns {
					assert.Equal(t, lostForm(column), string(keyC.OpenText([]byte(read[column.name]))), column.name)
					assert.NotContains(t, read[column.name], "enc:v1:", column.name)
				}
				loaded(t, cfg, columns, keyC) // every model still reads
				assert.Equal(t, keyC.ID(), keyRow(t, cfg).KeyID)
				assert.False(t, keyRow(t, cfg).CleanupOwed)

				db = openTarget(t, cfg)
				require.NoError(t, seal.Use(db, keyC))
				var waits, ended ProvisioningTask
				require.NoError(t, db.First(&waits, "task_id = ?", "made-up-waits").Error)
				require.NoError(t, db.First(&ended, "task_id = ?", endedTask).Error)
				closeTarget(t, db)
				assert.Equal(t, "failed", waits.Status)
				assert.Equal(t, map[string]any{"wifi_password": "********", "ssid": "home", "_error": lostTask}, waits.Config)
				assert.Equal(t, "completed", ended.Status)
				assert.Equal(t, map[string]any{"wifi_password": seal.Lost, "ssid": "home"}, ended.Config)

				// The setting cannot stay behind.
				_, _, err = start(t, keyed(cfg, keyC, nil, keyB.ID()))
				assert.ErrorContains(t, err, removeOldSaid)
				started(t, keyed(cfg, keyC, nil, ""))
			})

			t.Run("stored files", func(t *testing.T) { testPassFiles(t, target, keyA, keyB, keyC) })
			t.Run("a copied value", func(t *testing.T) { testPassCopies(t, target, keyA, keyB) })
			t.Run("a lost key", func(t *testing.T) { testPassLost(t, target, keyA, keyC) })
			switch target.name {
			case "sqlite":
				testPassSQLite(t, target, keyA, keyB)
			case "mysql":
				t.Run("a server that cuts long values short", func(t *testing.T) { testPassMySQLStrict(t, target, keyA) })
			}
			if !sqlite {
				t.Run("a cleanup mark on a network database", func(t *testing.T) {
					cfg, _ := filled(t, target)
					started(t, keyed(cfg, keyA, nil, ""))
					db := openTarget(t, cfg)
					require.NoError(t, db.Exec("UPDATE encryption_key SET cleanup_owed = ?", true).Error)
					closeTarget(t, db)
					assert.NotContains(t, started(t, keyed(cfg, keyA, nil, "")), "can still hold")
				})
			}

			// In this mode pgx takes a value's type from its Go type: bytes would be stored as hex.
			if target.name == "postgresql" {
				t.Run("a query mode that types by the Go value", func(t *testing.T) {
					cfg, columns := filled(t, target)
					exec := cfg
					exec.Options = map[string]string{"default_query_exec_mode": "exec"}
					maps.Copy(exec.Options, cfg.Options)
					started(t, keyed(exec, keyA, nil, ""))
					opened(t, cfg, columns, keyA, nil)
				})
			}

			t.Run("mixes that do no pass", func(t *testing.T) {
				cfg, columns := filled(t, target)
				before := stored(t, cfg, columns)

				_, _, err := start(t, keyed(cfg, keyA, nil, keyB.ID()))
				assert.ErrorContains(t, err, removeOldSaid)
				assert.Equal(t, before, stored(t, cfg, columns))
				assert.Nil(t, keyRow(t, cfg))

				logged := started(t, keyed(cfg, keyA, keyB, ""))
				assert.Contains(t, logged, encryptedSaid+keyA.ID())
				assert.Contains(t, logged, notNeededSaid)

				// A key that is neither the row's nor helped by the old one refuses as before.
				before = stored(t, cfg, columns)
				for name, c := range map[string]provider.DatabaseConfig{
					"an old key of another database": keyed(cfg, keyB, keyC, ""),
					"a lost id of another key":       keyed(cfg, keyB, nil, keyC.ID()),
				} {
					_, _, err = start(t, c)
					assert.ErrorContains(t, err, "the key that is set is "+keyB.ID(), name)
				}
				assert.Equal(t, before, stored(t, cfg, columns))
			})

			t.Run("an error in the middle changes nothing", func(t *testing.T) {
				cfg, columns := filled(t, target)
				before := stored(t, cfg, columns)
				db := openTarget(t, cfg)
				// The old delivery errors cannot be cleaned up, after every column was rewritten.
				require.NoError(t, db.Exec("ALTER TABLE notification_histories RENAME COLUMN error TO gone").Error)
				closeTarget(t, db)

				_, _, err := start(t, keyed(cfg, keyA, nil, ""))
				require.Error(t, err)
				assert.Equal(t, before, stored(t, cfg, columns))
				assert.Nil(t, keyRow(t, cfg))
			})

			t.Run("a killed pass", func(t *testing.T) {
				cfg, columns := filled(t, target)
				before := stored(t, cfg, columns)
				killedStart(t, upgradeChild{Config: cfg, Key: 'a', KillAt: "passing"})
				assert.Equal(t, before, stored(t, cfg, columns))
				assert.Nil(t, keyRow(t, cfg))

				killedStart(t, upgradeChild{Config: cfg, Key: 'a', KillAt: "passed"})
				opened(t, cfg, columns, keyA, nil)
				assert.Equal(t, sqlite, keyRow(t, cfg).CleanupOwed)
				started(t, keyed(cfg, keyA, nil, ""))
				assert.False(t, keyRow(t, cfg).CleanupOwed)
				noWordInFile(t, cfg)
			})

			t.Run("another server runs", func(t *testing.T) {
				cfg, columns := filled(t, target)
				openServer(t, cfg)
				before := stored(t, cfg, columns)
				passWaitLimit, passRetryEvery = 2*time.Second, 100*time.Millisecond
				t.Cleanup(func() { passWaitLimit, passRetryEvery = upgradeWaitLimit, 2*time.Second })

				_, logged, err := start(t, keyed(cfg, keyA, nil, ""))
				require.Error(t, err)
				if sqlite {
					assert.Contains(t, err.Error(), "Another program has this database open, so the stored passwords cannot be encrypted. "+
						"No stored password was changed. Stop every other shelly-manager program, then start again. The lock file is "+restore.LockPath(cfg.DSN))
				} else {
					assert.Contains(t, logged, "Waiting for a running server to stop before the stored passwords are encrypted")
					assert.Contains(t, err.Error(), "A server is still running on this database. No stored password was changed. Stop every server, then start this one.")
				}
				assert.Equal(t, before, stored(t, cfg, columns))
				assert.Nil(t, keyRow(t, cfg))
			})

			t.Run("two starts at once", func(t *testing.T) {
				cfg, columns := filled(t, target)
				second := make(chan error, 1)
				passes := 0
				setHook(t, "passing", func(*gorm.DB) {
					if passes++; passes > 1 {
						return
					}
					go func() {
						quiet := keyed(cfg, keyA, nil, "")
						quiet.LogLevel = "silent"
						m, err := NewManagerWithLogger(quiet, testLogger(t))
						if m != nil {
							_ = m.Close()
						}
						second <- err
					}()
					if !sqlite {
						select {
						case err := <-second:
							t.Errorf("the second start did not wait: %v", err)
							second <- err
						case <-time.After(time.Second):
						}
						return
					}
					select {
					case err := <-second:
						second <- err
					case <-time.After(20 * time.Second):
						t.Error("the second start waits")
					}
				})
				started(t, keyed(cfg, keyA, nil, ""))
				err := <-second
				if sqlite {
					assert.ErrorContains(t, err, "a restore or a key change is running on this database")
					started(t, keyed(cfg, keyA, nil, ""))
				} else {
					assert.NoError(t, err)
				}
				assert.Equal(t, 1, passes)
				opened(t, cfg, columns, keyA, nil)
			})

			if !sqlite {
				t.Run("a server with the old key waits to join", func(t *testing.T) {
					cfg, _ := filled(t, target)
					started(t, keyed(cfg, keyA, nil, ""))
					old := make(chan error, 1)
					setHook(t, "passing", func(*gorm.DB) {
						go func() {
							quiet := keyed(cfg, keyA, nil, "")
							quiet.LogLevel = "silent"
							m, err := NewManagerWithLogger(quiet, testLogger(t))
							if m != nil {
								_ = m.Close()
							}
							old <- err
						}()
						select {
						case err := <-old:
							t.Errorf("the old server did not wait: %v", err)
							old <- err
						case <-time.After(time.Second):
						}
					})
					m, _, err := start(t, keyed(cfg, keyB, keyA, ""))
					require.NoError(t, err)
					assert.ErrorContains(t, <-old, "encrypted with key "+keyB.ID()+", and the key that is set is "+keyA.ID())
					assert.Len(t, listedServers(t, cfg), 1)
					require.NoError(t, m.Close())
				})
				return
			}

			t.Run("the lock of an ordinary start", func(t *testing.T) {
				// shared says whether another program gets the shared lock at that moment.
				shared := func(cfg provider.DatabaseConfig) bool {
					release, err := restore.Lock(cfg.DSN, false)
					if err != nil {
						require.ErrorIs(t, err, restore.ErrLocked)
						return false
					}
					release()
					return true
				}
				upgradeAgain := func(cfg provider.DatabaseConfig) {
					db := openTarget(t, cfg)
					require.NoError(t, db.Exec("DELETE FROM schema_steps WHERE number = (SELECT MAX(number) FROM schema_steps)").Error)
					closeTarget(t, db)
				}
				var during []bool

				// The key fits and nothing is owed: others get in before the upgrade runs.
				cfg, _ := filled(t, target)
				started(t, keyed(cfg, keyA, nil, ""))
				upgradeAgain(cfg)
				setHook(t, "locked", func(*gorm.DB) { during = append(during, shared(cfg)) })
				m, _, err := start(t, keyed(cfg, keyA, nil, ""))
				require.NoError(t, err)
				assert.Equal(t, []bool{true}, during)
				_, err = restore.Lock(cfg.DSN, true)
				assert.ErrorIs(t, err, restore.ErrLocked, "an open database holds the shared lock")
				require.NoError(t, m.Close())

				// No table yet and a step to run: the step of a later change makes it, and the pass is then due.
				during = nil
				cfg = target.open(t)
				setHook(t, "locked", func(*gorm.DB) { during = append(during, shared(cfg)) })
				m, _, err = start(t, keyed(cfg, keyA, nil, ""))
				require.NoError(t, err)
				assert.Equal(t, []bool{false}, during)
				assert.True(t, shared(cfg))
				require.NoError(t, m.Close())
			})
		})
	}
}

// A staged restore is put back where the pass on it fails, and stays where the start stops after it.
func TestPassStagedRestore(t *testing.T) {
	keyA, keyB := passKey(t, 'a'), passKey(t, 'b')
	sqlite := sqliteUpgradeTargets()[0]
	rowOf := func(t *testing.T, cfg provider.DatabaseConfig) string { return keyRow(t, cfg).KeyID }

	t.Run("a failed pass", func(t *testing.T) {
		live, _ := filled(t, sqlite)
		staged, _ := filled(t, sqlite)
		db := openTarget(t, staged)
		require.NoError(t, db.Exec("ALTER TABLE notification_histories RENAME COLUMN error TO gone").Error)
		closeTarget(t, db)
		require.NoError(t, restore.Stage(context.Background(), live.DSN, staged.DSN, "backup-1", false))
		started(t, keyed(live, keyA, nil, ""))
		result, err := restore.LastResult(live.DSN)
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.Equal(t, restore.StatusFailed, result.Status)
		assert.Equal(t, keyA.ID(), rowOf(t, live))
	})

	t.Run("the stop after a lost key", func(t *testing.T) {
		live, _ := filled(t, sqlite)
		staged, _ := filled(t, sqlite)
		started(t, keyed(staged, keyA, nil, ""))
		require.NoError(t, restore.Stage(context.Background(), live.DSN, staged.DSN, "backup-2", false))
		_, _, err := start(t, keyed(live, keyB, nil, keyA.ID()))
		require.ErrorContains(t, err, removedSaid)
		assert.Equal(t, keyB.ID(), rowOf(t, live), "the restore was put back")
	})

	t.Run("a journal mode that is not set back", func(t *testing.T) {
		live, _ := filled(t, sqlite)
		live.Options = map[string]string{"journal_mode": "PERSIST"}
		staged, _ := filled(t, sqlite)
		db := openTarget(t, staged)
		require.NoError(t, db.Exec("UPDATE devices SET name = 'from-backup'").Error)
		closeTarget(t, db)
		require.NoError(t, restore.Stage(context.Background(), live.DSN, staged.DSN, "backup-3", false))
		// SQLite takes this change at any time: the statement is made to fail.
		setHook(t, "restoring", func(db *gorm.DB) { _ = db.AddError(errors.New("made-up failure")) })
		_, _, err := start(t, keyed(live, keyA, nil, ""))
		require.ErrorContains(t, err, "set the journal mode persist")
		// The failed start left the restored and encrypted database in place.
		assert.Equal(t, keyA.ID(), rowOf(t, live))

		setHook(t, "restoring", func(*gorm.DB) {})
		started(t, keyed(live, keyA, nil, ""))
		db = openTarget(t, live)
		defer closeTarget(t, db)
		var name string
		require.NoError(t, db.Raw("SELECT name FROM devices LIMIT 1").Scan(&name).Error)
		assert.Equal(t, "from-backup", name, "the restore was put back")
		assert.Equal(t, keyA.ID(), rowOf(t, live))
	})
}
