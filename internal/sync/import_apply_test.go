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
	"github.com/ginsys/shelly-manager/internal/shelly"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

const (
	persistDesiredConfig = `{"system":{"device":{"name":"tv-office"}},"mqtt":{"enable":true,"server":"broker.local","port":1883}}`
	persistSettings      = `{"model":"SHPLG-S","name":"tv-office"}`
)

// persistFixture is an engine over a real database. What a test imports is the records as the engine
// reads them for an export, with the saved secrets masked and each device's configuration inside the
// device, which is where an import reads it.
type persistFixture struct {
	db     *database.Manager
	engine *SyncEngine
}

func newPersistFixture(t *testing.T) *persistFixture {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)

	// Production start-up migrates the configuration models on top of the database package's own
	// tables; the test database only has the latter. config_templates is already there, made by
	// the database Manager from the owner model.
	require.NoError(t, db.GetDB().AutoMigrate(&configuration.DeviceConfig{}))

	return &persistFixture{db: db, engine: NewSyncEngine(db, logger)}
}

func (f *persistFixture) seed(t *testing.T) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, f.db.AddDevice(&database.Device{
		IP: "192.0.2.10", MAC: "AABBCCDDEEFF", Type: "Smart Plug", Name: "tv-office",
		Firmware: "1.0", Status: "online", LastSeen: now, Settings: persistSettings,
		DesiredConfig: persistDesiredConfig,
	}))
	require.NoError(t, f.db.GetDB().Create(&configuration.ConfigTemplate{
		Name: "plug-defaults", Description: "defaults", Scope: "device_type", DeviceType: "SHPLG-S",
		Generation: 1, Config: json.RawMessage(`{"mqtt":{"enable":true}}`),
		Variables: json.RawMessage(`{"broker":"broker.local"}`), IsDefault: true,
	}).Error)
	require.NoError(t, f.db.GetDB().Create(&database.DiscoveredDevice{
		MAC: "112233445566", SSID: "shelly-1", Model: "SHSW-1", Generation: 1, IP: "192.0.2.20",
		AgentID: "agent-1", Discovered: now, ExpiresAt: now.Add(time.Hour),
	}).Error)
}

func (f *persistFixture) wipe(t *testing.T) {
	t.Helper()
	gdb := f.db.GetDB()
	require.NoError(t, gdb.Where("1 = 1").Delete(&database.Device{}).Error)
	require.NoError(t, gdb.Where("1 = 1").Delete(&configuration.ConfigTemplate{}).Error)
	require.NoError(t, gdb.Where("1 = 1").Delete(&database.DiscoveredDevice{}).Error)
}

func (f *persistFixture) export(t *testing.T) *ExportData {
	t.Helper()
	data, err := f.engine.loadExportData(context.Background(), ExportFilters{})
	require.NoError(t, err)
	maskExportSecrets(data, nil)
	for i := range data.Configurations {
		for j := range data.Devices {
			if data.Devices[j].ID == data.Configurations[i].DeviceID {
				data.Devices[j].Configuration = &data.Configurations[i]
			}
		}
	}
	return data
}

func (f *persistFixture) apply(data *ExportData, options ImportOptions) (*ImportApplyResult, error) {
	return f.engine.ApplyImport(context.Background(), data, options)
}

func (f *persistFixture) deviceIPs(t *testing.T) map[string]string {
	t.Helper()
	var devices []database.Device
	require.NoError(t, f.db.GetDB().Find(&devices).Error)
	ips := make(map[string]string, len(devices))
	for _, device := range devices {
		ips[device.MAC] = device.IP
	}
	return ips
}

