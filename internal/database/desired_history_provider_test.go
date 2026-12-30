package database

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/provider"
)

// The desired-configuration write and its history row on each server. MySQL without clientFoundRows
// reports changed rows only, so a write that changes no column reports none: it must read as done, not as
// a lost race. The same cases run with the option, and on PostgreSQL. Each subtest skips when its server
// is not configured; the Database Provider Migration job of the CI supplies both.
func TestDesiredHistoryProviders(t *testing.T) {
	fixtures := []struct {
		name  string
		setup func(t *testing.T) providerFixture
		found bool
	}{
		{name: "postgresql", setup: setupPostgreSQLFixture},
		{name: "mysql", setup: setupMySQLFixture},
		{name: "mysql with clientFoundRows", setup: setupMySQLFixture, found: true},
	}
	for _, spec := range fixtures {
		t.Run(spec.name, func(t *testing.T) {
			fixture := spec.setup(t)
			if spec.found {
				fixture.config.DSN += "&clientFoundRows=true"
			}
			manager := startProviderManager(t, fixture)
			checkDesiredHistory(t, manager)
			checkDesiredRollback(t, manager)
			checkDesiredCompare(t, manager)
		})
	}
}

// checkDesiredCompare is how the three writes compare on each server, after a locked read
// (ginsys/shelly-manager#1220): byte for byte, so a change of letter case is a change on MySQL too, and
// NULL as the empty text. The row stays locked from the read until the write.
func checkDesiredCompare(t *testing.T, manager *Manager) {
	t.Helper()
	db := manager.GetDB()
	repo := configuration.NewGormConfigRepository(db, nil)
	device := &Device{MAC: "compare:provider", IP: "192.0.2.79", Type: "switch", Name: "compare", Settings: "{}",
		LastSeen: time.Now().UTC()}
	require.NoError(t, manager.AddDevice(device))
	const office = `{"name":"office"}`
	stored := func(columns map[string]any) {
		require.NoError(t, db.Model(&Device{}).Where("id = ?", device.ID).Updates(columns).Error)
	}
	reset := func() {
		stored(map[string]any{"template_ids": "[]", "overrides": office, "desired_config": office, "config_applied": false})
	}
	row := func() (got Device) {
		require.NoError(t, db.First(&got, device.ID).Error)
		return got
	}
	read := configuration.DesiredRead{TemplateIDs: "[]", Overrides: office, Desired: office}
	next := configuration.DesiredWrite{TemplateIDs: "[]", Overrides: `{"b":1}`, Desired: `{"b":1}`}
	writes := map[string]func(read configuration.DesiredRead) error{
		"recompute": func(read configuration.DesiredRead) error {
			return repo.SetDeviceDesiredConfigPending(device.ID, read, json.RawMessage(next.Desired))
		},
		"rollback": func(read configuration.DesiredRead) error {
			return repo.RollbackDeviceDesired(device.ID, read, next, 1)
		},
		"apply": func(read configuration.DesiredRead) error {
			set, err := repo.SetDeviceConfigAppliedIfDesired(device.ID, read.Desired)
			if err == nil && !set {
				return configuration.ErrDesiredChanged
			}
			return err
		},
	}

	t.Run("a text that differs only in letter case is a change", func(t *testing.T) {
		reset()
		other := read
		other.Desired = `{"name":"Office"}`
		for name, write := range writes {
			assert.ErrorIs(t, write(other), configuration.ErrDesiredChanged, name)
		}
		assert.Equal(t, office, row().DesiredConfig)
		assert.False(t, row().ConfigApplied)
	})

	t.Run("NULL equals the empty text", func(t *testing.T) {
		for name, write := range writes {
			stored(map[string]any{"template_ids": nil, "overrides": nil, "desired_config": nil, "config_applied": false})
			assert.NoError(t, write(configuration.DesiredRead{}), name)
		}
	})

	t.Run("an apply of an applied row is done, and of a deleted device is not", func(t *testing.T) {
		reset()
		for range 2 {
			set, err := repo.SetDeviceConfigAppliedIfDesired(device.ID, office)
			require.NoError(t, err)
			assert.True(t, set)
		}
		set, err := repo.SetDeviceConfigAppliedIfDesired(device.ID+1000, office)
		require.NoError(t, err)
		assert.False(t, set)
	})

	// The second writer waits only a short time, so the server must answer that the row is locked.
	t.Run("a second writer cannot write while the row is locked", func(t *testing.T) {
		wait := "SET LOCAL lock_timeout = '500ms'"
		if db.Name() == "mysql" {
			wait = "SET SESSION innodb_lock_wait_timeout = 1"
		}
		for name, write := range writes {
			reset()
			started := false
			var second error
			require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:second_writer", func(tx *gorm.DB) {
				if started || tx.Statement.Table != "devices" {
					return
				}
				started = true
				second = db.Transaction(func(other *gorm.DB) error {
					if err := other.Exec(wait).Error; err != nil {
						return err
					}
					return other.Model(&Device{}).Where("id = ?", device.ID).Update("overrides", `{"x":2}`).Error
				})
			}))
			assert.NoError(t, write(read), name)
			require.NoError(t, db.Callback().Query().Remove("test:second_writer"))
			require.True(t, started, name)
			assert.True(t, provider.IsLockTimeout(second), "%s: the second writer was not refused by a lock: %v", name, second)
		}
	})

	// An import compares inside its own transaction, which on MySQL has a snapshot from its first read.
	t.Run("inside an outer transaction the compare sees a later commit", func(t *testing.T) {
		reset()
		err := db.Transaction(func(tx *gorm.DB) error {
			var before Device
			require.NoError(t, tx.First(&before, device.ID).Error)
			stored(map[string]any{"overrides": `{"x":3}`})
			return configuration.NewGormConfigRepositoryOn(tx, nil).
				SetDeviceDesiredConfigPending(device.ID, read, json.RawMessage(next.Desired))
		})
		assert.ErrorIs(t, err, configuration.ErrDesiredChanged)
		assert.Equal(t, office, row().DesiredConfig)
	})
}

