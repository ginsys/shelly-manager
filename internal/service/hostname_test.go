package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/discovery"
	"github.com/ginsys/shelly-manager/internal/shelly/gen1"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// ginsys/shelly-manager#1127: a reading stores the host name of a device, and the first one becomes
// the name of a device that still has the name a search gave it.

const (
	hostMAC    = "68C63A123456"
	searchName = "shellyplug-s-68C63A123456"
)

// hostSettings is what a made-up first-generation device answers at /settings.
func hostSettings(hostname string) string {
	return fmt.Sprintf(`{"device":{"type":"SHPLG-S","mac":%q,"hostname":%q}}`, hostMAC, hostname)
}

type hostFixture struct {
	db      *database.Manager
	service *ShellyService
}

// found stores a device as a search does and points its record at a made-up device with settings.
func (f hostFixture) found(t *testing.T, settings string) uint {
	t.Helper()
	require.NoError(t, f.db.GetDB().Where("1 = 1").Delete(&configuration.DeviceConfig{}).Error)
	require.NoError(t, f.db.GetDB().Where("1 = 1").Delete(&database.Device{}).Error)
	f.service.probe = func(context.Context, string, time.Duration) (*discovery.ShellyDevice, error) {
		return &discovery.ShellyDevice{ID: searchName, MAC: hostMAC, Model: "SHPLG-S", Generation: 1,
			IP: "192.0.2.20", Version: newVersion, Discovered: time.Now()}, nil
	}
	found, err := f.service.DiscoverHost("192.0.2.20", "")
	require.NoError(t, err)
	require.NotNil(t, found)
	f.points(t, found.ID, settings)
	return found.ID
}

func (f hostFixture) points(t *testing.T, id uint, settings string) {
	t.Helper()
	address := madeUpDevice{gen: 1, version: newVersion, settings: settings}.serve(t)
	require.NoError(t, f.db.GetDB().Exec("UPDATE devices SET ip = ? WHERE id = ?", address, id).Error)
}

func (f hostFixture) read(t *testing.T, id uint) {
	t.Helper()
	_, err := f.service.ImportDeviceConfig(id)
	require.NoError(t, err)
}

// shown is the device as the API shows it.
func (f hostFixture) shown(t *testing.T, id uint) map[string]any {
	t.Helper()
	device, err := f.db.GetDevice(id)
	require.NoError(t, err)
	text, err := json.Marshal(device)
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(text, &fields))
	return fields
}

func (f hostFixture) firstHostname(t *testing.T, id uint) (name string) {
	t.Helper()
	require.NoError(t, f.db.GetDB().Raw("SELECT first_hostname FROM devices WHERE id = ?", id).Scan(&name).Error)
	return name
}

// personSaves is the device PUT of a name alone.
func (f hostFixture) personSaves(t *testing.T, id uint, name string) {
	t.Helper()
	basis, err := f.db.GetDevice(id)
	require.NoError(t, err)
	incoming := *basis
	incoming.Name = name
	require.NoError(t, f.service.UpdateDeviceKeepingLogin(basis, &incoming,
		"ip", "mac", "type", "firmware", "status", "last_seen", "settings", "created_at"))
}