func TestExportDataIncludesPersistedData(t *testing.T) {
	f := newPersistFixture(t)
	now := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	device := database.Device{
		MAC: "aabbccddeeff", IP: "192.0.2.10", Type: "SHPLG-S", Name: "Kitchen plug", Firmware: "1.0.0",
		Status: "online", LastSeen: now, Settings: `{"model":"Shelly Plus Plug S","relay":{"enabled":true}}`,
		DesiredConfig: `{"mqtt":{"enable":true}}`, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, f.db.GetDB().Create(&device).Error)
	require.NoError(t, f.db.GetDB().Create(&database.Device{
		MAC: "112233445566", IP: "192.0.2.11", Type: "SHSW-1", Name: "Hall switch", Firmware: "1.0.0",
		Status: "online", LastSeen: now, Settings: `{"model":""}`, CreatedAt: now, UpdatedAt: now,
	}).Error)
	require.NoError(t, f.db.GetDB().Create(&configuration.DeviceConfig{
		DeviceID: device.ID, Config: json.RawMessage(`{"mqtt":{"enable":false}}`), SyncStatus: "drift", UpdatedAt: now,
	}).Error)
	require.NoError(t, f.db.GetDB().Create(&configuration.ConfigTemplate{
		Name: "plug-default", Scope: "device_type", DeviceType: "SHPLG-S", Generation: 1,
		Config: json.RawMessage(`{"relay":{"default":"off"}}`), Variables: json.RawMessage(`{"room":"kitchen"}`),
		IsDefault: true, CreatedAt: now, UpdatedAt: now,
	}).Error)

	data := f.export(t)

	require.Len(t, data.Devices, 2)
	require.Equal(t, "Shelly Plus Plug S", data.Devices[0].Model)
	require.Equal(t, true, data.Devices[0].Settings["relay"].(map[string]interface{})["enabled"])
	require.NotNil(t, data.Devices[0].Configuration)
	require.Equal(t, true, data.Devices[0].Configuration.Config["mqtt"].(map[string]interface{})["enable"])
	require.Equal(t, "SHSW-1", data.Devices[1].Model)
	require.Len(t, data.Templates, 1)
	require.Equal(t, "off", data.Templates[0].Config["relay"].(map[string]interface{})["default"])
	require.Equal(t, "kitchen", data.Templates[0].Variables["room"])
}

// storeAwarePlugin records the store that registration hands to a plugin that imports.
type storeAwarePlugin struct {
	MockPlugin
	store ImportStore
}

func (p *storeAwarePlugin) SetImportStore(store ImportStore) { p.store = store }

func TestRegisterPluginHandsAnImporterTheStore(t *testing.T) {
	f := newPersistFixture(t)
	plugin := &storeAwarePlugin{MockPlugin: MockPlugin{name: "importer", formats: []string{"txt"}}}

	require.NoError(t, f.engine.RegisterPlugin(plugin))

	assert.Same(t, f.engine, plugin.store)
}

func TestImportRestoresWhatExportWrote(t *testing.T) {
	f := newPersistFixture(t)
	f.seed(t)
	data := f.export(t)
	f.wipe(t)

	result, err := f.apply(data, ImportOptions{})

	require.NoError(t, err)
	assert.Equal(t, 3, result.Imported, "one device, one template, one discovered device")
	assert.Equal(t, 0, result.Skipped)
	assert.Len(t, result.Changes, 3)

	var device database.Device
	require.NoError(t, f.db.GetDB().Where("mac = ?", "AABBCCDDEEFF").First(&device).Error)
	assert.Equal(t, "tv-office", device.Name)
	assert.Equal(t, "192.0.2.10", device.IP)
	assert.JSONEq(t, persistSettings, device.Settings)
	assert.JSONEq(t, persistDesiredConfig, device.DesiredConfig, "the desired configuration is the point of the import")
	assert.False(t, device.ConfigApplied, "a restored configuration has not reached the device")

	var template configuration.ConfigTemplate
	require.NoError(t, f.db.GetDB().Where("name = ?", "plug-defaults").First(&template).Error)
	assert.JSONEq(t, `{"mqtt":{"enable":true}}`, string(template.Config))
	assert.JSONEq(t, `{"broker":"broker.local"}`, string(template.Variables))
	assert.Equal(t, "SHPLG-S", template.DeviceType)
	assert.NotEmpty(t, template.Scope)

	var discovered database.DiscoveredDevice
	require.NoError(t, f.db.GetDB().Where("mac = ?", "112233445566").First(&discovered).Error)
	assert.Equal(t, "agent-1", discovered.AgentID)
	assert.True(t, discovered.ExpiresAt.After(time.Now()), "an imported discovered device must not be born expired")
}

func TestImportSkipsExistingRecordsUnlessForced(t *testing.T) {
	f := newPersistFixture(t)
	f.seed(t)
	data := f.export(t)

	// Change a record after the export, then import over it.
	require.NoError(t, f.db.GetDB().Model(&database.Device{}).Where("mac = ?", "AABBCCDDEEFF").Update("name", "renamed").Error)

	result, err := f.apply(data, ImportOptions{})
	require.NoError(t, err)
	assert.Equal(t, 0, result.Imported)
	assert.Equal(t, 3, result.Skipped)
	var kept database.Device
	require.NoError(t, f.db.GetDB().Where("mac = ?", "AABBCCDDEEFF").First(&kept).Error)
	assert.Equal(t, "renamed", kept.Name)

	forced, err := f.apply(data, ImportOptions{ForceOverwrite: true})
	require.NoError(t, err)
	assert.Equal(t, 3, forced.Imported)
	assert.Equal(t, 0, forced.Skipped)
	var restored database.Device
	require.NoError(t, f.db.GetDB().Where("mac = ?", "AABBCCDDEEFF").First(&restored).Error)
	assert.Equal(t, "tv-office", restored.Name)
}

