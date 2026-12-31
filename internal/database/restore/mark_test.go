package restore

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// However the file is packed, it is seen to hold no passwords, and what keeps the saved ones gets the
// unpacked copy, also on a dry run. Its failure stages nothing.
func TestStageHandsTheUnpackedCopyToKeep(t *testing.T) {
	plain := filepath.Join(t.TempDir(), "backup.sqlite")
	db, err := sql.Open(sqlite.DriverName, plain)
	require.NoError(t, err)
	_, err = db.Exec("CREATE TABLE devices (id INTEGER PRIMARY KEY)")
	require.NoError(t, err)
	_, err = db.Exec(fmt.Sprintf("PRAGMA application_id = %d", NoPasswordsMark))
	require.NoError(t, err)
	require.NoError(t, db.Close())
	data, err := os.ReadFile(plain)
	require.NoError(t, err)

	var zipped, packed bytes.Buffer
	gz := gzip.NewWriter(&zipped)
	_, err = gz.Write(data)
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	archive := zip.NewWriter(&packed)
	entry, err := archive.Create("backup.sqlite")
	require.NoError(t, err)
	_, err = entry.Write(data)
	require.NoError(t, err)
	require.NoError(t, archive.Close())

	for name, content := range map[string][]byte{
		"backup.sqlite": data, "backup.sqlite.gz": zipped.Bytes(), "backup.sqlite.zip": packed.Bytes(),
	} {
		assert.True(t, HoldsNoPasswords(content), name)
		file := filepath.Join(t.TempDir(), name)
		require.NoError(t, os.WriteFile(file, content, 0o600))
		for _, dryRun := range []bool{true, false} {
			live := filepath.Join(t.TempDir(), "shelly.db")
			var got []byte
			failed := errors.New("made up")
			err = Stage(context.Background(), live, file, "bare", dryRun, func(_ context.Context, unpacked string) error {
				got, err = os.ReadFile(unpacked)
				require.NoError(t, err)
				return failed
			})
			assert.ErrorIs(t, err, failed, name)
			assert.Equal(t, data, got, name)
			assert.NoFileExists(t, filepath.Join(Dir(live), stagedName), name)
		}
	}
	for _, content := range [][]byte{nil, []byte("made up"), {0x1f, 0x8b}, []byte("PK\x03\x04"), data[:60]} {
		assert.False(t, HoldsNoPasswords(content), "%q", content)
	}
}
