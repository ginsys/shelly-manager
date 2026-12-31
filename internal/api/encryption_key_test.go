package api

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
)

// The Configuration card says of the encryption keys only that they are set.
func TestConfiguration_EncryptionKeyIsNotShown(t *testing.T) {
	cfg := &config.Config{}
	cfg.Security.EncryptionKey, cfg.Security.EncryptionKeyOld = "made-up-key-text", "lost:0123abcd"
	h := &Handler{}
	h.SetConfiguration(cfg)
	body, err := json.Marshal(h.configuration)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "made-up-key-text")
	assert.NotContains(t, string(body), "0123abcd")
	found := 0
	for _, row := range h.configuration.Settings {
		if row.Name == "security.encryption_key" || row.Name == "security.encryption_key_old" {
			assert.Equal(t, "set", row.Value, row.Name)
			found++
		}
	}
	assert.Equal(t, 2, found)
}