const persistSecretConfig = `{"mqtt":{"enable":true,"server":"broker.local","password":"s3cret"}}`

// A default export redacts sensitive values. Importing it must never store the placeholder as a
// credential.
func TestImportNeverStoresRedactionPlaceholders(t *testing.T) {
	f := newPersistFixture(t)
	f.seed(t)
	require.NoError(t, f.db.GetDB().Model(&database.Device{}).Where("mac = ?", "AABBCCDDEEFF").
		Update("desired_config", persistSecretConfig).Error)
	data := f.export(t)

	// A new record has no stored value to keep, so the redacted key is left out.
	f.wipe(t)
	fresh, err := f.apply(data, ImportOptions{})
	require.NoError(t, err)
	var device database.Device
	require.NoError(t, f.db.GetDB().Where("mac = ?", "AABBCCDDEEFF").First(&device).Error)
	assert.JSONEq(t, `{"mqtt":{"enable":true,"server":"broker.local"}}`, device.DesiredConfig)
	assert.NotContains(t, device.DesiredConfig, RedactedValue)
	assert.Equal(t, 1, fresh.Redacted, "the caller must be told what was left out")

	// An existing record keeps its stored secret when it is replaced.
	require.NoError(t, f.db.GetDB().Model(&database.Device{}).Where("mac = ?", "AABBCCDDEEFF").
		Update("desired_config", persistSecretConfig).Error)
	_, err = f.apply(data, ImportOptions{ForceOverwrite: true})
	require.NoError(t, err)
	require.NoError(t, f.db.GetDB().Where("mac = ?", "AABBCCDDEEFF").First(&device).Error)
	assert.JSONEq(t, persistSecretConfig, device.DesiredConfig)
}

// The exporter redacts sensitive keys at any depth, arrays included. A forced import must put
// the stored value back for each one, and must never store the placeholder.
func TestForcedImportKeepsSecretsInsideArrays(t *testing.T) {
	const listed = `{"connections":[{"name":"a","password":"s1"},{"name":"b","password":"s2"}],` +
		`"groups":[[{"name":"c","password":"s3"}]]}`
	f := newPersistFixture(t)
	f.seed(t)
	require.NoError(t, f.db.GetDB().Model(&database.Device{}).Where("mac = ?", "AABBCCDDEEFF").
		Update("desired_config", listed).Error)
	data := f.export(t)

	var device database.Device
	_, err := f.apply(data, ImportOptions{ForceOverwrite: true})
	require.NoError(t, err)
	require.NoError(t, f.db.GetDB().Where("mac = ?", "AABBCCDDEEFF").First(&device).Error)
	assert.JSONEq(t, listed, device.DesiredConfig, "a replacement keeps the stored secret of each list element")

	// A new record has nothing to keep: the placeholder is left out, at any depth, and counted.
	f.wipe(t)
	result, err := f.apply(data, ImportOptions{})
	require.NoError(t, err)
	var fresh database.Device
	require.NoError(t, f.db.GetDB().Where("mac = ?", "AABBCCDDEEFF").First(&fresh).Error)
	assert.NotContains(t, fresh.DesiredConfig, RedactedValue)
	assert.JSONEq(t, `{"connections":[{"name":"a"},{"name":"b"}],"groups":[[{"name":"c"}]]}`, fresh.DesiredConfig)
	assert.Equal(t, 3, result.Redacted)
}

// A stored placeholder is not a credential: restoring it would write the placeholder back.
func TestForcedImportDoesNotRestoreAStoredPlaceholder(t *testing.T) {
	const stored = `{"connections":[{"name":"a","password":"[REDACTED]"}],"mqtt":{"enable":true,"password":"[REDACTED]"}}`
	f := newPersistFixture(t)
	f.seed(t)
	require.NoError(t, f.db.GetDB().Model(&database.Device{}).Where("mac = ?", "AABBCCDDEEFF").
		Update("desired_config", stored).Error)
	data := f.export(t)

	_, err := f.apply(data, ImportOptions{ForceOverwrite: true})
	require.NoError(t, err)
	var device database.Device
	require.NoError(t, f.db.GetDB().Where("mac = ?", "AABBCCDDEEFF").First(&device).Error)
	assert.NotContains(t, device.DesiredConfig, RedactedValue)
	assert.JSONEq(t, `{"connections":[{"name":"a"}],"mqtt":{"enable":true}}`, device.DesiredConfig)
}

