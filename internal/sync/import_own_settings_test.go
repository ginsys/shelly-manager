package sync

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

type ownSettingsFixture struct {
	t       *testing.T
	db      *database.Manager
	engine  *SyncEngine
	service *configuration.ConfigurationService
}

func (f ownSettingsFixture) imports(data *ExportData, force bool) {
	f.t.Helper()
	_, err := f.engine.ApplyImport(context.Background(), data, ImportOptions{ForceOverwrite: force})
	require.NoError(f.t, err)
}

func (f ownSettingsFixture) device(mac string) database.Device {
	f.t.Helper()
	var device database.Device
	require.NoError(f.t, f.db.GetDB().Where("mac = ?", mac).First(&device).Error)
	return device
}

func (f ownSettingsFixture) template(name, config string) *configuration.ServiceConfigTemplate {
	f.t.Helper()
	template := &configuration.ServiceConfigTemplate{Name: name, Scope: "global", Config: json.RawMessage(config)}
	require.NoError(f.t, f.service.CreateTemplate(template))
	return template
}

func (f ownSettingsFixture) save(template *configuration.ServiceConfigTemplate, config string) {
	f.t.Helper()
	template.Config = json.RawMessage(config)
	require.NoError(f.t, f.service.UpdateTemplate(template))
}

func ownSettingsArchive(mac, ip string, config map[string]interface{}) *ExportData {
	data := &ExportData{Devices: []DeviceData{{MAC: mac, IP: ip, Type: "switch", Name: "archived"}}}
	if config != nil {
		data.Devices[0].Configuration = &ConfigurationData{Config: config}
	}
	return data
}

func mqttSettings(values map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{"mqtt": values}
}

// A device keeps its imported settings when it has or gets a template: what differs from its templates
// is kept as its own settings (ginsys/shelly-manager#1171).
func TestImportOwnSettingsProviders(t *testing.T) {
	for _, name := range []string{"sqlite", "postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			var db *database.Manager
			if name == "sqlite" {
				manager, cleanup := testutil.TestDatabase(t)
				t.Cleanup(cleanup)
				db = manager
			} else {
				db = openImportManager(t, providerImportConfig(t, name))
			}
			require.NoError(t, db.GetDB().AutoMigrate(&configuration.DeviceConfig{}))
			logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
			require.NoError(t, err)
			testImportOwnSettings(t, ownSettingsFixture{
				db: db, engine: NewSyncEngine(db, logger),
				service: configuration.NewConfigurationService(
					configuration.NewGormConfigRepository(db.GetDB(), logger), nil, logger),
			})
		})
	}
}

