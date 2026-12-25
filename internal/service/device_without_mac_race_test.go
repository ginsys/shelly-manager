package service

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
)

// Another writer can change a device without a MAC between the lookup of a discovery and its write
// (ginsys/shelly-manager#1023). Each case here has two servers; B writes right before A does.

const foundMAC = "68C63A001023"

// beforeNextUpdate runs hook once, before the next UPDATE that db starts.
func beforeNextUpdate(t *testing.T, db *database.Manager, hook func()) {
	t.Helper()
	done := false
	require.NoError(t, db.GetDB().Callback().Update().Before("gorm:begin_transaction").Register("test:race", func(*gorm.DB) {
		if !done {
			done = true
			hook()
		}
	}))
}

func checkFillInRaces(t *testing.T, open func(t *testing.T) (*database.Manager, *database.Manager)) {
	t.Helper()
	update := database.DiscoveryUpdate{
		IP: "192.0.2.40", Type: "SHSW-25", Firmware: "1.14.0", Status: "online", LastSeen: time.Now(),
	}
	// race has server A fill in a device without a MAC while server B writes it.
	race := func(t *testing.T, write func(t *testing.T, b *database.Manager, id uint)) (*database.Manager, uint, *database.Device, bool, error) {
		t.Helper()
		a, b := open(t)
		require.NoError(t, a.GetDB().Where("1 = 1").Delete(&database.Device{}).Error)
		stored := &database.Device{IP: update.IP, Name: "Typed by hand", LastSeen: time.Now(), Settings: "{}"}
		require.NoError(t, a.AddDevice(stored))
		ran := false
		beforeNextUpdate(t, a, func() {
			ran = true
			time.Sleep(5 * time.Millisecond) // MySQL keeps milliseconds
			write(t, b, stored.ID)
		})
		device, created, err := a.UpsertDeviceFromDiscovery(foundMAC, update, "shelly1-1023")
		require.True(t, ran, "B did not write between A's lookup and its write")
		return b, stored.ID, device, created, err
	}
	only := func(t *testing.T, db *database.Manager) database.Device {
		t.Helper()
		devices, err := db.GetDevices()
		require.NoError(t, err)
		require.Len(t, devices, 1)
		return devices[0]
	}

	t.Run("another search fills it first", func(t *testing.T) {
		db, id, device, created, err := race(t, func(t *testing.T, b *database.Manager, _ uint) {
			_, _, err := b.UpsertDeviceFromDiscovery(foundMAC, update, "shelly1-1023")
			assert.NoError(t, err)
		})
		require.NoError(t, err)
		assert.False(t, created)
		assert.Equal(t, id, device.ID)
		assert.Equal(t, foundMAC, only(t, db).MAC)
		assert.Equal(t, "Typed by hand", only(t, db).Name)
	})

	t.Run("another MAC is set first", func(t *testing.T) {
		db, id, _, created, err := race(t, func(t *testing.T, b *database.Manager, id uint) {
			assert.NoError(t, b.GetDB().Model(&database.Device{}).Where("id = ?", id).Update("mac", "AABBCCDDEEFF").Error)
		})
		require.ErrorIs(t, err, gorm.ErrDuplicatedKey) // the address is taken, as for any other MAC
		assert.False(t, created)
		assert.Equal(t, id, only(t, db).ID)
		assert.Equal(t, "AABBCCDDEEFF", only(t, db).MAC)
	})

	t.Run("another write lands before the fill-in", func(t *testing.T) {
		db, id, device, created, err := race(t, func(t *testing.T, b *database.Manager, id uint) {
			assert.NoError(t, b.GetDB().Model(&database.Device{}).Where("id = ?", id).Update("name", "Renamed").Error)
		})
		require.NoError(t, err)
		assert.False(t, created)
		assert.Equal(t, id, device.ID)
		assert.Equal(t, foundMAC, only(t, db).MAC)
		assert.Equal(t, "Renamed", only(t, db).Name)
	})
}

func TestDeviceWrite_FillInRacesSQLite(t *testing.T) {
	checkFillInRaces(t, func(t *testing.T) (*database.Manager, *database.Manager) {
		path := filepath.Join(t.TempDir(), "shared.db")
		open := func() *database.Manager {
			db, err := database.NewManagerFromPathWithLogger(path, createTestLogger(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			return db
		}
		return open(), open()
	})
}

func TestDeviceWriteProviders_FillInRaces(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			var config = sharedServerConfig(t, name)
			checkFillInRaces(t, func(t *testing.T) (*database.Manager, *database.Manager) {
				open := func() *database.Manager {
					db, err := database.NewManagerWithLogger(config, createTestLogger(t))
					require.NoError(t, err)
					t.Cleanup(func() { _ = db.Close() })
					return db
				}
				return open(), open()
			})
		})
	}
}
