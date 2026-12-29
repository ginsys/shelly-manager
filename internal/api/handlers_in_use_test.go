package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

// addReadPlug stores a made-up Plug S and its reading; an empty status stores none.
func addReadPlug(t *testing.T, handler *Handler, n int, reading, status string) {
	t.Helper()
	device := &database.Device{
		IP: fmt.Sprintf("192.0.2.%d", n), MAC: fmt.Sprintf("AA:BB:CC:00:00:%02X", n),
		Type: "SHPLG-S", Name: fmt.Sprintf("plug-%d", n), Settings: `{"model":"SHPLG-S","gen":1}`,
	}
	require.NoError(t, handler.DB.AddDevice(device))
	if status == "" {
		return
	}
	now := time.Now()
	require.NoError(t, handler.DB.GetDB().Create(&configuration.DeviceConfig{
		DeviceID: device.ID, Config: json.RawMessage(reading), LastSynced: &now, SyncStatus: status,
	}).Error)
}

// The reading of a plug without eco mode: it reports the rest of what these tests ask about.
const oldPlugReading = `{"wifi_sta":{},"discoverable":false}`

func TestConfigSchemaOfATemplateCountsTheStoredReadings(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	addReadPlug(t, handler, 1, oldPlugReading, "synced")
	// A row that an edit wrote is no reading of the device.
	addReadPlug(t, handler, 2, oldPlugReading, "pending")
	addReadPlug(t, handler, 3, "", "")

	// Neither is a row without the time of a read.
	addReadPlug(t, handler, 4, oldPlugReading, "synced")
	require.NoError(t, handler.DB.GetDB().Model(&configuration.DeviceConfig{}).
		Where("device_id = ?", 4).Update("last_synced", nil).Error)

	code, data := getSchema(t, handler, "?scope=global")
	require.Equal(t, http.StatusOK, code)

	assert.Equal(t, map[string]interface{}{"devices": 4.0, "unknown": 0.0, "unread": 3.0}, data["x-type-check"])
	system := data["properties"].(map[string]interface{})["system"].(map[string]interface{})
	device := system["properties"].(map[string]interface{})["device"].(map[string]interface{})
	eco := device["properties"].(map[string]interface{})["eco_mode"].(map[string]interface{})
	assert.Equal(t, []interface{}{map[string]interface{}{
		"device_type": "SHPLG-S", "name": "Shelly Plug S", "devices": 1.0,
		"older_firmware": []interface{}{"plug-1"},
	}}, eco["x-not-on"])
}

func TestConfigSchemaOfATemplateReadsNoMoreForMoreDevices(t *testing.T) {
	handler, cleanup := setupTestHandler(t)
	defer cleanup()
	queries := 0
	require.NoError(t, handler.DB.GetDB().Callback().Query().Before("gorm:query").
		Register("test:count", func(*gorm.DB) { queries++ }))
	read := func() int {
		queries = 0
		code, _ := getSchema(t, handler, "?scope=global")
		require.Equal(t, http.StatusOK, code)
		return queries
	}

	addReadPlug(t, handler, 1, oldPlugReading, "synced")
	one := read()
	for n := 2; n <= 20; n++ {
		addReadPlug(t, handler, n, oldPlugReading, "synced")
	}

	assert.Equal(t, one, read())
	assert.Equal(t, 2, one, "the devices and their readings")
}

func TestGetTemplateFit_NotesOlderFirmwareFromTheStoredReading(t *testing.T) {
	handler, cleanup := setupTemplateScopeHandler(t)
	defer cleanup()
	require.NoError(t, handler.ConfigService.ConfigurationSvc.CreateTemplate(&configuration.ServiceConfigTemplate{
		Name: "eco", Scope: configuration.ScopeGlobal, Config: json.RawMessage(`{"system":{"device":{"eco_mode":true}}}`),
	}))
	addReadPlug(t, handler, 1, oldPlugReading, "synced")

	for _, query := range []string{"?template_id=1", "?device_id=1"} {
		var got struct {
			Data struct {
				Devices   []TemplateFitDevice   `json:"devices"`
				Templates []TemplateFitTemplate `json:"templates"`
			} `json:"data"`
		}
		w := getTemplateFit(handler, query)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		var notes []string
		for _, row := range got.Data.Devices {
			notes = append(notes, row.OlderFirmware...)
		}
		for _, row := range got.Data.Templates {
			notes = append(notes, row.OlderFirmware...)
		}
		assert.Equal(t, []string{"Eco mode"}, notes, query)
	}
}
