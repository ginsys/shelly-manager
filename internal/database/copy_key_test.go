package database

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// A copy of an encrypted database carries the key row: without it no server can open its values. A copy
// without passwords holds nothing that is encrypted, so it holds no key row either.
func TestCopyToSQLite_KeyRow(t *testing.T) {
	for _, source := range copySources() {
		t.Run(source.name, func(t *testing.T) {
			key := keyOf(t, 1)
			cfg := encrypted(t, source.open(t), key)
			db := openServer(t, withKey(cfg, key)).GetDB()
			// MySQL takes no zero time.
			require.NoError(t, db.Create(&Device{MAC: "AABBCCDDEEFF", Settings: `{"pass":"` + madeUpWord + `"}`,
				LastSeen: seededTime}).Error)
			row, err := readEncryptionKey(db)
			require.NoError(t, err)
			require.NotNil(t, row)

			kept, err := copyOf(t, db)
			require.NoError(t, err)
			carried, err := readEncryptionKey(kept.GetDB())
			require.NoError(t, err)
			require.NotNil(t, carried, "the copy has no key row")
			assert.Equal(t, *row, *carried)
			var stored string
			require.NoError(t, kept.GetDB().Raw("SELECT settings FROM devices").Scan(&stored).Error)
			require.NotContains(t, stored, madeUpWord)
			assert.Contains(t, string(key.OpenText([]byte(stored))), madeUpWord)
			// The control of the search below: the file that keeps the passwords holds the row's word.
			require.True(t, bytes.Contains(fileOf(t, kept), []byte(row.Word)))

			copied, err := copyOf(t, db)
			require.NoError(t, err)
			require.NoError(t, RemovePasswords(context.Background(), copied.GetDB()))
			left, err := readEncryptionKey(copied.GetDB())
			require.NoError(t, err)
			assert.Nil(t, left, "a copy without passwords holds a key row")
			assert.False(t, bytes.Contains(fileOf(t, copied), []byte(row.Word)), "the file holds the word of the key row")

			// Such a copy put in place by hand: the step that makes the table is recorded and does not run
			// again, so the table has to be there for a start with a key to encrypt.
			live := filepath.Join(t.TempDir(), "live.db")
			require.NoError(t, os.WriteFile(live, fileOf(t, copied), 0o600))
			put := keyed(provider.DatabaseConfig{Provider: "sqlite", DSN: live}, key, nil, "")
			started(t, put)
			require.NotNil(t, keyRow(t, put), "the copy is not encrypted")

			// A file from before the step holds no table, and gets none.
			older, err := copyOf(t, db)
			require.NoError(t, err)
			require.NoError(t, older.GetDB().Exec("DROP TABLE encryption_key").Error)
			require.NoError(t, RemovePasswords(context.Background(), older.GetDB()))
			table, err := hasKeyTable(older.GetDB())
			require.NoError(t, err)
			assert.False(t, table)
		})
	}
}
