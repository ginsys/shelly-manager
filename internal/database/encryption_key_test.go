package database

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

func TestEncryptionKey(t *testing.T) { testEncryptionKey(t, sqliteUpgradeTargets()) }

func TestEncryptionKeyProviders(t *testing.T) { testEncryptionKey(t, serverUpgradeTargets()) }

// Made-up keys.
func keyOf(t *testing.T, b byte) *seal.Key {
	t.Helper()
	key, err := seal.NewKey(bytes.Repeat([]byte{b}, 32))
	require.NoError(t, err)
	return key
}

// otherRow makes the key row that of another key: its id and its word.
const otherRow = "UPDATE encryption_key SET key_id = ?, word = ?"

func wordOf(key *seal.Key) string { return strings.Trim(string(key.Seal([]byte(keyWord))), `"`) }

func withKey(cfg provider.DatabaseConfig, key *seal.Key) provider.DatabaseConfig {
	cfg.Key = key
	return cfg
}

// encrypted is the database of cfg, built by a server start, with the key row of key.
func encrypted(t *testing.T, cfg provider.DatabaseConfig, key *seal.Key) provider.DatabaseConfig {
	t.Helper()
	require.NoError(t, openServer(t, cfg).Close())
	db := openTarget(t, cfg)
	require.NoError(t, db.AutoMigrate(&EncryptionKey{}))
	require.NoError(t, WriteEncryptionKey(db, key))
	closeTarget(t, db)
	return cfg
}

func closeTarget(t *testing.T, db *gorm.DB) {
	t.Helper()
	pool, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close())
}

// loggedStart is a server start whose log is read back.
func loggedStart(t *testing.T, cfg provider.DatabaseConfig) (*Manager, func() string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "start.log")
	logger, err := logging.New(logging.Config{Level: "info", Format: "text", Output: path})
	require.NoError(t, err)
	cfg.LogLevel = "silent"
	m, err := NewManagerWithLogger(cfg, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	return m, func() string {
		text, readErr := os.ReadFile(path)
		require.NoError(t, readErr)
		return string(text)
	}
}

const notYet = "does not encrypt yet"

