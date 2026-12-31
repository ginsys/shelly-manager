package secrets

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
)

func TestApplyToConfigReadsTheEncryptionKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old")
	require.NoError(t, os.WriteFile(path, []byte("lost:0123abcd\n"), 0o600))
	t.Setenv("SHELLY_SECURITY_ENCRYPTION_KEY", "made-up-key")
	t.Setenv("SHELLY_SECURITY_ENCRYPTION_KEY_OLD", "")
	t.Setenv("SHELLY_SECURITY_ENCRYPTION_KEY_OLD_FILE", path)
	cfg := &config.Config{}
	require.NoError(t, ApplyToConfig(cfg))
	assert.Equal(t, "made-up-key", cfg.Security.EncryptionKey)
	assert.Equal(t, "lost:0123abcd", cfg.Security.EncryptionKeyOld)
}
