package sync

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

func madeUpKey(t *testing.T, b byte) *seal.Key {
	t.Helper()
	raw := make([]byte, 32)
	raw[0] = b
	key, err := seal.NewKey(raw)
	require.NoError(t, err)
	return key
}

// encryptedWith is installation() as a server with key holds it, opened without that server.
func encryptedWith(t *testing.T, key *seal.Key) *gorm.DB {
	t.Helper()
	cfg := provider.DatabaseConfig{Provider: "sqlite", DSN: filepath.Join(t.TempDir(), "shelly.db"), LogLevel: "silent"}
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	manager, err := database.NewManagerWithLogger(cfg, logger)
	require.NoError(t, err)
	installation().seedInto(t, manager.GetDB())
	require.NoError(t, manager.GetDB().AutoMigrate(&database.EncryptionKey{}))
	require.NoError(t, manager.Close())
	cfg.Key = key
	manager, err = database.NewManagerWithLogger(cfg, logger)
	require.NoError(t, err)
	require.NoError(t, manager.Close())
	raw, err := gorm.Open(sqlite.Open(cfg.DSN), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() {
		if pool, poolErr := raw.DB(); poolErr == nil {
			_ = pool.Close()
		}
	})
	return raw
}

// The saved passwords of an encrypted database go into the file readable. One that the key does not
// open, and one that is lost already, is no password to keep: the place is named.
func TestKeepPasswords_OfAnEncryptedDatabase(t *testing.T) {
	key, other := madeUpKey(t, 1), madeUpKey(t, 2)
	device := func(db *gorm.DB, name string) (settings string) {
		require.NoError(t, db.Raw("SELECT settings FROM devices WHERE name = ?", name).Row().Scan(&settings))
		return settings
	}
	live := encryptedWith(t, key)
	require.Contains(t, device(live, "kitchen"), "enc:v1:", "the saved password is not encrypted")

	t.Run("its own values", func(t *testing.T) {
		file := installation().fileWithoutPasswords(t)
		need, err := KeepPasswords(context.Background(), live, file, key)
		require.NoError(t, err)
		assert.Empty(t, need)
		assert.Contains(t, device(file, "kitchen"), "login-word")
		assert.NotContains(t, device(file, "kitchen"), "enc:v1:")
	})
	t.Run("a value of another key and a lost one", func(t *testing.T) {
		changed := encryptedWith(t, key)
		set := func(name, password string) {
			require.NoError(t, changed.Exec("UPDATE devices SET settings = ? WHERE name = ?",
				`{"auth_user":"admin","auth_pass":`+password+`}`, name).Error)
		}
		set("kitchen", string(other.Seal([]byte("made-up-foreign"))))
		set("hall", `"`+seal.Lost+`"`)
		file := installation().fileWithoutPasswords(t)

		need, err := KeepPasswords(context.Background(), changed, file, key)

		require.NoError(t, err)
		assert.Contains(t, need, "Device kitchen (AA0000000001): login password")
		assert.Contains(t, need, "Device hall (192.0.2.2): login password")
		assert.NotContains(t, device(file, "kitchen"), "enc:v1:")
		assert.Contains(t, device(file, "kitchen"), seal.Lost)
		assert.Contains(t, device(file, "hall"), seal.Lost)
	})
	// A name is not stored sealed, so it is read as it is whatever it looks like.
	t.Run("a name that looks like a value of another key", func(t *testing.T) {
		name := strings.Trim(string(other.Seal([]byte("made-up-name"))), `"`)
		named := encryptedWith(t, key)
		file := installation().fileWithoutPasswords(t)
		for _, db := range []*gorm.DB{named, file} {
			require.NoError(t, db.Exec("UPDATE config_templates SET name = ?", name).Error)
		}

		need, err := KeepPasswords(context.Background(), named, file, key)

		require.NoError(t, err)
		assert.Empty(t, need)
		var config string
		require.NoError(t, file.Raw("SELECT config FROM config_templates").Row().Scan(&config))
		assert.Contains(t, config, "template-word")
	})
	for name, given := range map[string]*seal.Key{"no key": nil, "another key": other} {
		t.Run(name, func(t *testing.T) {
			_, err := KeepPasswords(context.Background(), live, installation().fileWithoutPasswords(t), given)
			assert.ErrorIs(t, err, ErrSavedUnreadable)
		})
	}
}