func testEncryptionKey(t *testing.T, targets []upgradeTarget) {
	every, limit := serverRenewEvery, serverRenewLimit
	t.Cleanup(func() { serverRenewEvery, serverRenewLimit = every, limit })
	serverRenewEvery, serverRenewLimit = 50*time.Millisecond, 2*time.Second

	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			keyA, keyB := keyOf(t, 1), keyOf(t, 2)
			noKeyText := "No encryption key. This database was encrypted with key " + keyA.ID() + "."
			wrongText := "This database was encrypted with key " + keyA.ID() + ", and the key that is set is " +
				keyB.ID() + ". Nothing was changed."

			t.Run("the right key", func(t *testing.T) {
				cfg := encrypted(t, target.open(t), keyA)
				m, logged := loggedStart(t, withKey(cfg, keyA))
				require.NoError(t, m.GetDB().Create(&ConfigTemplate{
					Name: "sealed", Scope: "global", DeviceType: "all",
					Config: json.RawMessage(`{"wifi":{"sta":{"pass":"made-up-word"}}}`),
				}).Error)
				var stored string
				require.NoError(t, m.GetDB().Raw("SELECT config FROM config_templates WHERE name = 'sealed'").Scan(&stored).Error)
				assert.Contains(t, stored, "enc:v1:", "the key is not in use")
				assert.NotContains(t, stored, "made-up-word")
				assert.NotContains(t, logged(), notYet)
			})

			t.Run("another key", func(t *testing.T) {
				cfg := encrypted(t, target.open(t), keyA)
				var before []byte
				// The SQLite file is one a server left: in write-ahead mode and checkpointed. Connecting
				// sets that mode, so a file that never had it changes by the connect alone.
				if target.name == "sqlite" {
					before = readFile(t, cfg.DSN)
				}
				err := refusedStart(t, withKey(cfg, keyB))
				assert.ErrorContains(t, err, wrongText)
				assert.ErrorContains(t, err, "SHELLY_SECURITY_ENCRYPTION_KEY_OLD=lost:"+keyA.ID())
				assert.Empty(t, listedServers(t, cfg))
				if target.name == "sqlite" {
					assert.True(t, bytes.Equal(before, readFile(t, cfg.DSN)), "the file changed")
				}
			})

			t.Run("no key", func(t *testing.T) {
				cfg := encrypted(t, target.open(t), keyA)
				err := refusedStart(t, cfg)
				assert.ErrorContains(t, err, noKeyText)
				assert.ErrorContains(t, err, "If it is lost, set a new key: the server then says how to go on.")
			})

			for name, change := range map[string][]any{
				"a word that does not open": {"UPDATE encryption_key SET word = ?", "enc:v1:AAAA"},
				"another word": {"UPDATE encryption_key SET word = ?",
					strings.Trim(string(keyA.Seal([]byte("made-up-word"))), `"`)},
				"an id of another shape": {"UPDATE encryption_key SET key_id = ?", "not-an-i"},
			} {
				t.Run(name, func(t *testing.T) {
					cfg := encrypted(t, target.open(t), keyA)
					db := openTarget(t, cfg)
					require.NoError(t, db.Exec(change[0].(string), change[1:]...).Error)
					closeTarget(t, db)
					err := refusedStart(t, withKey(cfg, keyA))
					assert.ErrorContains(t, err, "key row of this database is damaged")
					assert.NotContains(t, err.Error(), "not-an-i")
				})
			}

			t.Run("two rows", func(t *testing.T) {
				cfg := encrypted(t, target.open(t), keyA)
				db := openTarget(t, cfg)
				require.NoError(t, db.Exec("INSERT INTO encryption_key (id, key_id, word, cleanup_owed) "+
					"SELECT 2, key_id, word, cleanup_owed FROM encryption_key").Error)
				if target.name == "sqlite" {
					require.NoError(t, db.Exec("UPDATE encryption_key SET cleanup_owed = 'made up' WHERE id = 2").Error)
				}
				closeTarget(t, db)
				assert.ErrorContains(t, refusedStart(t, withKey(cfg, keyA)), "key row of this database is damaged")
			})

			// A file in another journal mode, as a staged restore leaves it: only the mode is switched.
			if target.name == "sqlite" {
				t.Run("another key, a file not in write-ahead mode", func(t *testing.T) {
					cfg := encrypted(t, target.open(t), keyA)
					db := openTarget(t, cfg)
					require.NoError(t, db.Exec("INSERT INTO config_templates (name, scope, device_type, config) "+
						`VALUES ('kept', 'global', 'all', '{}')`).Error)
					require.NoError(t, db.Exec("PRAGMA journal_mode = DELETE").Error)
					closeTarget(t, db)
					before := readFile(t, cfg.DSN)
					assert.ErrorContains(t, refusedStart(t, withKey(cfg, keyB)), wrongText)
					// Connecting sets the write-ahead mode, which the header says; no page of a table differs.
					db = openTarget(t, cfg)
					var rows, mode []string
					require.NoError(t, db.Raw("SELECT name || config FROM config_templates").Scan(&rows).Error)
					require.NoError(t, db.Raw("PRAGMA journal_mode").Scan(&mode).Error)
					closeTarget(t, db)
					assert.Equal(t, []string{"kept{}"}, rows)
					assert.Equal(t, []string{"wal"}, mode)
					assert.Equal(t, len(before), len(readFile(t, cfg.DSN)))
					m := openServer(t, withKey(cfg, keyA))
					var names []string
					require.NoError(t, m.GetDB().Raw("SELECT name FROM config_templates").Scan(&names).Error)
					assert.Equal(t, []string{"kept"}, names)
				})
			}

			t.Run("a row with another number", func(t *testing.T) {
				cfg := encrypted(t, target.open(t), keyA)
				db := openTarget(t, cfg)
				require.NoError(t, db.Exec("UPDATE encryption_key SET id = 2").Error)
				closeTarget(t, db)
				assert.ErrorContains(t, refusedStart(t, cfg), noKeyText)
			})

			t.Run("a key and no table", func(t *testing.T) {
				cfg := target.open(t)
				m, logged := loggedStart(t, withKey(cfg, keyA))
				assert.Contains(t, logged(), notYet)
				require.NoError(t, m.GetDB().Create(&ConfigTemplate{
					Name: "plain", Scope: "global", DeviceType: "all", Config: json.RawMessage(`{"wifi":{"sta":{"pass":"made-up-word"}}}`),
				}).Error)
				var stored string
				require.NoError(t, m.GetDB().Raw("SELECT config FROM config_templates WHERE name = 'plain'").Scan(&stored).Error)
				assert.Contains(t, stored, "made-up-word")
			})

			t.Run("the row changes while the server joins the list", func(t *testing.T) {
				cfg := encrypted(t, target.open(t), keyA)
				other := openTarget(t, cfg)
				upgradeHook = func(point string, _ *gorm.DB) {
					if point == "listed" {
						require.NoError(t, WriteEncryptionKey(other, keyB))
					}
				}
				t.Cleanup(func() { upgradeHook = nil })
				err := refusedStart(t, withKey(cfg, keyA))
				assert.ErrorContains(t, err, "encrypted with key "+keyB.ID())
				assert.Empty(t, listedServers(t, cfg))
			})

			running := func(change string, args ...any) func(t *testing.T, cfg provider.DatabaseConfig, m *Manager, want string) {
				return func(t *testing.T, cfg provider.DatabaseConfig, m *Manager, want string) {
					t.Helper()
					require.Len(t, listedServers(t, cfg), 1)
					require.NoError(t, openTarget(t, cfg).Exec(change, args...).Error)
					lost(t, m, want)
					assert.Empty(t, listedServers(t, cfg), "the server is still listed")
					assert.ErrorContains(t, m.Ready(context.Background()), want)
					for name, write := range map[string]error{
						"create": m.GetDB().Create(&Device{MAC: "AA0000000009"}).Error,
						"update": m.GetDB().Model(&Device{}).Where("id = ?", 1).Update("name", "x").Error,
						"delete": m.GetDB().Where("id = ?", 1).Delete(&Device{}).Error,
						"exec":   m.GetDB().Exec("UPDATE devices SET name = 'x'").Error,
					} {
						assert.ErrorContains(t, write, want, name)
					}
				}
			}

			t.Run("another key while the server runs", func(t *testing.T) {
				cfg := encrypted(t, target.open(t), keyA)
				m := openServer(t, withKey(cfg, keyA))
				running(otherRow, keyB.ID(), wordOf(keyB))(t, cfg, m,
					"encrypted with key "+keyB.ID()+", and the key that is set is "+keyA.ID())
			})

			t.Run("the row goes while the server runs", func(t *testing.T) {
				cfg := encrypted(t, target.open(t), keyA)
				m := openServer(t, withKey(cfg, keyA))
				running("DELETE FROM encryption_key")(t, cfg, m, "The encryption key row of this database is gone.")
			})

			for name, c := range map[string]struct {
				key  *seal.Key
				want string
			}{
				"a row comes, no key":  {want: noKeyText},
				"a row comes, the key": {key: keyA, want: "encrypted while this server ran: start it again"},
			} {
				t.Run(name, func(t *testing.T) {
					cfg := target.open(t)
					m := openServer(t, withKey(cfg, c.key))
					db := openTarget(t, cfg)
					require.NoError(t, db.AutoMigrate(&EncryptionKey{}))
					require.NoError(t, WriteEncryptionKey(db, keyA))
					lost(t, m, c.want)
					assert.Empty(t, listedServers(t, cfg))
				})
			}

			// A send marks the device pending before its first write to it. The key is lost under it, so
			// it cannot record the end, as when the server is killed.
			t.Run("a send under way does not end as applied", func(t *testing.T) {
				cfg := encrypted(t, target.open(t), keyA)
				m := openServer(t, withKey(cfg, keyA))
				require.NoError(t, m.GetDB().Create(&Device{ID: 1, MAC: "AA0000000001", IP: "192.0.2.1", LastSeen: time.Now(), ConfigApplied: true}).Error)
				repo := configuration.NewGormConfigRepository(m.GetDB(), testLogger(t))
				require.NoError(t, repo.SetDeviceSettingsSentAt(1, time.Now()))
				require.NoError(t, repo.SetDeviceConfigApplied(1, false))
				require.NoError(t, openTarget(t, cfg).Exec(otherRow, keyB.ID(), wordOf(keyB)).Error)
				lost(t, m, keyB.ID())
				assert.ErrorContains(t, repo.SetDeviceSettingsSentAt(1, time.Now()), keyB.ID())
				assert.ErrorContains(t, repo.SetDeviceConfigApplied(1, true), keyB.ID())
				require.NoError(t, m.Close())
				var pending int
				require.NoError(t, openTarget(t, cfg).Raw("SELECT COUNT(*) FROM devices WHERE NOT config_applied").Scan(&pending).Error)
				assert.Equal(t, 1, pending)
			})

			t.Run("no answer changes nothing", func(t *testing.T) {
				cfg := encrypted(t, target.open(t), keyA)
				if target.name == "sqlite" {
					// A writer keeps readers out only without the write-ahead log.
					cfg.Options = map[string]string{"journal_mode": "DELETE", "busy_timeout": "50"}
				}
				serverRenewLimit = 200 * time.Millisecond
				t.Cleanup(func() { serverRenewLimit = 2 * time.Second })
				m, logged := loggedStart(t, withKey(cfg, keyA))
				release := lockKeyRow(t, cfg)
				require.Eventually(t, func() bool { return bytes.Contains([]byte(logged()), []byte("Failed to read the encryption key row")) },
					10*time.Second, 20*time.Millisecond)
				release()
				time.Sleep(5 * serverRenewEvery)
				select {
				case <-m.KeyLost():
					t.Fatal(m.KeyRefusal())
				default:
				}
				require.NoError(t, m.Ready(context.Background()))
				require.NoError(t, m.GetDB().Create(&Device{MAC: "AA0000000009", LastSeen: time.Now()}).Error)
				// And it goes on reading.
				other := openTarget(t, cfg)
				require.Eventually(t, func() bool {
					return other.Exec(otherRow, keyB.ID(), wordOf(keyB)).Error == nil
				}, 10*time.Second, 20*time.Millisecond, "the renewals keep the file busy")
				lost(t, m, keyB.ID())
			})
		})
	}
}