// Export falls back to the older device_configs row when the device has no desired configuration,
// so a replacement must look for the stored secrets in the same place.
func TestForcedImportKeepsSecretsFromTheLegacyConfigurationRow(t *testing.T) {
	const legacy = `{"mqtt":{"enable":true,"server":"broker.local","password":"s3cret"}}`
	f := newPersistFixture(t)
	f.seed(t)
	var device database.Device
	require.NoError(t, f.db.GetDB().Where("mac = ?", "AABBCCDDEEFF").First(&device).Error)
	require.NoError(t, f.db.GetDB().Model(&device).Update("desired_config", "{}").Error)
	require.NoError(t, f.db.GetDB().Create(&configuration.DeviceConfig{
		DeviceID: device.ID, Config: json.RawMessage(legacy), SyncStatus: "pending",
	}).Error)
	data := f.export(t)

	_, err := f.apply(data, ImportOptions{ForceOverwrite: true})
	require.NoError(t, err)
	require.NoError(t, f.db.GetDB().Where("mac = ?", "AABBCCDDEEFF").First(&device).Error)
	assert.JSONEq(t, legacy, device.DesiredConfig, "the legacy row's password must survive the replacement")
}

// A forced import replaces the desired configuration, so the row the configuration service reads
// must follow it: new content, "pending", and the template link kept (ginsys/shelly-manager#411).
func TestForcedImportUpdatesTheConfigurationRowAndKeepsItsTemplate(t *testing.T) {
	f := newPersistFixture(t)
	f.seed(t)
	data := f.export(t)
	var device database.Device
	require.NoError(t, f.db.GetDB().Where("mac = ?", "AABBCCDDEEFF").First(&device).Error)
	templateID := uint(7)
	require.NoError(t, f.db.GetDB().Create(&configuration.DeviceConfig{
		DeviceID: device.ID, TemplateID: &templateID, Config: json.RawMessage(`{"old":true}`), SyncStatus: "synced",
	}).Error)

	_, err := f.apply(data, ImportOptions{ForceOverwrite: true})
	require.NoError(t, err)

	var rows []configuration.DeviceConfig
	require.NoError(t, f.db.GetDB().Where("device_id = ?", device.ID).Find(&rows).Error)
	require.Len(t, rows, 1, "the row is updated in place, never duplicated")
	assert.JSONEq(t, persistDesiredConfig, string(rows[0].Config))
	assert.Equal(t, "pending", rows[0].SyncStatus)
	require.NotNil(t, rows[0].TemplateID)
	assert.Equal(t, templateID, *rows[0].TemplateID)
}

func TestForcedImportKeepsTemplateScopeAndReportsOldValues(t *testing.T) {
	f := newPersistFixture(t)
	f.seed(t)
	data := f.export(t)
	require.NoError(t, f.db.GetDB().Model(&configuration.ConfigTemplate{}).Where("name = ?", "plug-defaults").
		Update("scope", "group").Error)
	require.NoError(t, f.db.GetDB().Model(&database.Device{}).Where("mac = ?", "AABBCCDDEEFF").
		Update("name", "renamed").Error)

	result, err := f.apply(data, ImportOptions{ForceOverwrite: true})

	require.NoError(t, err)
	var template configuration.ConfigTemplate
	require.NoError(t, f.db.GetDB().Where("name = ?", "plug-defaults").First(&template).Error)
	assert.Equal(t, "group", template.Scope, "a replacement keeps the stored scope, whatever the import carries")
	var found bool
	for _, change := range result.Changes {
		if change.Resource == "device" {
			found = true
			assert.Equal(t, "update", change.Type)
			assert.Equal(t, "Device: renamed (Smart Plug)", change.OldValue)
			assert.Equal(t, "Device: tv-office (Smart Plug)", change.NewValue)
		}
	}
	assert.True(t, found, "the device update must be listed")
}

// An export carries each template's scope. A group template has no group reference of its own
// (devices join a group through their tags), so the scope is all that has to travel. Before, an
// import derived the scope from the device type, so a group template came back as another scope.
func TestImportKeepsEveryTemplateScope(t *testing.T) {
	f := newPersistFixture(t)
	f.seed(t)
	for _, template := range []configuration.ConfigTemplate{
		{Name: "group-typed", Scope: "group", DeviceType: "SHPLG-S", Generation: 1, Config: json.RawMessage(`{"a":1}`)},
		{Name: "group-untyped", Scope: "group", DeviceType: "", Generation: 1, Config: json.RawMessage(`{"a":2}`)},
		{Name: "everywhere", Scope: "global", DeviceType: "", Generation: 1, Config: json.RawMessage(`{"a":3}`)},
	} {
		require.NoError(t, f.db.GetDB().Create(&template).Error)
	}
	data := f.export(t)
	f.wipe(t)

	_, err := f.apply(data, ImportOptions{})

	require.NoError(t, err)
	want := map[string][2]string{
		"plug-defaults": {"device_type", "SHPLG-S"},
		"group-typed":   {"group", "SHPLG-S"},
		"group-untyped": {"group", ""},
		"everywhere":    {"global", ""},
	}
	for name, expected := range want {
		var template configuration.ConfigTemplate
		require.NoError(t, f.db.GetDB().Where("name = ?", name).First(&template).Error, name)
		assert.Equal(t, expected[0], template.Scope, "scope of %s", name)
		assert.Equal(t, expected[1], template.DeviceType, "device type of %s", name)
	}
}

