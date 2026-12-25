package configuration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// An import reads the device's secrets along with its settings. Not even the debug log holds them.
func TestImportFromDevice_WritesNoSettingToTheDebugLog(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "import.log")
	logger, err := logging.New(logging.Config{Level: logging.LevelDebug, Format: "json", Output: logFile})
	require.NoError(t, err)
	db := setupTestDB(t)
	createTestDevice(t, db, 1, "Test Device", "SHSW-1")
	client := new(mockShellyClient)
	client.On("GetInfo", mock.Anything).Return(&shelly.DeviceInfo{MAC: "AA:BB:CC:DD:EE:FF", Generation: 1}, nil)
	client.On("GetConfig", mock.Anything).Return(&shelly.DeviceConfig{
		Raw: json.RawMessage(`{"ap":{"password":"hunter2"}}`),
	}, nil)

	_, err = NewService(db, logger).ImportFromDevice(1, client)
	require.NoError(t, err)

	logged, err := os.ReadFile(logFile)
	require.NoError(t, err)
	require.Contains(t, string(logged), "Configuration validation successful", "the control: the line is written")
	assert.NotContains(t, string(logged), "hunter2")
}