func testImportOwnSettings(t *testing.T, base ownSettingsFixture) {
	t.Run("a new device keeps them when it gets a template", func(t *testing.T) {
		f := base
		f.t = t
		archive := ownSettingsArchive("AABBCCDD1101", "192.0.2.101",
			mqttSettings(map[string]interface{}{"server": "imported.example", "keep_alive": 45}))
		updated := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
		archive.Devices[0].UpdatedAt = updated
		f.imports(archive, false)

		device := f.device("AABBCCDD1101")
		assert.Equal(t, device.DesiredConfig, device.Overrides)
		assert.True(t, updated.Equal(device.UpdatedAt), "updated_at is the archive's, got %s", device.UpdatedAt)

		template := f.template("new-device", `{"mqtt":{"user":"template-user","keep_alive":60}}`)
		require.NoError(t, f.service.SetDeviceTemplates(device.ID, []uint{template.ID}))

		assert.JSONEq(t, `{"mqtt":{"server":"imported.example","keep_alive":45,"user":"template-user"}}`,
			f.device("AABBCCDD1101").DesiredConfig)
	})

	t.Run("a new device keeps them past an own change and a saved template", func(t *testing.T) {
		f := base
		f.t = t
		f.imports(ownSettingsArchive("AABBCCDD1102", "192.0.2.102",
			mqttSettings(map[string]interface{}{"server": "imported.example"})), false)
		id := f.device("AABBCCDD1102").ID

		own := "own-id"
		require.NoError(t, f.service.PatchDeviceOverrides(id,
			&configuration.DeviceConfiguration{MQTT: &configuration.MQTTConfiguration{ClientID: &own}}, nil))
		assert.JSONEq(t, `{"mqtt":{"server":"imported.example","id":"own-id"}}`, f.device("AABBCCDD1102").DesiredConfig)

		template := f.template("saved-again", `{"mqtt":{"user":"first-user"}}`)
		require.NoError(t, f.service.SetDeviceTemplates(id, []uint{template.ID}))
		f.save(template, `{"mqtt":{"user":"second-user"}}`)

		assert.JSONEq(t, `{"mqtt":{"server":"imported.example","id":"own-id","user":"second-user"}}`,
			f.device("AABBCCDD1102").DesiredConfig)
	})

	t.Run("a forced import over a templated device keeps what differs from the template", func(t *testing.T) {
		f := base
		f.t = t
		f.imports(ownSettingsArchive("AABBCCDD1103", "192.0.2.103", nil), false)
		id := f.device("AABBCCDD1103").ID
		template := f.template("forced", `{"mqtt":{"user":"template-user","keep_alive":60,"port":1883}}`)
		require.NoError(t, f.service.SetDeviceTemplates(id, []uint{template.ID}))
		old := "old-own"
		require.NoError(t, f.service.PatchDeviceOverrides(id,
			&configuration.DeviceConfiguration{MQTT: &configuration.MQTTConfiguration{TopicPrefix: &old}}, nil))

		f.imports(ownSettingsArchive("AABBCCDD1103", "192.0.2.103", mqttSettings(map[string]interface{}{
			"server": "forced.example", "user": "template-user", "keep_alive": 45,
		})), true)

		// Right after the import the saved settings are the archive's.
		device := f.device("AABBCCDD1103")
		assert.JSONEq(t, `{"mqtt":{"server":"forced.example","user":"template-user","keep_alive":45}}`, device.DesiredConfig)
		assert.JSONEq(t, `{"mqtt":{"server":"forced.example","keep_alive":45}}`, device.Overrides)

		// The next computation brings the template's port back, and a value the archive shared with
		// the template follows the template.
		f.save(template, `{"mqtt":{"user":"changed-user","keep_alive":60,"port":1883}}`)
		assert.JSONEq(t, `{"mqtt":{"server":"forced.example","user":"changed-user","keep_alive":45,"port":1883}}`,
			f.device("AABBCCDD1103").DesiredConfig)
	})

	t.Run("a forced import compares with the templates as the archive replaced them", func(t *testing.T) {
		f := base
		f.t = t
		f.imports(ownSettingsArchive("AABBCCDD1104", "192.0.2.104", nil), false)
		id := f.device("AABBCCDD1104").ID
		template := f.template("replaced", `{"mqtt":{"user":"stored-user"}}`)
		require.NoError(t, f.service.SetDeviceTemplates(id, []uint{template.ID}))

		archive := ownSettingsArchive("AABBCCDD1104", "192.0.2.104", mqttSettings(map[string]interface{}{
			"server": "forced.example", "user": "archived-user",
		}))
		archive.Templates = []TemplateData{{Name: "replaced", Config: mqttSettings(map[string]interface{}{"user": "archived-user"})}}
		f.imports(archive, true)

		assert.JSONEq(t, `{"mqtt":{"server":"forced.example"}}`, f.device("AABBCCDD1104").Overrides)
	})

	t.Run("a masked password keeps the stored one", func(t *testing.T) {
		f := base
		f.t = t
		f.imports(ownSettingsArchive("AABBCCDD1105", "192.0.2.105",
			mqttSettings(map[string]interface{}{"server": "imported.example", "pass": "canary-1171"})), false)
		f.imports(ownSettingsArchive("AABBCCDD1105", "192.0.2.105",
			mqttSettings(map[string]interface{}{"server": "forced.example", "pass": RedactedValue})), true)

		device := f.device("AABBCCDD1105")
		want := `{"mqtt":{"server":"forced.example","pass":"canary-1171"}}`
		assert.JSONEq(t, want, device.DesiredConfig)
		assert.JSONEq(t, want, device.Overrides)
		for _, row := range importHistoryRows(t, f.db, device.ID) {
			if row.NewDesired != nil {
				assert.NotContains(t, *row.NewDesired, "canary-1171")
			}
		}
	})

	t.Run("a password keeps the fields that say where it is sent", func(t *testing.T) {
		f := base
		f.t = t
		f.imports(ownSettingsArchive("AABBCCDD1108", "192.0.2.108", nil), false)
		id := f.device("AABBCCDD1108").ID
		template := f.template("shared-login", `{"mqtt":{"server":"broker-a.example","port":1883,"user":"shared","pass":"template-pass"},
			"wifi":{"ssid":"made-up-net","password":"template-wifi"}}`)
		require.NoError(t, f.service.SetDeviceTemplates(id, []uint{template.ID}))

		f.imports(ownSettingsArchive("AABBCCDD1108", "192.0.2.108", map[string]interface{}{
			"mqtt": map[string]interface{}{"server": "broker-a.example", "port": 1883, "user": "shared", "pass": "device-pass"},
			"wifi": map[string]interface{}{"ssid": "made-up-net", "password": "device-wifi"},
		}), true)
		f.save(template, `{"mqtt":{"server":"broker-b.example","port":8883,"user":"other","pass":"new-pass"},
			"wifi":{"ssid":"other-net","password":"new-wifi"}}`)

		assert.JSONEq(t, `{"mqtt":{"server":"broker-a.example","port":1883,"user":"shared","pass":"device-pass"},
			"wifi":{"ssid":"made-up-net","password":"device-wifi"}}`, f.device("AABBCCDD1108").DesiredConfig)
	})

	t.Run("another destination keeps the password that the template has too", func(t *testing.T) {
		f := base
		f.t = t
		f.imports(ownSettingsArchive("AABBCCDD1110", "192.0.2.110", nil), false)
		id := f.device("AABBCCDD1110").ID
		template := f.template("same-pass", `{"mqtt":{"server":"broker-a.example","pass":"shared-pass"},
			"wifi":{"ssid":"made-up-net","password":"shared-wifi"}}`)
		require.NoError(t, f.service.SetDeviceTemplates(id, []uint{template.ID}))

		f.imports(ownSettingsArchive("AABBCCDD1110", "192.0.2.110", map[string]interface{}{
			"mqtt": map[string]interface{}{"server": "broker-b.example", "pass": "shared-pass"},
			"wifi": map[string]interface{}{"ssid": "device-net", "password": "shared-wifi"},
		}), true)
		f.save(template, `{"mqtt":{"server":"broker-a.example","pass":"new-pass"},
			"wifi":{"ssid":"made-up-net","password":"new-wifi"}}`)

		assert.JSONEq(t, `{"mqtt":{"server":"broker-b.example","pass":"shared-pass"},
			"wifi":{"ssid":"device-net","password":"shared-wifi"}}`, f.device("AABBCCDD1110").DesiredConfig)
	})

	t.Run("a password and destination that the template has follow the template", func(t *testing.T) {
		f := base
		f.t = t
		f.imports(ownSettingsArchive("AABBCCDD1111", "192.0.2.111", nil), false)
		id := f.device("AABBCCDD1111").ID
		template := f.template("all-shared", `{"mqtt":{"server":"broker-a.example","pass":"shared-pass"}}`)
		require.NoError(t, f.service.SetDeviceTemplates(id, []uint{template.ID}))

		f.imports(ownSettingsArchive("AABBCCDD1111", "192.0.2.111",
			mqttSettings(map[string]interface{}{"server": "broker-a.example", "pass": "shared-pass"})), true)
		f.save(template, `{"mqtt":{"server":"broker-c.example","pass":"new-pass"}}`)

		assert.JSONEq(t, `{"mqtt":{"server":"broker-c.example","pass":"new-pass"}}`,
			f.device("AABBCCDD1111").DesiredConfig)
	})

	t.Run("a forced import with empty settings empties the own settings", func(t *testing.T) {
		f := base
		f.t = t
		f.imports(ownSettingsArchive("AABBCCDD1109", "192.0.2.109",
			mqttSettings(map[string]interface{}{"server": "imported.example", "pass": "device-pass"})), false)
		require.NotEqual(t, "{}", f.device("AABBCCDD1109").Overrides)

		f.imports(ownSettingsArchive("AABBCCDD1109", "192.0.2.109", map[string]interface{}{}), true)

		device := f.device("AABBCCDD1109")
		assert.Equal(t, "{}", device.DesiredConfig)
		assert.Equal(t, "{}", device.Overrides)
	})

	t.Run("an archive without settings changes neither", func(t *testing.T) {
		f := base
		f.t = t
		f.imports(ownSettingsArchive("AABBCCDD1106", "192.0.2.106", nil), false)
		id := f.device("AABBCCDD1106").ID
		template := f.template("untouched", `{"mqtt":{"user":"template-user"}}`)
		require.NoError(t, f.service.SetDeviceTemplates(id, []uint{template.ID}))
		// An own change that equals the template's value stays the device's own.
		own, same := "own-id", "template-user"
		require.NoError(t, f.service.PatchDeviceOverrides(id,
			&configuration.DeviceConfiguration{MQTT: &configuration.MQTTConfiguration{ClientID: &own, User: &same}}, nil))
		before := f.device("AABBCCDD1106")

		f.imports(ownSettingsArchive("AABBCCDD1106", "192.0.2.106", nil), true)

		after := f.device("AABBCCDD1106")
		assert.Equal(t, before.DesiredConfig, after.DesiredConfig)
		assert.Equal(t, before.Overrides, after.Overrides)
	})

	t.Run("settings with an unknown name are not made own settings", func(t *testing.T) {
		f := base
		f.t = t
		// A stored reading of a device, which an export holds where a device has no saved settings.
		f.imports(ownSettingsArchive("AABBCCDD1107", "192.0.2.107", map[string]interface{}{
			"mqtt":     map[string]interface{}{"enable": true, "server": "read.example"},
			"wifi_sta": map[string]interface{}{"ssid": "made-up"},
		}), false)

		device := f.device("AABBCCDD1107")
		assert.Equal(t, "{}", device.Overrides)
		_, err := f.service.GetDeviceOverrides(device.ID)
		assert.NoError(t, err)
	})
}
