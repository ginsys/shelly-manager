package restore

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func unlock(a *Alone) error {
	return syscall.Flock(int(a.f.Fd()), syscall.LOCK_UN) //nolint:gosec // a descriptor fits an int
}

// The exclusive lock becomes the shared one, and says where another program got in between.
func TestLockAlone(t *testing.T) {
	setup := func(t *testing.T) (string, *Alone) {
		t.Helper()
		live := filepath.Join(t.TempDir(), "shelly.db")
		require.NoError(t, os.WriteFile(live, []byte("made up"), 0o600))
		alone, err := LockAlone(live)
		require.NoError(t, err)
		t.Cleanup(alone.Release)
		_, err = Lock(live, false)
		require.ErrorIs(t, err, ErrLocked)
		_, err = LockAlone(live)
		require.ErrorIs(t, err, ErrLocked)
		return live, alone
	}
	between := func(t *testing.T, do func()) {
		t.Helper()
		betweenLocks = do
		t.Cleanup(func() { betweenLocks = nil })
	}

	t.Run("nobody came", func(t *testing.T) {
		live, alone := setup(t)
		require.NoError(t, alone.Share())
		release, err := Lock(live, false)
		require.NoError(t, err)
		release()
		_, err = Lock(live, true)
		assert.ErrorIs(t, err, ErrLocked)
	})

	t.Run("another program holds it", func(t *testing.T) {
		_, alone := setup(t)
		between(t, func() {
			// The first half of the change, as the kernel does it, and then another program.
			require.NoError(t, unlock(alone))
			other, err := LockAlone(alone.live)
			require.NoError(t, err)
			t.Cleanup(other.Release)
		})
		assert.ErrorIs(t, alone.Share(), ErrLocked)
	})

	t.Run("a restore came and went", func(t *testing.T) {
		live, alone := setup(t)
		between(t, func() {
			require.NoError(t, os.WriteFile(live+".new", []byte("restored"), 0o600))
			require.NoError(t, os.Rename(live+".new", live))
		})
		assert.ErrorIs(t, alone.Share(), ErrReplaced)
	})
}
