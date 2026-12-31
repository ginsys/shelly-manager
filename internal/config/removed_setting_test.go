package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A settings file written for an older server can still hold sync.import_base_dir.
func TestLoadAcceptsTheRemovedImportDirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.yaml")
	require.NoError(t, os.WriteFile(file, []byte("sync:\n  import_base_dir: /srv/in\n  export_base_dir: /srv/out\n"), 0o600))

	cfg, err := Load(file)
	require.NoError(t, err)
	require.Equal(t, "/srv/out", cfg.Sync.ExportBaseDir)
}