// Import data written before the scope travelled has none, and its templates keep the scope an
// import always gave them: global without a device type, device_type with one.
func TestImportOfAnArchiveWithoutScopeDerivesIt(t *testing.T) {
	f := newPersistFixture(t)

	_, err := f.apply(&ExportData{Templates: []TemplateData{
		{Name: "old-typed", DeviceType: "SHPLG-S", Config: map[string]interface{}{"a": 1.0}},
		{Name: "old-untyped", DeviceType: "", Config: map[string]interface{}{"a": 2.0}},
		{Name: "old-all", DeviceType: "all", Config: map[string]interface{}{"a": 3.0}},
	}}, ImportOptions{})

	require.NoError(t, err)
	for name, want := range map[string]string{"old-typed": "device_type", "old-untyped": "global", "old-all": "global"} {
		var template configuration.ConfigTemplate
		require.NoError(t, f.db.GetDB().Where("name = ?", name).First(&template).Error, name)
		assert.Equal(t, want, template.Scope, name)
	}
}

// A scope the import names must be one a template can hold, and a device_type scope needs its
// device type.
func TestImportRefusesAScopeATemplateCannotHold(t *testing.T) {
	for name, template := range map[string]TemplateData{
		"unknown scope":                {Name: "t", Scope: "team", DeviceType: "SHPLG-S", Config: map[string]interface{}{"a": 1.0}},
		"device_type without its type": {Name: "t", Scope: "device_type", DeviceType: "", Config: map[string]interface{}{"a": 1.0}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPersistFixture(t)

			_, err := f.apply(&ExportData{Templates: []TemplateData{template}}, ImportOptions{})

			require.ErrorIs(t, err, ErrInvalidImportData)
			var count int64
			require.NoError(t, f.db.GetDB().Model(&configuration.ConfigTemplate{}).Count(&count).Error)
			assert.Zero(t, count, "a refused import stores nothing")
		})
	}
}

func TestImportIsAllOrNothing(t *testing.T) {
	f := newPersistFixture(t)
	// A device already holds the IP that the second imported device wants.
	require.NoError(t, f.db.AddDevice(&database.Device{IP: "192.0.2.99", MAC: "000000000001", Name: "holder"}))

	_, err := f.apply(&ExportData{
		Devices: []DeviceData{
			{ID: 1, MAC: "AABBCCDDEEFF", IP: "192.0.2.50", Type: "switch", Name: "fine"},
			{ID: 2, MAC: "AABBCCDDEE00", IP: "192.0.2.99", Type: "switch", Name: "collides"},
		},
		Templates: []TemplateData{{Name: "t1", DeviceType: "all", Config: map[string]interface{}{"a": 1.0}}},
	}, ImportOptions{})

	require.Error(t, err)
	var count int64
	require.NoError(t, f.db.GetDB().Model(&database.Device{}).Where("mac = ?", "AABBCCDDEEFF").Count(&count).Error)
	assert.Equal(t, int64(0), count, "the device written before the failure must be rolled back")
	require.NoError(t, f.db.GetDB().Model(&configuration.ConfigTemplate{}).Where("name = ?", "t1").Count(&count).Error)
	assert.Equal(t, int64(0), count)
}

// A forced replacement keeps the stored scope, so it must be refused when the imported device type
// cannot satisfy that scope: the stored row would break the startup check of template scopes.
func TestForcedImportRefusesATemplateScopeItCannotKeep(t *testing.T) {
	f := newPersistFixture(t)
	require.NoError(t, f.db.GetDB().Create(&configuration.ConfigTemplate{
		Name: "plug-defaults", Scope: "device_type", DeviceType: "SHPLG-S", Generation: 1,
		Config: json.RawMessage(`{"mqtt":{"enable":true}}`), Variables: json.RawMessage(`{}`),
	}).Error)

	_, err := f.apply(&ExportData{Templates: []TemplateData{{
		Name: "plug-defaults", DeviceType: "", Config: map[string]interface{}{"a": 1.0},
	}}}, ImportOptions{ForceOverwrite: true})

	require.ErrorContains(t, err, "keeps scope")
	var template configuration.ConfigTemplate
	require.NoError(t, f.db.GetDB().Where("name = ?", "plug-defaults").First(&template).Error)
	assert.Equal(t, "SHPLG-S", template.DeviceType, "the stored row must be untouched")
	assert.JSONEq(t, `{"mqtt":{"enable":true}}`, string(template.Config))
}