func checkDesiredHistory(t *testing.T, manager *Manager) {
	t.Helper()
	db := manager.GetDB()
	repo := configuration.NewGormConfigRepository(db, nil)
	device := &Device{MAC: "history:provider", IP: "192.0.2.77", Type: "switch", Name: "provider", Settings: "{}",
		LastSeen: time.Now().UTC(), TemplateIDs: "[]", Overrides: "{}", DesiredConfig: `{"a":1}`}
	require.NoError(t, manager.AddDevice(device))
	require.NoError(t, db.Model(&Device{}).Where("id = ?", device.ID).Update("config_applied", false).Error)
	read := configuration.DesiredRead{TemplateIDs: "[]", Overrides: "{}", Desired: `{"a":1}`}
	rows := func() (n int64) {
		require.NoError(t, db.Model(&configuration.DesiredConfigHistory{}).Where("device_id = ?", device.ID).Count(&n).Error)
		return n
	}

	t.Run("an unchanged pending row is done, not a miss", func(t *testing.T) {
		require.NoError(t, repo.SetDeviceDesiredConfigPending(device.ID, read, json.RawMessage(`{"a":1}`)))
		assert.Zero(t, rows())
	})

	t.Run("an unchanged applied row is done and stays applied", func(t *testing.T) {
		applied := func(value bool) {
			require.NoError(t, db.Model(&Device{}).Where("id = ?", device.ID).Update("config_applied", value).Error)
		}
		applied(true)
		defer applied(false)
		require.NoError(t, repo.SetDeviceDesiredConfigPending(device.ID, read, json.RawMessage(`{"a":1}`)))
		var got Device
		require.NoError(t, db.First(&got, device.ID).Error)
		assert.True(t, got.ConfigApplied)
		assert.Zero(t, rows())
	})

	t.Run("a stale read is a miss and writes nothing", func(t *testing.T) {
		stale := read
		stale.Overrides = `{"x":1}`
		assert.ErrorIs(t, repo.SetDeviceDesiredConfigPending(device.ID, stale, json.RawMessage(`{"a":2}`)), configuration.ErrDesiredChanged)
		assert.Zero(t, rows())
	})

	t.Run("a real change writes the row", func(t *testing.T) {
		require.NoError(t, repo.SetDeviceDesiredConfigPending(device.ID, read, json.RawMessage(`{"a":2}`)))
		assert.EqualValues(t, 1, rows())
	})

	t.Run("a deleted device is done and leaves no row", func(t *testing.T) {
		require.NoError(t, manager.DeleteDevice(device.ID))
		require.NoError(t, repo.SetDeviceDesiredConfigPending(device.ID, read, json.RawMessage(`{"a":3}`)))
		assert.Zero(t, rows())
	})

	t.Run("a long masked text round-trips", func(t *testing.T) {
		big := `{"name":"` + strings.Repeat("x", 70000) + `"}`
		require.NoError(t, configuration.RecordDesiredChange(db, 4242, "recompute", `{"a":1}`, big))
		var row configuration.DesiredConfigHistory
		require.NoError(t, db.Where("device_id = ?", 4242).Take(&row).Error)
		require.NotNil(t, row.NewDesired)
		assert.Equal(t, len(big), len(*row.NewDesired))
	})
}

