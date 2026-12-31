package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// A backup copies the database. It reads no stored value, so one that the server cannot parse does
// not stop it, and it counts the devices that the filters name.
func TestBackupCountsDevicesAndReadsNoStoredValue(t *testing.T) {
	checkBackupCounts(t, sqliteExportConfig(t))
}

func TestBackupCountProviders(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			checkBackupCounts(t, serverExportConfig(t, name))
		})
	}
}

// A row made by hand that names no device does not stop the count of the configured devices.
func TestBackupCountsDevicesBesideAStrayConfigurationRow(t *testing.T) {
	server, manager := newBackupServer(t, sqliteExportConfig(t), false)
	require.NoError(t, manager.GetDB().AutoMigrate(&configuration.DeviceConfig{}))
	addKitchen(t, manager)
	devices, err := manager.GetDevices()
	require.NoError(t, err)
	require.NoError(t, manager.GetDB().Create(&configuration.DeviceConfig{DeviceID: devices[0].ID, Config: json.RawMessage(`{}`)}).Error)
	// The column takes no NULL, so a number that no device has is the stray row.
	require.NoError(t, manager.GetDB().Exec("INSERT INTO device_configs (device_id, config) VALUES (-1, '{}')").Error)

	rr := callAPI(t, server, http.MethodPost, "/api/v1/export/backup",
		map[string]any{"format": "sqlite", "filters": map[string]any{"has_config": true}})

	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Equal(t, 1.0, answerData(t, rr.Body.Bytes())["record_count"])
}

func checkBackupCounts(t *testing.T, cfg provider.DatabaseConfig) {
	server, manager := newBackupServer(t, cfg, false)
	require.NoError(t, manager.GetDB().AutoMigrate(&configuration.DeviceConfig{}))
	addKitchen(t, manager)
	add := func(mac, ip, kind, status, settings, desired string) *database.Device {
		device := &database.Device{IP: ip, MAC: mac, Type: kind, Name: mac, Status: status, Settings: settings, DesiredConfig: desired, LastSeen: time.Now()}
		require.NoError(t, manager.AddDevice(device))
		return device
	}
	hall := add("AA0000000002", "192.0.2.2", "SHSW-25", "offline", "not json", "")
	add("AA0000000003", "192.0.2.3", "SHPLG-S", "online", "{}", `{"name":"office"}`)
	attic := add("AA0000000004", "192.0.2.4", "SHPLG-S", "online", "{}", "")
	add("AA0000000005", "192.0.2.5", "SHPLG-S", "online", "{}", "{}")
	require.NoError(t, manager.GetDB().Create(&configuration.DeviceConfig{DeviceID: attic.ID, Config: json.RawMessage(`{}`)}).Error)
	// Empty documents with white space around them are no configuration.
	add("AA0000000006", "192.0.2.6", "SHPLG-S", "online", "{}", "\t{}\n")
	add("AA0000000007", "192.0.2.7", "SHPLG-S", "online", "{}", "\r\n null \n")

	for name, want := range map[string]struct {
		filters map[string]any
		records float64
	}{
		"all":            {filters: map[string]any{}, records: 7},
		"ids":            {filters: map[string]any{"device_ids": []uint{hall.ID}}, records: 1},
		"type":           {filters: map[string]any{"device_types": []string{"SHSW-1"}}, records: 1},
		"status":         {filters: map[string]any{"device_status": []string{"offline"}}, records: 1},
		"configured":     {filters: map[string]any{"has_config": true}, records: 2},
		"not configured": {filters: map[string]any{"has_config": false}, records: 5},
		"since":          {filters: map[string]any{"last_seen_after": time.Now().Add(time.Hour)}, records: 0},
	} {
		t.Run(name, func(t *testing.T) {
			rr := callAPI(t, server, http.MethodPost, "/api/v1/export/backup", map[string]any{
				"format":  "sqlite",
				"config":  map[string]any{"compression": true, "compression_algo": "gzip", "output_path": "kept"},
				"filters": want.filters,
			})
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			require.Equal(t, want.records, answerData(t, rr.Body.Bytes())["record_count"])
		})
	}
}
