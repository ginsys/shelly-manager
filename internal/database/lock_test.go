package database

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
)

func TestOpenDatabaseShutsOutARestore(t *testing.T) {
	live := filepath.Join(t.TempDir(), "new", "shelly.db")

	m, err := NewManagerFromPath(live)
	require.NoError(t, err)
	_, err = restore.Lock(live, true)
	assert.ErrorIs(t, err, restore.ErrLocked, "an open database holds the lock, its directory made by this start included")
	require.NoError(t, m.Close())

	release, err := restore.Lock(live, true)
	require.NoError(t, err, "a closed database holds nothing")
	_, err = NewManagerFromPath(live)
	assert.ErrorContains(t, err, "a restore or a key change is running")
	release()

	m, err = NewManagerFromPath(live)
	require.NoError(t, err)
	require.NoError(t, m.Close())
}

// The factory takes the provider name with blanks around it, so the lock has to as well.
func TestRestoreTargetTrimsTheProviderName(t *testing.T) {
	path, ok := RestoreTarget(provider.DatabaseConfig{Provider: " SQLite ", DSN: "data/shelly.db"})
	assert.True(t, ok)
	assert.Equal(t, "data/shelly.db", path)
}

func TestDatabaseOpensWhereNoLockCanBeTaken(t *testing.T) {
	live := filepath.Join(t.TempDir(), "shelly.db")
	require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "missing", "lock"), restore.LockPath(live)))

	m, err := NewManagerFromPath(live)
	require.NoError(t, err, "a server does not stop for a lock it cannot take")
	require.NoError(t, m.Close())

	_, err = restore.Lock(live, true)
	assert.Error(t, err, "the restore command does not go on without the lock")
}
