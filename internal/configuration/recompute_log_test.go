package configuration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// A recompute leaves out a stored template that it cannot read. The warning names the template and
// quotes nothing of its settings.
func TestRecompute_UnreadableTemplateIsNamedWithoutItsSettings(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "recompute.log")
	logger, err := logging.New(logging.Config{Level: logging.LevelDebug, Format: "json", Output: logFile})
	require.NoError(t, err)
	repo := newMockRepository()
	repo.addDevice(1)
	require.NoError(t, repo.CreateTemplate(&ServiceConfigTemplate{
		Name: "Plugs", Scope: "global", Config: json.RawMessage(`{"mqtt":{"port":12345678901234567890}}`),
	}))
	repo.devices[1].TemplateIDs = "[1]"

	require.NoError(t, NewConfigurationService(repo, Engine{}, logger).RecomputeDesiredConfig(1))

	logged, err := os.ReadFile(logFile)
	require.NoError(t, err)
	require.Contains(t, string(logged), "Failed to parse template config", "the control: the line is written")
	assert.Contains(t, string(logged), `"template_id":1`)
	assert.Contains(t, string(logged), `"template_name":"Plugs"`)
	assert.NotContains(t, string(logged), "12345678901234567890")
}