func TestForcedImportAssignsAddressesThatDevicesSwapped(t *testing.T) {
	cases := map[string]struct {
		stored   map[string]string // MAC to IP in the database
		imported map[string]string // MAC to IP in the import
	}{
		"two devices swap": {
			stored:   map[string]string{"AABBCCDD0001": "192.0.2.20", "AABBCCDD0002": "192.0.2.10"},
			imported: map[string]string{"AABBCCDD0001": "192.0.2.10", "AABBCCDD0002": "192.0.2.20"},
		},
		"three devices rotate": {
			stored:   map[string]string{"AABBCCDD0001": "192.0.2.10", "AABBCCDD0002": "192.0.2.20", "AABBCCDD0003": "192.0.2.30"},
			imported: map[string]string{"AABBCCDD0001": "192.0.2.20", "AABBCCDD0002": "192.0.2.30", "AABBCCDD0003": "192.0.2.10"},
		},
		"one device moves to a free address while another stays": {
			stored:   map[string]string{"AABBCCDD0001": "192.0.2.10", "AABBCCDD0002": "192.0.2.20"},
			imported: map[string]string{"AABBCCDD0001": "192.0.2.11", "AABBCCDD0002": "192.0.2.20"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPersistFixture(t)
			data := &ExportData{}
			for mac, ip := range tc.stored {
				require.NoError(t, f.db.AddDevice(&database.Device{IP: ip, MAC: mac, Name: "stored-" + mac, Type: "switch"}))
			}
			for mac, ip := range tc.imported {
				data.Devices = append(data.Devices, DeviceData{ID: uint(len(data.Devices) + 1), MAC: mac, IP: ip, Name: "imported-" + mac, Type: "switch"})
			}

			_, err := f.apply(data, ImportOptions{ForceOverwrite: true})

			require.NoError(t, err)
			assert.Equal(t, tc.imported, f.deviceIPs(t))
		})
	}
}

func TestForcedImportStillRefusesAnAddressAnotherDeviceKeeps(t *testing.T) {
	f := newPersistFixture(t)
	// The holder is not in the import, so its address is not released.
	require.NoError(t, f.db.AddDevice(&database.Device{IP: "192.0.2.30", MAC: "AABBCCDD0009", Name: "holder", Type: "switch"}))
	require.NoError(t, f.db.AddDevice(&database.Device{IP: "192.0.2.10", MAC: "AABBCCDD0001", Name: "mover", Type: "switch"}))

	_, err := f.apply(&ExportData{Devices: []DeviceData{{ID: 1, MAC: "AABBCCDD0001", IP: "192.0.2.30", Name: "mover", Type: "switch"}}},
		ImportOptions{ForceOverwrite: true})

	require.Error(t, err)
	assert.Equal(t, map[string]string{"AABBCCDD0009": "192.0.2.30", "AABBCCDD0001": "192.0.2.10"}, f.deviceIPs(t),
		"nothing may change, and no released address may stay behind")
}

func TestForcedImportPlaceholdersNeverCollideWithRealAddresses(t *testing.T) {
	t.Run("a stored device already holds the placeholder text", func(t *testing.T) {
		f := newPersistFixture(t)
		require.NoError(t, f.db.AddDevice(&database.Device{IP: "192.0.2.10", MAC: "AABBCCDD0001", Name: "mover", Type: "switch"}))
		require.NoError(t, f.db.AddDevice(&database.Device{IP: "import-hold-1", MAC: "AABBCCDD0002", Name: "bystander", Type: "switch"}))

		_, err := f.apply(&ExportData{Devices: []DeviceData{{ID: 1, MAC: "AABBCCDD0001", IP: "192.0.2.11", Name: "mover", Type: "switch"}}},
			ImportOptions{ForceOverwrite: true})

		require.NoError(t, err)
		assert.Equal(t, map[string]string{"AABBCCDD0001": "192.0.2.11", "AABBCCDD0002": "import-hold-1"}, f.deviceIPs(t))
	})
	t.Run("the import asks for an address that looks like a placeholder", func(t *testing.T) {
		f := newPersistFixture(t)
		require.NoError(t, f.db.AddDevice(&database.Device{IP: "192.0.2.10", MAC: "AABBCCDD0001", Name: "first", Type: "switch"}))
		require.NoError(t, f.db.AddDevice(&database.Device{IP: "192.0.2.20", MAC: "AABBCCDD0002", Name: "second", Type: "switch"}))

		_, err := f.apply(&ExportData{Devices: []DeviceData{
			{ID: 1, MAC: "AABBCCDD0001", IP: "import-hold-2", Name: "first", Type: "switch"},
			{ID: 2, MAC: "AABBCCDD0002", IP: "192.0.2.21", Name: "second", Type: "switch"},
		}}, ImportOptions{ForceOverwrite: true})

		require.NoError(t, err)
		assert.Equal(t, map[string]string{"AABBCCDD0001": "import-hold-2", "AABBCCDD0002": "192.0.2.21"}, f.deviceIPs(t))
	})
}

