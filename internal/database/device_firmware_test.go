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

// Another writer's change lands after the version writer has read the row and before it writes.
func TestUpdateDeviceFirmware_WithAWriteBetweenItsReadAndItsWrite(t *testing.T) {
	edited := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	for name, test := range map[string]struct {
		other    map[string]any
		expected func(device *Device, after time.Time)
	}{
		"an address, a status and a last seen time stay": {
			other: map[string]any{"ip": "192.0.2.8", "status": "offline", "last_seen": edited, "updated_at": edited},
			expected: func(d *Device, after time.Time) {
				d.IP, d.Status, d.LastSeen, d.Firmware, d.UpdatedAt = "192.0.2.8", "offline", edited, "new", after
			},
		},
		// A second read of the same device: the version of the record must not move twice.
		"the same version moves nothing again": {
			other:    map[string]any{"firmware": "new", "updated_at": edited},
			expected: func(d *Device, _ time.Time) { d.Firmware, d.UpdatedAt = "new", edited },
		},
	} {
		t.Run(name, func(t *testing.T) {
			manager, cleanup := setupTestManager(t)
			defer cleanup()
			device := &Device{IP: "192.0.2.7", MAC: "A00000000007", Name: "plug", Firmware: "old", Status: "online"}
			require.NoError(t, manager.AddDevice(device))
			before, err := manager.GetDevice(device.ID)
			require.NoError(t, err)
			written := false
			require.NoError(t, manager.GetDB().Callback().Query().After("gorm:query").Register("test:other-writer",
				func(*gorm.DB) {
					if !written {
						written = true
						assert.NoError(t, manager.GetDB().Model(&Device{}).Where("id = ?", device.ID).UpdateColumns(test.other).Error)
					}
				}))

			require.NoError(t, manager.UpdateDeviceFirmware(device.ID, "new"))

			after, err := manager.GetDevice(device.ID)
			require.NoError(t, err)
			require.True(t, written, "the other write ran")
			expected := *before
			test.expected(&expected, after.UpdatedAt)
			assert.True(t, after.LastSeen.Equal(expected.LastSeen), "last seen is %s", after.LastSeen)
			assert.True(t, after.UpdatedAt.Equal(expected.UpdatedAt), "updated_at is %s", after.UpdatedAt)
			expected.LastSeen, expected.UpdatedAt = after.LastSeen, after.UpdatedAt
			assert.Equal(t, &expected, after)
		})
	}
}
