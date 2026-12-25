package sync

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

const (
	storedForm = "AABBCCDD1025"
	typedForm  = "aa:bb:cc:dd:10:25"
)

// An archive written when the database held a MAC as it was typed finds the device that holds the
// stored form now (ginsys/shelly-manager#1025).
func checkImportTypedMAC(t *testing.T, db *database.Manager) {
	t.Helper()
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	require.NoError(t, db.GetDB().AutoMigrate(&configuration.DeviceConfig{}))
	engine := NewSyncEngine(db, logger)

	reset := func(t *testing.T) *database.Device {
		t.Helper()
		require.NoError(t, db.GetDB().Where("1 = 1").Delete(&database.Device{}).Error)
		device := &database.Device{
			IP: "192.0.2.25", MAC: storedForm, Type: "switch", Name: "stored", LastSeen: time.Now(),
			Settings: `{"auth_pass":"kept","gen":1}`,
		}
		require.NoError(t, db.AddDevice(device))
		return device
	}
	entry := func(mac, ip, name string) DeviceData {
		return DeviceData{MAC: mac, IP: ip, Type: "switch", Name: name,
			Settings: map[string]interface{}{"auth_pass": RedactedValue, "gen": 1}}
	}
	apply := func(t *testing.T, force bool, entries ...DeviceData) *ImportApplyResult {
		t.Helper()
		result, err := engine.ApplyImport(context.Background(), &ExportData{Devices: entries}, ImportOptions{ForceOverwrite: force})
		require.NoError(t, err)
		return result
	}
	devices := func(t *testing.T) []database.Device {
		t.Helper()
		all, err := db.GetDevices()
		require.NoError(t, err)
		return all
	}

	t.Run("skipped", func(t *testing.T) {
		reset(t)
		assert.Equal(t, 1, apply(t, false, entry(typedForm, "192.0.2.25", "archived")).Skipped)
		require.Len(t, devices(t), 1)
		assert.Equal(t, "stored", devices(t)[0].Name)
	})

	t.Run("forced, redacted, with another address", func(t *testing.T) {
		device := reset(t)
		apply(t, true, entry(typedForm, "192.0.2.26", "archived"))
		require.Len(t, devices(t), 1)
		got := devices(t)[0]
		assert.Equal(t, device.ID, got.ID)
		assert.Equal(t, "archived", got.Name)
		assert.Equal(t, "192.0.2.26", got.IP)
		assert.Equal(t, storedForm, got.MAC)
		assert.JSONEq(t, `{"auth_pass":"kept","gen":1}`, got.Settings)
	})

	t.Run("two rows of one device each take their own entry", func(t *testing.T) {
		first := reset(t)
		second := &database.Device{IP: "192.0.2.27", Type: "switch", Name: "typed", LastSeen: time.Now()}
		require.NoError(t, db.AddDevice(second))
		require.NoError(t, db.GetDB().Exec("UPDATE devices SET mac = ? WHERE id = ?", typedForm, second.ID).Error)

		apply(t, true, entry(typedForm, "192.0.2.28", "of the typed"), entry(storedForm, "192.0.2.29", "of the stored"))

		byID := map[uint]database.Device{}
		for _, device := range devices(t) {
			byID[device.ID] = device
		}
		require.Len(t, byID, 2)
		assert.Equal(t, "of the stored", byID[first.ID].Name)
		assert.Equal(t, "of the typed", byID[second.ID].Name)
		assert.Equal(t, typedForm, byID[second.ID].MAC)
	})
}

func TestImportTypedMAC_SQLite(t *testing.T) {
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	checkImportTypedMAC(t, db)
}

func TestExportStoreProviders_ImportFindsATypedMAC(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			checkImportTypedMAC(t, providerImportManager(t, name))
		})
	}
}

// ISC dhcpd takes a hardware address with colons only.
func TestGenerateDHCPConfig_WritesTheMACWithColons(t *testing.T) {
	config := generateDHCPConfig([]interface{}{
		map[string]interface{}{"mac": "68C63A001025", "ip": "192.0.2.25", "hostname": "plug"},
	})

	assert.Contains(t, config, "hardware ethernet 68:C6:3A:00:10:25;")
}
