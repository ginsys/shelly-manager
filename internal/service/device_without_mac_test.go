package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/discovery"
)

// A search that finds a Shelly at the address of a device added without a MAC address fills that
// device in (ginsys/shelly-manager#1023): same row, same name, and the MAC is now known.
func checkSearchFillsInADeviceWithoutMAC(t *testing.T, db *database.Manager) {
	t.Helper()
	// This release stores no MAC as NULL; an older server on the same database stores "".
	for name, asOlderServer := range map[string]bool{"stored as NULL": false, "stored empty": true} {
		t.Run(name, func(t *testing.T) { checkSearchFillsIn(t, db, asOlderServer) })
	}
}

func checkSearchFillsIn(t *testing.T, db *database.Manager, asOlderServer bool) {
	t.Helper()
	require.NoError(t, db.GetDB().Where("1 = 1").Delete(&database.Device{}).Error)
	stored := &database.Device{
		IP: "192.0.2.40", Type: "SHSW-25", Name: "Typed by hand", LastSeen: time.Now(), Settings: `{"gen":1}`,
	}
	require.NoError(t, db.AddDevice(stored))
	if asOlderServer {
		require.NoError(t, db.GetDB().Exec("UPDATE devices SET mac = '' WHERE id = ?", stored.ID).Error)
	}
	_, err := db.GetDeviceByMAC("")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound, "an empty MAC names no device")
	// The configuration service reads the same row with its own model.
	seen, err := configuration.NewGormConfigRepository(db.GetDB(), nil).GetDevice(stored.ID)
	require.NoError(t, err)
	assert.Empty(t, seen.MAC)
	service := NewService(db, createTestConfig())
	service.SetDiscoverFunc(func(context.Context, []string, time.Duration) ([]discovery.ShellyDevice, error) {
		return []discovery.ShellyDevice{{
			ID: "shelly1-1023", MAC: "68C63A001023", Model: "SHSW-25", Generation: 1, Version: "1.14.0",
			IP: stored.IP, Discovered: time.Now(),
		}}, nil
	})

	report, err := service.DiscoverDevicesReport("auto")

	require.NoError(t, err)
	require.Len(t, report, 1)
	assert.False(t, report[0].Added, "the device was known")
	devices, err := db.GetDevices()
	require.NoError(t, err)
	require.Len(t, devices, 1)
	assert.Equal(t, stored.ID, devices[0].ID)
	assert.Equal(t, "Typed by hand", devices[0].Name)
	assert.Equal(t, "68C63A001023", devices[0].MAC)
}

func TestDeviceWrite_SearchFillsInADeviceWithoutMACSQLite(t *testing.T) {
	checkSearchFillsInADeviceWithoutMAC(t, createTestDB(t))
}

func TestDeviceWriteProviders_SearchFillsInADeviceWithoutMAC(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			db, err := database.NewManagerWithLogger(sharedServerConfig(t, name), createTestLogger(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			checkSearchFillsInADeviceWithoutMAC(t, db)
		})
	}
}