func TestForcedImportReleasesAMatchedDeviceOnlyOnce(t *testing.T) {
	f := newPersistFixture(t)
	require.NoError(t, f.db.AddDevice(&database.Device{IP: "192.0.2.10", MAC: "AABBCCDD0001", Name: "mover", Type: "switch"}))
	data := &ExportData{}
	for i := 0; i < 200; i++ {
		data.Devices = append(data.Devices, DeviceData{ID: uint(i + 1), MAC: "AABBCCDD0001", IP: "192.0.2.11", Name: "mover", Type: "switch"})
	}

	_, err := f.apply(data, ImportOptions{ForceOverwrite: true})

	require.NoError(t, err)
	assert.Equal(t, map[string]string{"AABBCCDD0001": "192.0.2.11"}, f.deviceIPs(t))
}

// replayClient answers the device calls a drift check makes (identity, generation, address, configuration) with a
// fixed Gen1 configuration. The embedded interface is nil on purpose: any other call panics, so the test
// notices if the service starts reaching for the device elsewhere.
type replayClient struct {
	shelly.Client
	raw json.RawMessage
}

func (c replayClient) GetInfo(context.Context) (*shelly.DeviceInfo, error) {
	return &shelly.DeviceInfo{MAC: "AABBCCDDEEFF", Generation: 1, Model: "SHPLG-S"}, nil
}

func (c replayClient) GetGeneration() int { return 1 }

func (c replayClient) GetIP() string { return "192.0.2.10" }

func (c replayClient) GetConfig(context.Context) (*shelly.DeviceConfig, error) {
	return &shelly.DeviceConfig{Raw: c.raw}, nil
}

// A restored device must be readable through the configuration service, which reads device_configs,
// not only through devices.desired_config (ginsys/shelly-manager#411).
func TestRestoredDeviceConfigurationIsReadableAndDriftCheckable(t *testing.T) {
	f := newPersistFixture(t)
	f.seed(t)
	data := f.export(t)
	f.wipe(t)
	_, err := f.apply(data, ImportOptions{})
	require.NoError(t, err)

	var device database.Device
	require.NoError(t, f.db.GetDB().Where("mac = ?", "AABBCCDDEEFF").First(&device).Error)
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	service := configuration.NewService(f.db.GetDB(), logger)

	stored, err := service.GetDeviceConfig(device.ID)
	require.NoError(t, err, "the configuration endpoint answered 500 after a restore")
	assert.JSONEq(t, persistDesiredConfig, string(stored.Config))

	status, err := service.GetImportStatus(device.ID)
	require.NoError(t, err)
	assert.Equal(t, "pending", status.Status, "a restored configuration has not reached the device")

	// Drift compares with the desired configuration the restore wrote to the device row.
	live := json.RawMessage(`{"name":"tv-office","mqtt":{"enable":true,"server":"broker.local:1883"}}`)
	drift, err := service.DetectDrift(device.ID, replayClient{raw: live})
	require.NoError(t, err, "drift detection was disabled after a restore")
	assert.Nil(t, drift, "a device that still runs the restored configuration has not drifted")
}

const (
	staleDesired    = `{"mqtt":{"enable":false}}`
	outsideDeviceIP = "192.0.2.30"
)

// recomputeFixture holds a template and a device outside the import that uses it. The import data
// still holds the template's earlier config, so a forced import changes the stored template.
type recomputeFixture struct {
	*persistFixture
	data       *ExportData
	templateID uint
	outsideID  uint
}

func newRecomputeFixture(t *testing.T) *recomputeFixture {
	t.Helper()
	f := newPersistFixture(t)
	f.seed(t)
	data := f.export(t)

	var template configuration.ConfigTemplate
	require.NoError(t, f.db.GetDB().Where("name = ?", "plug-defaults").First(&template).Error)
	require.NoError(t, f.db.GetDB().Model(&template).Update("config", json.RawMessage(staleDesired)).Error)

	outside := &database.Device{
		IP: outsideDeviceIP, MAC: "ffeeddccbbaa", Type: "Smart Plug", Name: "outside", Status: "online",
		TemplateIDs: "[" + idText(template.ID) + "]", DesiredConfig: staleDesired, ConfigApplied: true,
	}
	require.NoError(t, f.db.AddDevice(outside))
	return &recomputeFixture{persistFixture: f, data: data, templateID: template.ID, outsideID: outside.ID}
}

