package configuration

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/shelly"
)

// A stored configuration that cannot be read is replaced by an import, and the replacement is still
// recorded in the history, with no old value.
func TestImportFromDevice_UnreadableStoredConfig(t *testing.T) {
	service, db := setupTestService(t)
	createTestDevice(t, db, 1, "Test Device", "SHSW-1")
	client := new(mockShellyClient)
	client.On("GetInfo", mock.Anything).Return(&shelly.DeviceInfo{Type: "SHSW-1", Generation: 1, Model: "SHSW-1"}, nil)
	client.On("GetConfig", mock.Anything).Return(&shelly.DeviceConfig{Raw: json.RawMessage(`{"name":"new"}`)}, nil)
	require.NoError(t, db.Create(&DeviceConfig{DeviceID: 1, Config: json.RawMessage(`{}`)}).Error)
	require.NoError(t, db.Exec("UPDATE device_configs SET config = 'oops'").Error)

	_, err := service.ImportFromDevice(1, client)
	require.NoError(t, err)

	var stored DeviceConfig
	require.NoError(t, db.First(&stored, "device_id = ?", 1).Error)
	assert.Contains(t, string(stored.Config), `"name":"new"`)
	var history []ConfigHistory
	require.NoError(t, db.Find(&history).Error)
	require.Len(t, history, 1)
	assert.Empty(t, history[0].OldConfig)
	assert.Empty(t, history[0].Changes)
	assert.Contains(t, string(history[0].NewConfig), `"name":"new"`)
}
