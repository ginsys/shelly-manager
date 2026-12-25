package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/discovery"
)

// A search recognises a device that was added with its MAC address typed by hand, however it was
// typed, also when the device has another address by now (ginsys/shelly-manager#1025).
func checkSearchFindsATypedMAC(t *testing.T, db *database.Manager) {
	t.Helper()
	for typed, foundAt := range map[string]string{
		"68:C6:3A:00:10:25": "192.0.2.40",
		"68-c6-3a-00-10-25": "192.0.2.41",
		"68c63a001025":      "192.0.2.40",
		"68c6.3a00.1025":    "192.0.2.41",
	} {
		t.Run(typed, func(t *testing.T) {
			require.NoError(t, db.GetDB().Where("1 = 1").Delete(&database.Device{}).Error)
			added := &database.Device{
				IP: "192.0.2.40", MAC: typed, Type: "SHSW-25", Name: "Typed by hand",
				Firmware: "1.0.0", Status: "offline", LastSeen: time.Now(), Settings: `{"gen":1}`,
			}
			require.NoError(t, db.AddDevice(added))
			service := NewService(db, createTestConfig())
			service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
				return []discovery.ShellyDevice{{
					ID: "shelly1-1025", MAC: "68C63A001025", Model: "SHSW-25", Generation: 1, Version: "1.14.0",
					IP: foundAt, Discovered: time.Now(),
				}}, nil
			})

			report, err := service.DiscoverDevicesReport("auto")

			require.NoError(t, err)
			require.Len(t, report, 1)
			assert.False(t, report[0].Added, "the device was known")
			devices, err := db.GetDevices()
			require.NoError(t, err)
			require.Len(t, devices, 1)
			assert.Equal(t, added.ID, devices[0].ID)
			assert.Equal(t, "Typed by hand", devices[0].Name)
			assert.Equal(t, foundAt, devices[0].IP)
			assert.Equal(t, "online", devices[0].Status)
			assert.Equal(t, "1.14.0", devices[0].Firmware)
		})
	}
}

func TestDeviceWrite_SearchFindsATypedMACSQLite(t *testing.T) {
	checkSearchFindsATypedMAC(t, createTestDB(t))
}

func TestDeviceWriteProviders_SearchFindsATypedMAC(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			db, err := database.NewManagerWithLogger(sharedServerConfig(t, name), createTestLogger(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			checkSearchFindsATypedMAC(t, db)
		})
	}
}
