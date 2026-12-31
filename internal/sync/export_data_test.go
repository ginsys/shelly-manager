package sync

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

// The export takes the model from the settings and else from the type, and the desired
// configuration of a device over its older device_configs row.
func TestLoadExportData_ModelAndDesiredConfiguration(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	plug := addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000001", IP: "192.0.2.21", Type: "SHPLG-S",
		Settings: `{"model":"Shelly Plus Plug S"}`, DesiredConfig: `{"mqtt":{"enable":true}}`,
	})
	addFileDevice(t, manager, database.Device{MAC: "AABBCC000002", IP: "192.0.2.22", Type: "SHSW-1", Settings: `{"model":""}`})
	require.NoError(t, manager.GetDB().Create(&configuration.DeviceConfig{
		DeviceID: plug, Config: json.RawMessage(`{"mqtt":{"enable":false}}`), SyncStatus: "drift",
	}).Error)

	data, err := engine.loadExportData(context.Background(), ExportFilters{})

	require.NoError(t, err)
	require.Len(t, data.Devices, 2)
	assert.Equal(t, "Shelly Plus Plug S", data.Devices[0].Model)
	assert.Equal(t, "SHSW-1", data.Devices[1].Model)
	require.Len(t, data.Configurations, 1)
	assert.Equal(t, map[string]any{"enable": true}, data.Configurations[0].Config["mqtt"])
}