func idText(id uint) string {
	encoded, _ := json.Marshal(id)
	return string(encoded)
}

func (f *recomputeFixture) device(t *testing.T, id uint) database.Device {
	t.Helper()
	var device database.Device
	require.NoError(t, f.db.GetDB().First(&device, id).Error)
	return device
}

func mqttEnabled(t *testing.T, desired string) bool {
	t.Helper()
	var parsed struct {
		MQTT *struct {
			Enable bool `json:"enable"`
		} `json:"mqtt"`
	}
	require.NoError(t, json.Unmarshal([]byte(desired), &parsed), desired)
	require.NotNil(t, parsed.MQTT, "the merged desired configuration has an mqtt section: %s", desired)
	return parsed.MQTT.Enable
}

// A forced import that replaces a template must refresh the devices that use it, as saving the
// template through the API does. A device outside the import keeps no other route to the change.
func TestForcedImportRecomputesADeviceOutsideTheArchive(t *testing.T) {
	f := newRecomputeFixture(t)

	_, err := f.apply(f.data, ImportOptions{ForceOverwrite: true})

	require.NoError(t, err)
	outside := f.device(t, f.outsideID)
	assert.True(t, mqttEnabled(t, outside.DesiredConfig), "the restored template now shapes the device: %s", outside.DesiredConfig)
	assert.False(t, outside.ConfigApplied, "the new configuration has not reached the device")
}

// The configuration service reads device_configs, not devices.desired_config, so a recomputed
// device's row must follow its new desired configuration and be marked pending.
func TestForcedImportSynchronizesTheConfigRowOfARecomputedDevice(t *testing.T) {
	f := newRecomputeFixture(t)
	require.NoError(t, f.db.GetDB().Create(&configuration.DeviceConfig{
		DeviceID: f.outsideID, Config: json.RawMessage(staleDesired), SyncStatus: "synced",
	}).Error)

	_, err := f.apply(f.data, ImportOptions{ForceOverwrite: true})

	require.NoError(t, err)
	var row configuration.DeviceConfig
	require.NoError(t, f.db.GetDB().Where("device_id = ?", f.outsideID).First(&row).Error)
	assert.JSONEq(t, f.device(t, f.outsideID).DesiredConfig, string(row.Config))
	assert.True(t, mqttEnabled(t, string(row.Config)), "the row follows the new template: %s", row.Config)
	assert.Equal(t, "pending", row.SyncStatus)
}

// A device the import restores with its own desired configuration keeps exactly that
// configuration: recomputing it would overwrite what the import just wrote.
func TestForcedImportKeepsTheDesiredConfigOfADeviceItRestores(t *testing.T) {
	f := newRecomputeFixture(t)
	var imported database.Device
	require.NoError(t, f.db.GetDB().Where("mac = ?", "AABBCCDDEEFF").First(&imported).Error)
	require.NoError(t, f.db.GetDB().Model(&imported).Update("template_ids", "["+idText(f.templateID)+"]").Error)

	_, err := f.apply(f.data, ImportOptions{ForceOverwrite: true})

	require.NoError(t, err)
	restored := f.device(t, imported.ID)
	assert.JSONEq(t, persistDesiredConfig, restored.DesiredConfig, "the imported desired configuration is the point of the import")
}

// The API path logs a device it cannot recompute and carries on. An import is all or nothing, so
// the same failure must roll the replaced template back with it.
func TestForcedImportRollsBackWhenADeviceCannotBeRecomputed(t *testing.T) {
	f := newRecomputeFixture(t)
	require.NoError(t, f.db.GetDB().Exec(
		`CREATE TRIGGER refuse_desired_update BEFORE UPDATE OF desired_config ON devices
		 WHEN NEW.id = `+idText(f.outsideID)+` BEGIN SELECT RAISE(ABORT, 'desired_config refused'); END`).Error)

	_, err := f.apply(f.data, ImportOptions{ForceOverwrite: true})

	require.ErrorContains(t, err, "recompute device")
	var template configuration.ConfigTemplate
	require.NoError(t, f.db.GetDB().First(&template, f.templateID).Error)
	assert.JSONEq(t, staleDesired, string(template.Config), "the replaced template was rolled back")
	outside := f.device(t, f.outsideID)
	assert.True(t, outside.ConfigApplied)
}

// Without force a stored template is left alone, so nothing is recomputed.
func TestImportWithoutForceRecomputesNothing(t *testing.T) {
	f := newRecomputeFixture(t)

	_, err := f.apply(f.data, ImportOptions{})

	require.NoError(t, err)
	outside := f.device(t, f.outsideID)
	assert.JSONEq(t, staleDesired, outside.DesiredConfig)
	assert.True(t, outside.ConfigApplied, "an untouched device stays applied")
}
