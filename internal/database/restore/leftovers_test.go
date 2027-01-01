package restore

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// A run that is killed while it prepares a backup leaves the unpacked file and its side files, which
// can hold readable passwords. The next start removes them.
func TestApplyPending_RemovesWhatAKilledRunLeft(t *testing.T) {
	live := filepath.Join(t.TempDir(), "shelly.db")
	dir := Dir(live)
	require.NoError(t, os.MkdirAll(dir, 0o750))
	var left []string
	for _, side := range []string{"", "-wal", "-shm", "-journal", ".lock"} {
		path := filepath.Join(dir, stagedName+".tmp"+side)
		require.NoError(t, os.WriteFile(path, []byte("made-up-word"), 0o600))
		left = append(left, path)
	}
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)

	assert.False(t, ApplyPending(live, logger))

	for _, path := range left {
		assert.NoFileExists(t, path)
	}
}