// checkDesiredRollback is the rollback write on each server. A rollback changes the template ids and the
// overrides as well as the desired text, so its recount must read the values it WRITES: a write that an
// identical rollback already committed matches no row and is done, with no second row. A write equal to what
// was read writes nothing.
func checkDesiredRollback(t *testing.T, manager *Manager) {
	t.Helper()
	db := manager.GetDB()
	repo := configuration.NewGormConfigRepository(db, nil)
	device := &Device{MAC: "rollback:provider", IP: "192.0.2.78", Type: "switch", Name: "rollback", Settings: "{}",
		LastSeen: time.Now().UTC(), TemplateIDs: "[7]", Overrides: `{"wifi":{"ssid":"x"}}`, DesiredConfig: `{"wifi":{"ssid":"x"}}`}
	require.NoError(t, manager.AddDevice(device))
	rows := func() (n int64) {
		require.NoError(t, db.Model(&configuration.DesiredConfigHistory{}).Where("device_id = ?", device.ID).Count(&n).Error)
		return n
	}
	read := configuration.DesiredRead{TemplateIDs: "[7]", Overrides: `{"wifi":{"ssid":"x"}}`, Desired: `{"wifi":{"ssid":"x"}}`}
	write := configuration.DesiredWrite{TemplateIDs: "[]", Overrides: `{"mqtt":{"server":"b"}}`, Desired: `{"mqtt":{"server":"b"}}`}

	t.Run("a rollback writes the three columns and its row", func(t *testing.T) {
		require.NoError(t, repo.RollbackDeviceDesired(device.ID, read, write, 1))
		var got Device
		require.NoError(t, db.First(&got, device.ID).Error)
		assert.Equal(t, "[]", got.TemplateIDs)
		assert.Equal(t, write.Overrides, got.Overrides)
		assert.Equal(t, write.Desired, got.DesiredConfig)
		assert.False(t, got.ConfigApplied)
		assert.EqualValues(t, 1, rows())
	})

	t.Run("a write that is already there is done, not a miss", func(t *testing.T) {
		require.NoError(t, repo.RollbackDeviceDesired(device.ID, read, write, 1))
		assert.EqualValues(t, 1, rows(), "no second row")
	})

	t.Run("a write equal to what was read writes nothing", func(t *testing.T) {
		require.NoError(t, db.Model(&Device{}).Where("id = ?", device.ID).Update("config_applied", true).Error)
		before := rows()
		require.NoError(t, repo.RollbackDeviceDesired(device.ID, configuration.DesiredRead(write), write, 1))
		assert.Equal(t, before, rows(), "no row for a write that changes nothing")
		var got Device
		require.NoError(t, db.First(&got, device.ID).Error)
		assert.True(t, got.ConfigApplied, "an applied device is not turned pending for a change of nothing")
	})

	t.Run("a stale read is a miss", func(t *testing.T) {
		stale := read
		stale.Overrides = `{"x":1}`
		other := configuration.DesiredWrite{TemplateIDs: "[]", Overrides: `{"c":1}`, Desired: `{"c":1}`}
		assert.ErrorIs(t, repo.RollbackDeviceDesired(device.ID, stale, other, 1), configuration.ErrDesiredChanged)
	})

	t.Run("a deleted device is not found", func(t *testing.T) {
		require.NoError(t, manager.DeleteDevice(device.ID))
		assert.ErrorIs(t, repo.RollbackDeviceDesired(device.ID, read, write, 1), configuration.ErrDeviceNotFound)
	})
}
