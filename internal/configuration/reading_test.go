package configuration

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/shelly"
)

// readClient is a device that answers the two calls of a read.
type readClient struct {
	shelly.Client
	generation int
	raw        string
}

func (c readClient) GetInfo(context.Context) (*shelly.DeviceInfo, error) {
	return &shelly.DeviceInfo{ID: "shelly-test", Generation: c.generation, Model: "SHSW-25", MAC: "AABBCCDDEEFF"}, nil
}

func (c readClient) GetConfig(context.Context) (*shelly.DeviceConfig, error) {
	return &shelly.DeviceConfig{Raw: json.RawMessage(c.raw)}, nil
}

func readDevice(t *testing.T, service *Service, generation int, raw string) *DeviceConfig {
	t.Helper()
	config, err := service.ImportFromDevice(1, readClient{generation: generation, raw: raw})
	require.NoError(t, err)
	return config
}

func readingHistory(t *testing.T, db *gorm.DB) []ConfigHistory {
	t.Helper()
	var rows []ConfigHistory
	require.NoError(t, db.Where("device_id = ?", 1).Order("id").Find(&rows).Error)
	return rows
}

const (
	gen1Reading = `{"name":"Porch","time":"10:00","unixtime":1000,"serial":1,"cfg_changed_cnt":1,"has_update":false,
		"actions_stats":{"skipped":0},"cloud":{"enabled":true,"connected":true},
		"relays":[{"name":"Pump","ison":false,"has_timer":false,"power":0}],
		"lights":[{"ison":false,"has_timer":false}],"rollers":[{"state":"stop","power":0,"is_valid":true,"maxtime":20}]}`
	gen1Moved = `{"name":"Porch","time":"11:11","unixtime":2000,"serial":9,"cfg_changed_cnt":4,"has_update":true,
		"actions_stats":{"skipped":3},"cloud":{"enabled":true,"connected":false},
		"relays":[{"name":"Pump","ison":true,"has_timer":true,"power":12.3}],
		"lights":[{"ison":true,"has_timer":true}],"rollers":[{"state":"open","power":12.5,"is_valid":false,"maxtime":20}]}`
	gen2Reading = `{"sys":{"device":{"name":"Porch"},"cfg_rev":3}}`
	gen2Moved   = `{"sys":{"device":{"name":"Porch"},"cfg_rev":8}}`
)

func TestImportFromDevice_UnchangedReadingAddsNoHistory(t *testing.T) {
	for name, tt := range map[string]struct {
		generation    int
		first, second string
	}{
		"gen1": {1, gen1Reading, gen1Moved},
		"gen2": {2, gen2Reading, gen2Moved},
	} {
		t.Run(name, func(t *testing.T) {
			service, db := setupTestService(t)
			createTestDevice(t, db, 1, "Porch", "SHSW-25")

			first := readDevice(t, service, tt.generation, tt.first)
			second := readDevice(t, service, tt.generation, tt.second)

			assert.Len(t, readingHistory(t, db), 1, "only the first read is a change")
			assert.True(t, second.LastSynced.After(*first.LastSynced), "the date is renewed")
			var stored, want map[string]any
			require.NoError(t, json.Unmarshal(second.Config, &stored))
			require.NoError(t, json.Unmarshal([]byte(tt.second), &want))
			for key, value := range want {
				assert.Equal(t, value, stored[key], "the newest reading is stored: %s", key)
			}
		})
	}
}

func TestImportFromDevice_ChangedSettingIsNamedWithoutClockOrCounter(t *testing.T) {
	for name, tt := range map[string]struct {
		generation    int
		first, second string
		path          string
	}{
		"gen1": {1, gen1Reading, strings.Replace(gen1Moved, `"name":"Porch"`, `"name":"Gate"`, 1), "name"},
		"gen2": {2, gen2Reading, `{"sys":{"device":{"name":"Gate"},"cfg_rev":8}}`, "sys.device.name"},
	} {
		t.Run(name, func(t *testing.T) {
			service, db := setupTestService(t)
			createTestDevice(t, db, 1, "Porch", "SHSW-25")

			readDevice(t, service, tt.generation, tt.first)
			readDevice(t, service, tt.generation, tt.second)

			rows := readingHistory(t, db)
			require.Len(t, rows, 2)
			var changes []ConfigDifference
			require.NoError(t, json.Unmarshal(rows[1].Changes, &changes))
			require.Len(t, changes, 1)
			assert.Equal(t, tt.path, changes[0].Path)
		})
	}
}

// The read time tells two readings of an unchanged device apart, so a history row of one of them is
// not taken for the other.
func TestImportFromDevice_TwoReadingsAtOnceDiffer(t *testing.T) {
	service, db := setupTestService(t)
	createTestDevice(t, db, 1, "Porch", "SHSW-25")

	first := string(readDevice(t, service, 1, gen1Reading).Config)
	second := string(readDevice(t, service, 1, gen1Reading).Config)

	assert.NotEqual(t, first, second)
}

func TestGetConfigHistory_RowsOfOneTimeComeNewestFirst(t *testing.T) {
	service, db := setupTestService(t)
	createTestDevice(t, db, 1, "Porch", "SHSW-25")
	at := time.Now()
	for _, action := range []string{"first", "second"} {
		require.NoError(t, db.Create(&ConfigHistory{DeviceID: 1, ConfigID: 1, Action: action, CreatedAt: at}).Error)
	}

	rows, err := service.GetConfigHistory(1, 1)

	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "second", rows[0].Action)
}

// A row that an edit or a restore wrote is no reading, so the first read after it names no change.
func TestImportFromDevice_FirstReadAfterPendingNamesNoChange(t *testing.T) {
	service, db := setupTestService(t)
	createTestDevice(t, db, 1, "Porch", "SHSW-25")
	require.NoError(t, db.Create(&DeviceConfig{
		DeviceID: 1, Config: json.RawMessage(`{"name":"Wanted"}`), SyncStatus: "pending",
	}).Error)

	config := readDevice(t, service, 1, gen1Reading)

	assert.Equal(t, "synced", config.SyncStatus)
	rows := readingHistory(t, db)
	require.Len(t, rows, 1)
	assert.Empty(t, rows[0].Changes)
	assert.JSONEq(t, `{"name":"Wanted"}`, string(rows[0].OldConfig), "the replaced value stays in the history")
}

func TestUpdateDeviceConfigFromJSON_IsPending(t *testing.T) {
	t.Run("over a reading", func(t *testing.T) {
		service, db := setupTestService(t)
		createTestDevice(t, db, 1, "Porch", "SHSW-25")
		readDevice(t, service, 1, gen1Reading)

		require.NoError(t, service.UpdateDeviceConfigFromJSON(1, json.RawMessage(`{"mqtt":{"enable":true}}`)))

		config, err := service.GetDeviceConfig(1)
		require.NoError(t, err)
		assert.Equal(t, "pending", config.SyncStatus)
	})
	t.Run("a new row", func(t *testing.T) {
		service, db := setupTestService(t)
		createTestDevice(t, db, 1, "Porch", "SHSW-25")

		require.NoError(t, service.UpdateDeviceConfigFromJSON(1, json.RawMessage(`{"mqtt":{"enable":true}}`)))

		config, err := service.GetDeviceConfig(1)
		require.NoError(t, err)
		assert.Equal(t, "pending", config.SyncStatus)
	})
}