// lost waits until the server says that its key is lost, with want in the reason.
func lost(t *testing.T, m *Manager, want string) {
	t.Helper()
	select {
	case <-m.KeyLost():
	case <-time.After(10 * time.Second):
		t.Fatal("the server goes on")
	}
	require.ErrorContains(t, m.KeyRefusal(), want)
}

// lockKeyRow makes every read of the key row hang until the returned function runs.
func lockKeyRow(t *testing.T, cfg provider.DatabaseConfig) func() {
	t.Helper()
	conn := connection(t, cfg)
	var lock, unlock []string
	switch cfg.Provider {
	case "postgresql":
		lock, unlock = []string{"BEGIN", "LOCK TABLE encryption_key IN ACCESS EXCLUSIVE MODE"}, []string{"ROLLBACK"}
	case "mysql":
		lock, unlock = []string{"LOCK TABLES encryption_key WRITE"}, []string{"UNLOCK TABLES"}
	default:
		lock, unlock = []string{"BEGIN EXCLUSIVE"}, []string{"ROLLBACK"}
	}
	run := func(statements []string) {
		for _, statement := range statements {
			require.NoError(t, execOn(conn, statement), fmt.Sprintf("%s: %s", cfg.Provider, statement))
		}
	}
	run(lock)
	return func() { run(unlock) }
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

// A file: address takes the lock too. A server with a key does not start without it.
func TestEncryptionKeyLock(t *testing.T) {
	sqlite := func(dsn string) provider.DatabaseConfig {
		return provider.DatabaseConfig{Provider: "sqlite", DSN: dsn}
	}
	t.Run("a file: address is locked", func(t *testing.T) {
		live := filepath.Join(t.TempDir(), "shelly.db")
		m := openServer(t, sqlite("file:"+live+"?_busy_timeout=5000"))
		_, err := restore.Lock(live, true)
		assert.ErrorIs(t, err, restore.ErrLocked)
		require.NoError(t, m.Close())
		release, err := restore.Lock(live, true)
		require.NoError(t, err)
		assert.ErrorContains(t, refusedStart(t, sqlite("file:"+live)), "a restore or a key change is running")
		release()
		_, ok := RestoreTarget(sqlite("file:" + live))
		assert.False(t, ok, "a restore must go on refusing a file: address")
	})
	// The name in the address, and the file SQLite opens for it.
	// The test name must not hold the characters itself: it is part of the directory.
	for name, c := range map[string]struct{ address, file string }{
		"an escaped space":         {"my%20db.db", "my db.db"},
		"an escaped question mark": {"my%3Fdb.db", "my?db.db"},
		"a fragment":               {"frag.db#live", "frag.db"},
	} {
		t.Run("locked where SQLite opens an address with "+name, func(t *testing.T) {
			dir := t.TempDir()
			m := openServer(t, sqlite("file://"+dir+"/"+c.address))
			t.Cleanup(func() { _ = m.Close() })
			opened := filepath.Join(dir, c.file)
			require.FileExists(t, opened)
			_, err := restore.Lock(opened, true)
			assert.ErrorIs(t, err, restore.ErrLocked)
		})
	}
	for _, form := range []string{"", "file:"} {
		t.Run("no lock to take, "+form, func(t *testing.T) {
			live := filepath.Join(t.TempDir(), "shelly.db")
			require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "missing", "lock"), restore.LockPath(live)))
			err := refusedStart(t, withKey(sqlite(form+live), keyOf(t, 1)))
			assert.ErrorContains(t, err, restore.LockPath(live))
			require.NoError(t, openServer(t, sqlite(form+live)).Close())
			// A command warns as it does without a key.
			m, err := NewManagerKeepingRestore(withKey(sqlite(form+live), keyOf(t, 1)), testLogger(t))
			require.NoError(t, err)
			require.NoError(t, m.Close())
		})
	}
	for _, dsn := range []string{":memory:", "file::memory:?cache=shared", "file:x?mode=memory", "file:%3Amemory%3A", "x?vfs=memdb", ""} {
		_, ok := lockTarget(sqlite(dsn))
		assert.False(t, ok, dsn)
	}
}