func checkHostname(t *testing.T, db *database.Manager) {
	t.Helper()
	f := hostFixture{db: db, service: NewService(db, createTestConfig())}

	t.Run("the first host name becomes the name once", func(t *testing.T) {
		id := f.found(t, hostSettings("kettle-plug"))
		assert.Equal(t, searchName, f.shown(t, id)["name"])

		f.read(t, id)
		assert.Equal(t, "kettle-plug", f.shown(t, id)["name"])
		assert.Equal(t, "kettle-plug", f.shown(t, id)["hostname"])

		f.points(t, id, hostSettings("other-plug"))
		f.read(t, id)
		assert.Equal(t, "kettle-plug", f.shown(t, id)["name"])
		assert.Equal(t, "other-plug", f.shown(t, id)["hostname"])
		assert.Equal(t, "kettle-plug", f.firstHostname(t, id))
	})

	t.Run("a name that a person saved first stays", func(t *testing.T) {
		id := f.found(t, hostSettings("kettle-plug"))
		f.personSaves(t, id, "Kettle")

		f.read(t, id)

		assert.Equal(t, "kettle-plug", f.shown(t, id)["hostname"])
		assert.Equal(t, "Kettle", f.shown(t, id)["name"])
	})

	t.Run("the name of the search stays where a person saved it", func(t *testing.T) {
		id := f.found(t, hostSettings("kettle-plug"))
		f.personSaves(t, id, searchName)

		f.read(t, id)

		assert.Equal(t, "kettle-plug", f.shown(t, id)["hostname"])
		assert.Equal(t, searchName, f.shown(t, id)["name"])
	})

	// A server of before the step empties nothing: it writes the name and the version.
	olderSaves := func(t *testing.T, id uint, name string) {
		require.NoError(t, db.GetDB().Exec("UPDATE devices SET name = ?, updated_at = ? WHERE id = ?",
			name, time.Now().Add(time.Second), id).Error)
	}

	t.Run("a name that an older server saved stays", func(t *testing.T) {
		id := f.found(t, hostSettings("kettle-plug"))
		olderSaves(t, id, "Kettle")

		f.read(t, id)

		assert.Equal(t, "kettle-plug", f.shown(t, id)["hostname"])
		assert.Equal(t, "Kettle", f.shown(t, id)["name"])
	})

	// A database that compares names without their case must not take them for one.
	t.Run("a name that differs from the search's in case alone stays", func(t *testing.T) {
		id := f.found(t, hostSettings("kettle-plug"))
		olderSaves(t, id, strings.ToUpper(searchName))

		f.read(t, id)

		assert.Equal(t, strings.ToUpper(searchName), f.shown(t, id)["name"])
	})

	// between runs write after the record was read for the host name and before it is written.
	between := func(t *testing.T, id uint, write func()) {
		t.Helper()
		fired := false
		require.NoError(t, db.GetDB().Callback().Query().After("gorm:query").Register("test:between", func(tx *gorm.DB) {
			if fired || tx.Statement.Table != "devices" || !slices.Contains(tx.Statement.Selects, "first_hostname") {
				return
			}
			fired = true
			write()
		}))
		defer func() { _ = db.GetDB().Callback().Query().Remove("test:between") }()
		f.read(t, id)
		require.True(t, fired, "no reading of the record before the host name was stored")
	}
	exec := func(t *testing.T, statement string, args ...any) {
		require.NoError(t, db.GetDB().Exec(statement, args...).Error)
	}

	t.Run("a name saved while the host name is stored stays", func(t *testing.T) {
		id := f.found(t, hostSettings("kettle-plug"))

		between(t, id, func() { olderSaves(t, id, "Kettle") })

		assert.Equal(t, "kettle-plug", f.shown(t, id)["hostname"])
		assert.Equal(t, "Kettle", f.shown(t, id)["name"])
	})

	t.Run("so does one saved in the same version", func(t *testing.T) {
		id := f.found(t, hostSettings("kettle-plug"))

		between(t, id, func() { exec(t, "UPDATE devices SET name = 'Kettle' WHERE id = ?", id) })

		assert.Equal(t, "Kettle", f.shown(t, id)["name"])
	})

	t.Run("the version moves past one that another writer stored meanwhile", func(t *testing.T) {
		id := f.found(t, hostSettings("kettle-plug"))
		later := time.Now().Add(time.Hour).Truncate(time.Second)

		between(t, id, func() { exec(t, "UPDATE devices SET updated_at = ? WHERE id = ?", later, id) })

		device, err := db.GetDevice(id)
		require.NoError(t, err)
		assert.Equal(t, "kettle-plug", device.Name)
		assert.True(t, device.UpdatedAt.After(later), "the version went back to %v", device.UpdatedAt)
	})

	t.Run("a first host name stored meanwhile stays the first", func(t *testing.T) {
		id := f.found(t, hostSettings("kettle-plug"))
		f.personSaves(t, id, "Kettle")

		between(t, id, func() { exec(t, "UPDATE devices SET first_hostname = 'earlier' WHERE id = ?", id) })

		assert.Equal(t, "earlier", f.firstHostname(t, id))
		assert.Equal(t, "kettle-plug", f.shown(t, id)["hostname"])
	})

	t.Run("a description saved first does not keep the search's name", func(t *testing.T) {
		id := f.found(t, hostSettings("kettle-plug"))
		basis, err := db.GetDevice(id)
		require.NoError(t, err)
		incoming := *basis
		incoming.Description = "by the sink"
		require.NoError(t, f.service.UpdateDeviceKeepingLogin(basis, &incoming,
			"ip", "mac", "type", "name", "firmware", "status", "last_seen", "settings", "created_at"))

		f.read(t, id)

		assert.Equal(t, "kettle-plug", f.shown(t, id)["name"])
	})

	t.Run("a name typed with the search for one address stays", func(t *testing.T) {
		f.found(t, hostSettings("kettle-plug"))
		require.NoError(t, db.GetDB().Where("1 = 1").Delete(&database.Device{}).Error)
		found, err := f.service.DiscoverHost("192.0.2.20", "Kettle")
		require.NoError(t, err)
		f.points(t, found.ID, hostSettings("kettle-plug"))

		f.read(t, found.ID)

		assert.Equal(t, "Kettle", f.shown(t, found.ID)["name"])
	})

	t.Run("a discovery id too long for its column does not stop the save", func(t *testing.T) {
		f.found(t, hostSettings("kettle-plug"))
		require.NoError(t, db.GetDB().Where("1 = 1").Delete(&database.Device{}).Error)
		long := strings.Repeat("a", 300)
		f.service.probe = func(context.Context, string, time.Duration) (*discovery.ShellyDevice, error) {
			return &discovery.ShellyDevice{ID: long, MAC: hostMAC, Model: "SHPLG-S", Generation: 1,
				IP: "192.0.2.20", Version: newVersion, Discovered: time.Now()}, nil
		}

		found, err := f.service.DiscoverHost("192.0.2.20", "")
		require.NoError(t, err)
		require.NotNil(t, found)
		f.points(t, found.ID, hostSettings("kettle-plug"))
		f.read(t, found.ID)

		assert.Equal(t, long, f.shown(t, found.ID)["name"])
	})

	// added is a record that no search made, as a person or a server of before the step left it.
	added := func(t *testing.T, name string) uint {
		t.Helper()
		f.found(t, hostSettings("kettle-plug"))
		require.NoError(t, db.GetDB().Where("1 = 1").Delete(&database.Device{}).Error)
		// With a time: MySQL refuses the zero one.
		device := &database.Device{IP: "192.0.2.21", MAC: hostMAC, Type: "switch", Name: name, LastSeen: lastSeen,
			Settings: `{"gen":1,"auth_enabled":false}`}
		require.NoError(t, db.AddDevice(device))
		f.points(t, device.ID, hostSettings("kettle-plug"))
		return device.ID
	}

	t.Run("a device that no search named keeps its name", func(t *testing.T) {
		id := added(t, "Kettle")

		f.read(t, id)

		assert.Equal(t, "kettle-plug", f.shown(t, id)["hostname"])
		assert.Equal(t, "Kettle", f.shown(t, id)["name"])
	})

	// Nobody typed an empty name, so the first host name takes its place.
	t.Run("an empty name gets the first host name", func(t *testing.T) {
		id := added(t, "")

		f.read(t, id)

		assert.Equal(t, "kettle-plug", f.shown(t, id)["name"])
	})

	// A server of before the step, or an archive, can empty the name and leave the mark of the search.
	t.Run("so does a name emptied on a record of a search", func(t *testing.T) {
		id := f.found(t, hostSettings("kettle-plug"))
		olderSaves(t, id, "")

		f.read(t, id)

		assert.Equal(t, "kettle-plug", f.shown(t, id)["name"])
		assert.Equal(t, "kettle-plug", f.firstHostname(t, id))
	})

	t.Run("so does a name that an old table holds as NULL", func(t *testing.T) {
		id := added(t, "")
		exec(t, "UPDATE devices SET name = NULL WHERE id = ?", id)

		f.read(t, id)

		assert.Equal(t, "kettle-plug", f.shown(t, id)["name"])
	})

	t.Run("a first host name that is the name already leaves the version", func(t *testing.T) {
		id := f.found(t, hostSettings(searchName))
		before := f.shown(t, id)["updated_at"]

		f.read(t, id)

		assert.Equal(t, searchName, f.shown(t, id)["hostname"])
		assert.Equal(t, searchName, f.firstHostname(t, id))
		assert.Equal(t, before, f.shown(t, id)["updated_at"], "a save of the version read before would be refused")

		f.points(t, id, hostSettings("other-plug"))
		f.read(t, id)
		assert.Equal(t, searchName, f.shown(t, id)["name"])
	})

	t.Run("a reading without a host name it can keep changes nothing", func(t *testing.T) {
		for _, settings := range []string{
			`{"device":{"type":"SHPLG-S"}}`, hostSettings(""), hostSettings(strings.Repeat("a", 256)),
			`{"device":{"hostname":"nul\u0000name"}}`,
		} {
			id := f.found(t, settings)
			before := f.shown(t, id)

			f.read(t, id)

			assert.Equal(t, before, f.shown(t, id), settings)
		}
	})

	t.Run("another service of the same database stores it too", func(t *testing.T) {
		id := f.found(t, hostSettings("kettle-plug"))
		device, err := db.GetDevice(id)
		require.NoError(t, err)

		// The scheduled check reads through a service of its own.
		_, err = configuration.NewService(db.GetDB(), f.service.logger).ImportFromDevice(id, gen1.NewClient(device.IP))
		require.NoError(t, err)

		assert.Equal(t, "kettle-plug", f.shown(t, id)["name"])
	})

	t.Run("a name that the import of a devices file wrote stays", func(t *testing.T) {
		id := f.found(t, hostSettings("kettle-plug"))
		device, err := db.GetDevice(id)
		require.NoError(t, err)
		file := fmt.Sprintf("format: shelly-manager-devices\nversion: 1\ndevices:\n"+
			"  - mac: '%s'\n    name: Kettle\n    address: 192.0.2.22\n    type: '%s'\n    generation: 1\n", device.MAC, device.Type)
		_, err = sync.NewSyncEngine(db, f.service.logger).ImportDevicesFile(context.Background(), []byte(file),
			sync.DevicesImportChoice{ReplaceDevices: []string{device.MAC}}, false)
		require.NoError(t, err)
		f.points(t, id, hostSettings("kettle-plug"))

		f.read(t, id)

		assert.Equal(t, "kettle-plug", f.shown(t, id)["hostname"])
		assert.Equal(t, "Kettle", f.shown(t, id)["name"])
	})
}

func TestDeviceWrite_HostnameSQLite(t *testing.T) {
	checkHostname(t, createTestDB(t))
}

func TestDeviceWriteProviders_Hostname(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			db, err := database.NewManagerWithLogger(sharedServerConfig(t, name), createTestLogger(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			checkHostname(t, db)
		})
	}
}
