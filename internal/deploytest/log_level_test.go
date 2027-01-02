package deploytest

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// ginsys/shelly-manager#1201: a level in the settings file is fixed, so the package writes one only
// where a parameter gives it, and a person can change it on the Admin page otherwise.
func TestLogLevelOnlyWhereGiven(t *testing.T) {
	logging := func(params map[string]any) map[string]string {
		var settings struct {
			Logging map[string]string `yaml:"logging"`
		}
		text, _ := settingsMap(t, Render(t, params)).Get("data", "shelly-manager.yaml").(string)
		require.NoError(t, yaml.Unmarshal([]byte(text), &settings))
		return settings.Logging
	}

	assert.Equal(t, map[string]string{"format": "text", "output": "stdout"}, logging(minimal()))
	given := minimal(map[string]any{"settings": map[string]any{"logging": map[string]any{"level": "info"}}})
	assert.Equal(t, "info", logging(given)["level"])
}