// A staged restore of a database with another key does not take: the server starts on the one it had.
func TestEncryptionKeyStagedRestore(t *testing.T) {
	sqlite := sqliteUpgradeTargets()[0]
	live, other := encrypted(t, sqlite.open(t), keyOf(t, 1)), encrypted(t, sqlite.open(t), keyOf(t, 2))
	require.NoError(t, restore.Stage(context.Background(), live.DSN, other.DSN, "backup-1", false))
	m := openServer(t, withKey(live, keyOf(t, 1)))
	var id string
	require.NoError(t, m.GetDB().Raw("SELECT key_id FROM encryption_key").Scan(&id).Error)
	assert.Equal(t, keyOf(t, 1).ID(), id)
	result, err := restore.LastResult(live.DSN)
	require.NoError(t, err)
	require.NotNil(t, result, "no restore was tried")
	assert.Equal(t, restore.StatusFailed, result.Status)
	assert.Contains(t, result.Error, "the previous database was put back")
}

// Opening a backup file does not look at the key of the server, which it does not have.
func TestOpenBackupWithAKeyRow(t *testing.T) {
	cfg := encrypted(t, sqliteUpgradeTargets()[0].open(t), keyOf(t, 1))
	opened, err := OpenBackup(context.Background(), cfg.DSN, t.TempDir(), testLogger(t))
	require.NoError(t, err)
	require.NoError(t, opened.Close())
}
