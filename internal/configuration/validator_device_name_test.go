package configuration

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The name check looks for a real tab or line break, not for the letters n, r and t.
func TestConfigurationValidator_DeviceNameCharacters(t *testing.T) {
	warns := func(t *testing.T, name string) bool {
		t.Helper()
		document, err := json.Marshal(map[string]any{"system": map[string]any{"device": map[string]any{"name": name}}})
		require.NoError(t, err)
		result := NewConfigurationValidator(ValidationLevelBasic, "SHSW-1", 1, nil).ValidateConfiguration(document)
		for _, w := range result.Warnings {
			if w.Code == "SPECIAL_CHARS_DEVICE_NAME" {
				return true
			}
		}
		return false
	}

	assert.False(t, warns(t, "Kitchen light"), "a plain name")
	for _, name := range []string{"Kitchen\nlight", "Kitchen\tlight", "Kitchen\rlight", `Kitchen "light"`, "a<b"} {
		assert.True(t, warns(t, name), "%q", name)
	}
}
