package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ginsys/shelly-manager#1107: a reading stores the firmware version and nothing else, so it cannot
// put back an address, a status or a last seen time that changed while the device was read.
func TestUpdateDeviceFirmware_WritesTheFirmwareAlone(t *testing.T) {
	manager, cleanup := setupTestManager(t)
	defer cleanup()

	device := &Device{IP: "192.0.2.7", MAC: "A00000000007", Name: "plug", Firmware: "old", Status: "online",
		LastSeen: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	require.NoError(t, manager.AddDevice(device))
	before, err := manager.GetDevice(device.ID)
	require.NoError(t, err)

	require.NoError(t, manager.UpdateDeviceFirmware(device.ID, "old"))
	same, err := manager.GetDevice(device.ID)
	require.NoError(t, err)
	assert.Equal(t, before, same, "an equal version writes nothing")

	require.NoError(t, manager.UpdateDeviceFirmware(device.ID, "new"))
	after, err := manager.GetDevice(device.ID)
	require.NoError(t, err)
	assert.True(t, after.UpdatedAt.After(before.UpdatedAt), "the version of the record moves")
	expected := *before
	expected.Firmware, expected.UpdatedAt = "new", after.UpdatedAt
	assert.Equal(t, &expected, after)

	assert.ErrorIs(t, manager.UpdateDeviceFirmware(device.ID+1, "new"), gorm.ErrRecordNotFound)
}
