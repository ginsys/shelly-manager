package restore

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRoomToRewrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.sqlite")
	require.NoError(t, os.WriteFile(path, make([]byte, 100<<10), 0o600))
	temp := t.TempDir()
	t.Setenv("SQLITE_TMPDIR", temp)
	real := freeBytes
	t.Cleanup(func() { freeBytes = real })

	for name, c := range map[string]struct {
		beside, temp uint64
		refused      string
	}{
		"room in both":      {beside: 1 << 20, temp: 1 << 20},
		"no room beside":    {beside: 300 << 10, temp: 1 << 20, refused: "beside the database to rewrite this backup: about 300 KiB"},
		"no room for temps": {beside: 1 << 20, temp: 200 << 10, refused: "in the temporary directory to rewrite this backup: about 200 KiB"},
	} {
		t.Run(name, func(t *testing.T) {
			freeBytes = func(dir string) (uint64, error) {
				if dir == temp {
					return c.temp, nil
				}
				return c.beside, nil
			}
			err := RoomToRewrite(path)
			if c.refused == "" {
				require.NoError(t, err)
				return
			}
			var refused *CheckError
			require.ErrorAs(t, err, &refused)
			assert.Contains(t, refused.Reason, c.refused)
		})
	}
}
