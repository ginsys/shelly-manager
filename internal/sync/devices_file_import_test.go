package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	stdsync "sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider/locktest"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/service"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// seedDevicesFile saves two templates and two devices that use every part of the file.
func seedDevicesFile(t *testing.T, manager *database.Manager) {
	t.Helper()
	home := addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Home network", Description: "Wi-Fi at home", Scope: "global",
		Config:    json.RawMessage(`{"wifi":{"enable":true,"ssid":"ExampleNet","password":"wifi-pw"}}`),
		Variables: json.RawMessage(`[{"name":"mqtt_password","type":"string","default_value":"var-pw"},{"name":"broker","default_value":"u:url-pw@192.0.2.5"}]`),
	})
	plugs := addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Plugs", Scope: "device_type", DeviceType: "SHPLG-S", Generation: 1,
		Config: json.RawMessage(`{"mqtt":{"keep_alive":60}}`),
	})
	addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000001", IP: "192.0.2.21", Type: "Smart Plug", Name: "Kitchen plug", Description: "Behind the kettle",
		Settings:    `{"model":"SHPLG-S","gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"login-pw","mode":"relay"}`,
		TemplateIDs: asJSON(t, []uint{home, plugs}),
		Overrides:   `{"mqtt":{"id":"kitchen-plug","server":"192.0.2.5:1883","pass":"server-pw"}}`,
	})
	addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000002", IP: "192.0.2.22", Name: "Hall", DesiredConfig: `{"mqtt":{"keep_alive":30}}`,
	})
}

func fileContent(t *testing.T, engine *SyncEngine, passwords bool, format string) []byte {
	t.Helper()
	file, err := engine.DevicesFile(context.Background(), passwords)
	require.NoError(t, err)
	content, err := file.Encode(format)
	require.NoError(t, err)
	return content
}

func importFile(t *testing.T, engine *SyncEngine, content []byte, choice DevicesImportChoice) *DevicesImportReport {
	t.Helper()
	report, err := engine.ImportDevicesFile(context.Background(), content, choice, false)
	require.NoError(t, err)
	return report
}

// An export imported into an empty installation gives the same devices, settings and templates, and
// a second import of it changes nothing.
func TestDevicesFileImport_RoundTrip(t *testing.T) {
	for _, format := range []string{"json", "yaml"} {
		for _, passwords := range []bool{true, false} {
			t.Run(format+map[bool]string{true: " with passwords", false: " without"}[passwords], func(t *testing.T) {
				source, sourceDB := devicesFileEngine(t)
				seedDevicesFile(t, sourceDB)
				content := fileContent(t, source, passwords, format)
				target, targetDB := devicesFileEngine(t)

				report := importFile(t, target, content, DevicesImportChoice{})

				assert.Len(t, report.NewDevices, 2)
				assert.Len(t, report.NewTemplates, 2)
				got := string(fileContent(t, target, true, format))
				assert.NotContains(t, got, RedactedValue)
				if passwords {
					assert.Equal(t, string(content), got)
					assert.Empty(t, report.NeedPassword)
				} else {
					// A marker with nothing saved here to fill it is named under need_password.
					assert.NotEmpty(t, report.NeedPassword)
					for _, word := range []string{"wifi-pw", "var-pw", "url-pw", "login-pw", "server-pw"} {
						assert.NotContains(t, got, word)
					}
				}

				var before []database.Device
				require.NoError(t, targetDB.GetDB().Order("id").Find(&before).Error)
				second := importFile(t, target, content, DevicesImportChoice{})
				var after []database.Device
				require.NoError(t, targetDB.GetDB().Order("id").Find(&after).Error)
				assert.Equal(t, before, after)
				assert.Empty(t, second.NewDevices)
				assert.Empty(t, second.NewTemplates)
				if passwords {
					assert.Empty(t, second.Different)
					assert.Equal(t, 2, second.SameDevices)
					assert.Equal(t, 2, second.SameTemplates)
				}
			})
		}
	}
}

// The same on PostgreSQL and MySQL: the file of one database gives the same file in another one, and
// a second import changes nothing. MySQL takes names that differ only in case for one.
func TestExportStoreProviders_DevicesFileImport(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			source, sourceDB := devicesFileEngine(t)
			seedDevicesFile(t, sourceDB)
			content := fileContent(t, source, true, "json")
			manager := openImportManager(t, providerImportConfig(t, name))
			target := devicesFileEngineOn(t, manager)

			importFile(t, target, content, DevicesImportChoice{})

			assert.Equal(t, string(content), string(fileContent(t, target, true, "json")))
			second := importFile(t, target, content, DevicesImportChoice{})
			assert.Empty(t, second.Different)
			assert.Equal(t, 2, second.SameDevices)

			swapped := strings.NewReplacer("192.0.2.21", "192.0.2.22", "192.0.2.22", "192.0.2.21").Replace(string(content))
			importFile(t, target, []byte(swapped), DevicesImportChoice{ReplaceDevices: []string{"AABBCC000001", "AABBCC000002"}})
			assert.JSONEq(t, swapped, string(fileContent(t, target, true, "json")))

			other := strings.Replace(string(content), `"name": "Plugs"`, `"name": "PLUGS"`, 1)
			_, err := target.ImportDevicesFile(context.Background(), []byte(other), DevicesImportChoice{}, true)
			if name == "mysql" {
				require.ErrorIs(t, err, ErrDevicesFileMistake)
				assert.Contains(t, err.Error(), "another case")
			}
		})
	}
}

// An import writes a device's login from the record it read. A login that another server saves between
// that read and the write must not be lost (ginsys/shelly-manager#957): the file held only the
// marker. SQLite has no row locks and serialises its writers, so this runs on the servers only.
func TestExportStoreProviders_DevicesFileImportTwoServers(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			shared := providerImportConfig(t, name)
			dbA, dbB := openImportManager(t, shared), openImportManager(t, shared)
			engine := devicesFileEngineOn(t, dbA)
			id := addFileDevice(t, dbA, database.Device{
				MAC: "AABBCC000957", IP: "192.0.2.19", Name: "stored",
				Settings: `{"gen":1,"auth_enabled":true,"auth_user":"old","auth_pass":"oldpw"}`,
			})
			other := service.NewService(dbB, &config.Config{})

			// Right before the import writes the device, server B saves a new login. It commits at
			// once or waits for the import's row lock, and the import goes on once B is at its write.
			done := make(chan error, 1)
			atWrite := make(chan struct{})
			var atWriteOnce stdsync.Once
			require.NoError(t, dbB.GetDB().Callback().Update().Before("gorm:update").
				Register("test:server-b-writes", func(*gorm.DB) { atWriteOnce.Do(func() { close(atWrite) }) }))
			fired := false
			require.NoError(t, dbA.GetDB().Callback().Update().Before("gorm:update").
				Register("test:login-on-server-b", func(tx *gorm.DB) {
					if fired || tx.Statement.Table != "devices" {
						return
					}
					fired = true
					go func() { done <- other.UpdateDeviceAuth(id, "new", "newpw") }()
					select {
					case <-atWrite:
					case <-time.After(time.Minute):
						t.Error("server B did not reach its write")
					}
					// Without a row lock server B's write lands within this time.
					select {
					case failed := <-done:
						done <- failed
					case <-time.After(2 * time.Second):
					}
				}))

			importFile(t, engine, []byte("format: shelly-manager-devices\nversion: 1\ndevices:\n"+
				"  - mac: AABBCC000957\n    name: filed\n    address: 192.0.2.19\n    generation: 1\n"+
				"    login: {enabled: true, user: filed, password: '[REDACTED]'}\n"),
				DevicesImportChoice{ReplaceDevices: []string{"AABBCC000957"}})

			require.True(t, fired, "the import did not write the device")
			select {
			case failed := <-done:
				require.NoError(t, failed, "server B")
			case <-time.After(time.Minute):
				t.Fatal("server B's login write did not return")
			}
			stored, err := dbB.GetDevice(id)
			require.NoError(t, err)
			assert.Contains(t, stored.Settings, `"auth_user":"new"`)
			assert.Contains(t, stored.Settings, `"auth_pass":"newpw"`)
		})
	}
}

// Without passwords, an import where they are saved keeps every one of them and changes nothing.
func TestDevicesFileImport_MarkerKeepsTheSavedPassword(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	seedDevicesFile(t, manager)
	saved := string(fileContent(t, engine, true, "json"))

	report := importFile(t, engine, fileContent(t, engine, false, "yaml"), DevicesImportChoice{
		ReplaceDevices: []string{"AABBCC000001"}, ReplaceTemplates: []string{"Home network"},
	})

	assert.Empty(t, report.Different)
	assert.Empty(t, report.NeedPassword)
	assert.Equal(t, saved, string(fileContent(t, engine, true, "json")))
}

// A record that is here and differs changes only where it is chosen.
func TestDevicesFileImport_ReplaceOnlyWhenChosen(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	seedDevicesFile(t, manager)
	saved := string(fileContent(t, engine, true, "json"))
	changed := []byte(strings.NewReplacer("Kitchen plug", "Kettle", `"keep_alive": 60`, `"keep_alive": 45`).Replace(saved))

	report := importFile(t, engine, changed, DevicesImportChoice{})

	assert.Equal(t, saved, string(fileContent(t, engine, true, "json")))
	require.Len(t, report.Different, 2)
	assert.Equal(t, []string{"name"}, report.Different[1].Fields)
	assert.False(t, report.Different[0].Replaced)

	report = importFile(t, engine, changed, DevicesImportChoice{
		ReplaceDevices: []string{"AABBCC000001"}, ReplaceTemplates: []string{"Plugs"},
	})

	assert.Equal(t, string(changed), string(fileContent(t, engine, true, "json")))
	assert.True(t, report.Different[0].Replaced)
	// The name is the one the import wrote.
	assert.Equal(t, []string{"Kettle (AABBCC000001)"}, report.Followers)
	var device database.Device
	require.NoError(t, manager.GetDB().Where("mac = ?", "AABBCC000001").Take(&device).Error)
	assert.Contains(t, device.DesiredConfig, `"keep_alive":45`)
	assert.False(t, device.ConfigApplied)
}

// A check answers what an import would do and leaves no row and no log line.
func TestDevicesFileImport_CheckLeavesNoTrace(t *testing.T) {
	source, sourceDB := devicesFileEngine(t)
	seedDevicesFile(t, sourceDB)
	content := fileContent(t, source, true, "yaml")
	_, manager := devicesFileEngine(t)
	require.NoError(t, manager.GetDB().AutoMigrate(&configuration.DeviceConfig{}))
	log := filepath.Join(t.TempDir(), "check.log")
	logger, err := logging.New(logging.Config{Level: "debug", Format: "text", Output: log})
	require.NoError(t, err)

	report, err := NewSyncEngine(manager, logger).ImportDevicesFile(context.Background(), content, DevicesImportChoice{}, true)

	require.NoError(t, err)
	assert.Len(t, report.NewDevices, 2)
	for _, table := range []any{
		&database.Device{}, &configuration.ConfigTemplate{}, &configuration.DeviceConfig{},
		&configuration.DesiredConfigHistory{},
	} {
		var count int64
		require.NoError(t, manager.GetDB().Model(table).Count(&count).Error)
		assert.Zero(t, count, "%T", table)
	}
	// The line written here shows that the log is read: it is the only one.
	logger.Info("after the check")
	written, err := os.ReadFile(log)
	require.NoError(t, err)
	assert.Contains(t, string(written), "after the check")
	assert.Equal(t, 1, strings.Count(string(written), "\n"), string(written))
}

// Addresses can swap between devices. A new address that the device pages refuse, and one that
// another device here keeps, stop the import.
func TestDevicesFileImport_Addresses(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	seedDevicesFile(t, manager)
	saved := string(fileContent(t, engine, true, "json"))
	all := DevicesImportChoice{ReplaceDevices: []string{"AABBCC000001", "AABBCC000002"}}
	swapped := strings.NewReplacer("192.0.2.21", "192.0.2.22", "192.0.2.22", "192.0.2.21").Replace(saved)

	importFile(t, engine, []byte(swapped), all)

	assert.JSONEq(t, swapped, string(fileContent(t, engine, true, "json")))
	refused := map[string]string{
		"bad address":  "format: shelly-manager-devices\nversion: 1\ndevices:\n  - mac: AABBCC000009\n    address: 'no address'\n",
		"held address": "format: shelly-manager-devices\nversion: 1\ndevices:\n  - mac: AABBCC000009\n    address: 192.0.2.21\n",
	}
	for name, content := range refused {
		_, err := engine.ImportDevicesFile(context.Background(), []byte(content), DevicesImportChoice{}, false)

		require.ErrorIs(t, err, ErrDevicesFileMistake, name)
		assert.Contains(t, err.Error(), "device AABBCC000009, field address", name)
	}
}

// An address that the file does not change is no reason to refuse, and any number of devices have
// none.
func TestDevicesFileImport_UnchangedAndEmptyAddresses(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	id := addFileDevice(t, manager, database.Device{MAC: "AABBCC000001", IP: "no address", Name: "Old"})

	importFile(t, engine, []byte("format: shelly-manager-devices\nversion: 1\ndevices:\n"+
		"  - mac: AABBCC000001\n    name: New\n    address: 'no address'\n"+
		"  - mac: AABBCC000002\n  - mac: AABBCC000003\n"),
		DevicesImportChoice{ReplaceDevices: []string{"AABBCC000001"}})

	stored, err := manager.GetDevice(id)
	require.NoError(t, err)
	assert.Equal(t, "New", stored.Name)
	assert.Equal(t, "no address", stored.IP)
	var count int64
	require.NoError(t, manager.GetDB().Model(&database.Device{}).Count(&count).Error)
	assert.EqualValues(t, 3, count)
}

// An import that cannot ask for the configuration table fails: read as "no table", it would commit
// and leave that table's row behind.
func TestDevicesFileImport_FailsWhenTheTableListCannotBeRead(t *testing.T) {
	source, sourceDB := devicesFileEngine(t)
	seedDevicesFile(t, sourceDB)
	content := fileContent(t, source, true, "yaml")
	target, manager := devicesFileEngine(t)
	require.NoError(t, manager.GetDB().Callback().Row().Before("gorm:row").Register("test:refuse_table_list",
		func(db *gorm.DB) {
			if strings.Contains(db.Statement.SQL.String(), "sqlite_master") {
				db.Statement.SQL.Reset()
				db.Statement.SQL.WriteString("SELECT name FROM no_such_table")
				db.Statement.Vars = nil
			}
		}))

	_, err := target.ImportDevicesFile(context.Background(), content, DevicesImportChoice{}, false)

	require.ErrorContains(t, err, "list the tables")
	var count int64
	require.NoError(t, manager.GetDB().Model(&database.Device{}).Count(&count).Error)
	assert.Zero(t, count)
}

// An import whose first commit lost against a lock runs again from the rows as they are then. The
// file names the user of a login saved between the two tries, so the first try has no password for it
// and the second keeps the saved one. The answer counts the second try only.
func TestExportStoreProviders_DevicesFileImportRepeats(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			shared := providerImportConfig(t, name)
			dbA, dbB := openImportManager(t, shared), openImportManager(t, shared)
			engine := devicesFileEngineOn(t, dbA)
			id := addFileDevice(t, dbA, database.Device{
				MAC: "AABBCC000957", IP: "192.0.2.19", Name: "stored",
				Settings: `{"gen":1,"auth_enabled":true,"auth_user":"old","auth_pass":"oldpw"}`,
			})
			other := service.NewService(dbB, &config.Config{})
			commits := locktest.FailCommits(t, dbA.GetDB(), 1)
			commits.Between = func() { assert.NoError(t, other.UpdateDeviceAuth(id, "new", "newpw")) }

			report := importFile(t, engine, []byte("format: shelly-manager-devices\nversion: 1\ndevices:\n"+
				"  - mac: AABBCC000957\n    name: filed\n    address: 192.0.2.19\n"+
				"    login: {enabled: true, user: new, password: '[REDACTED]'}\n"),
				DevicesImportChoice{ReplaceDevices: []string{"AABBCC000957"}})

			require.Len(t, report.Different, 1)
			assert.Empty(t, report.NeedPassword)
			stored, err := dbB.GetDevice(id)
			require.NoError(t, err)
			assert.Equal(t, "filed", stored.Name)
			assert.Contains(t, stored.Settings, `"auth_pass":"newpw"`)
		})
	}
}

// A written device is past the version a page read it with, has its configuration row and a history
// row of the import. A new device reads as one that was added by hand.
func TestDevicesFileImport_WhatAWriteLeaves(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	seedDevicesFile(t, manager)
	var before database.Device
	require.NoError(t, manager.GetDB().Where("mac = ?", "AABBCC000002").Take(&before).Error)
	linked := uint(7)
	require.NoError(t, manager.GetDB().Create(&configuration.DeviceConfig{
		DeviceID: before.ID, TemplateID: &linked, Config: json.RawMessage(`{}`), SyncStatus: "synced",
	}).Error)

	importFile(t, engine, []byte("format: shelly-manager-devices\nversion: 1\ndevices:\n"+
		"  - mac: AABBCC000002\n    name: Hall\n    address: 192.0.2.22\n    settings: {mqtt: {keep_alive: 90}}\n"+
		"  - mac: AABBCC000003\n    hostname: shelly-attic\n"),
		DevicesImportChoice{ReplaceDevices: []string{"AABBCC000002"}})

	var after, added database.Device
	require.NoError(t, manager.GetDB().Where("mac = ?", "AABBCC000002").Take(&after).Error)
	assert.True(t, after.UpdatedAt.After(before.UpdatedAt))
	assert.Contains(t, after.DesiredConfig, `"keep_alive":90`)
	var rows []configuration.DeviceConfig
	require.NoError(t, manager.GetDB().Where("device_id = ?", after.ID).Find(&rows).Error)
	require.Len(t, rows, 1, "the row is updated in place")
	assert.Equal(t, &linked, rows[0].TemplateID)
	assert.Equal(t, "pending", rows[0].SyncStatus)
	assert.JSONEq(t, after.DesiredConfig, string(rows[0].Config))
	var history configuration.DesiredConfigHistory
	require.NoError(t, manager.GetDB().Where("device_id = ?", after.ID).Order("id desc").Take(&history).Error)
	assert.Equal(t, "import", history.Action)
	require.NoError(t, manager.GetDB().Where("mac = ?", "AABBCC000003").Take(&added).Error)
	assert.Empty(t, added.Status)
	assert.False(t, added.LastSeen.IsZero())
	assert.Equal(t, "shelly-attic", added.Hostname)
}

// A replaced template reaches a device that the file does not name, as a save of the template does.
func TestDevicesFileImport_FollowerOutsideTheFile(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	template := addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Plugs", Scope: "global", Config: json.RawMessage(`{"mqtt":{"keep_alive":60}}`),
	})
	id := addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000001", TemplateIDs: asJSON(t, []uint{template}), DesiredConfig: `{"mqtt":{"keep_alive":60}}`,
	})

	report := importFile(t, engine, []byte("format: shelly-manager-devices\nversion: 1\ntemplates:\n"+
		"  - name: Plugs\n    scope: global\n    settings: {mqtt: {keep_alive: 90}}\n"),
		DevicesImportChoice{ReplaceTemplates: []string{"Plugs"}})

	assert.Equal(t, []string{"AABBCC000001"}, report.Followers)
	stored, err := manager.GetDevice(id)
	require.NoError(t, err)
	assert.Contains(t, stored.DesiredConfig, `"keep_alive":90`)
	assert.False(t, stored.ConfigApplied, "the changed settings wait to be sent")
	var history configuration.DesiredConfigHistory
	require.NoError(t, manager.GetDB().Where("device_id = ?", id).Order("id desc").Take(&history).Error)
	assert.Equal(t, "import", history.Action)
	require.NotNil(t, history.OldDesired)
	require.NotNil(t, history.NewDesired)
	assert.JSONEq(t, `{"mqtt":{"keep_alive":60}}`, *history.OldDesired)
	assert.JSONEq(t, `{"mqtt":{"keep_alive":90}}`, *history.NewDesired)
}

// fileDeviceAnswer answers what a drift check asks of a Gen1 plug. Any other call panics.
type fileDeviceAnswer struct {
	shelly.Client
	raw json.RawMessage
}

func (a fileDeviceAnswer) GetInfo(context.Context) (*shelly.DeviceInfo, error) {
	return &shelly.DeviceInfo{MAC: "AABBCC000001", Generation: 1, Model: "SHPLG-S"}, nil
}

func (a fileDeviceAnswer) GetGeneration() int { return 1 }

func (a fileDeviceAnswer) GetIP() string { return "192.0.2.21" }

func (a fileDeviceAnswer) GetConfig(context.Context) (*shelly.DeviceConfig, error) {
	return &shelly.DeviceConfig{Raw: a.raw}, nil
}

// The configuration routes read an imported device, and its drift check compares the device with what
// the import wrote (ginsys/shelly-manager#411).
func TestDevicesFileImport_ImportedDeviceIsReadAndDriftChecked(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	importFile(t, engine, []byte("format: shelly-manager-devices\nversion: 1\ndevices:\n"+
		"  - mac: AABBCC000001\n    address: 192.0.2.21\n    model: SHPLG-S\n    generation: 1\n"+
		"    settings: {system: {device: {name: tv-office}}, mqtt: {enable: true, server: broker.local, port: 1883}}\n"),
		DevicesImportChoice{})
	var device database.Device
	require.NoError(t, manager.GetDB().Where("mac = ?", "AABBCC000001").Take(&device).Error)
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	routes := configuration.NewService(manager.GetDB(), logger)

	row, err := routes.GetDeviceConfig(device.ID)
	require.NoError(t, err)
	assert.JSONEq(t, device.DesiredConfig, string(row.Config))

	same := `{"name":"tv-office","mqtt":{"enable":true,"server":"broker.local:1883"}}`
	drift, err := routes.DetectDrift(device.ID, fileDeviceAnswer{raw: json.RawMessage(same)})
	require.NoError(t, err)
	assert.Nil(t, drift)

	other := strings.Replace(same, "broker.local", "other.local", 1)
	drift, err = routes.DetectDrift(device.ID, fileDeviceAnswer{raw: json.RawMessage(other)})
	require.NoError(t, err)
	require.NotNil(t, drift)
	assert.Len(t, drift.Differences, 1)
}

// An address that looks like the one a moving device waits on is an address like any other.
func TestDevicesFileImport_PlaceholderTakesNoRealAddress(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	mover := addFileDevice(t, manager, database.Device{MAC: "AABBCC000001", IP: "192.0.2.10"})
	bystander := addFileDevice(t, manager, database.Device{MAC: "AABBCC000002", IP: "import-hold-1"})
	move := func(address string) {
		importFile(t, engine, []byte("format: shelly-manager-devices\nversion: 1\ndevices:\n"+
			"  - mac: AABBCC000001\n    address: "+address+"\n"),
			DevicesImportChoice{ReplaceDevices: []string{"AABBCC000001"}})
	}

	for _, address := range []string{"192.0.2.11", "import-hold-2"} {
		move(address)

		for id, want := range map[uint]string{mover: address, bystander: "import-hold-1"} {
			stored, err := manager.GetDevice(id)
			require.NoError(t, err)
			assert.Equal(t, want, stored.IP)
		}
	}
}

// Two imports that take the same two devices in opposite order both succeed, and each writes both
// devices or neither.
func TestExportStoreProviders_DevicesFileImportOppositeOrder(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			shared := providerImportConfig(t, name)
			dbA := openImportManager(t, shared)
			// PostgreSQL looks for a deadlock after one second, so its lock limit is longer than that.
			if name == "mysql" {
				shared.DSN += "&innodb_lock_wait_timeout=1"
			} else {
				shared.DSN += "?lock_timeout=10000"
			}
			dbB := openImportManager(t, shared)
			engines := []*SyncEngine{devicesFileEngineOn(t, dbA), devicesFileEngineOn(t, dbB)}
			for n, mac := range []string{"AABBCC000001", "AABBCC000002"} {
				addFileDevice(t, dbA, database.Device{MAC: mac, IP: fmt.Sprintf("192.0.2.%d", 21+n), Name: "stored"})
			}
			// Each import waits, holding its first device, until the other holds its own.
			locked := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
			for i, db := range []*database.Manager{dbA, dbB} {
				var once stdsync.Once
				require.NoError(t, db.GetDB().Callback().Query().After("gorm:query").Register("test:meet",
					func(tx *gorm.DB) {
						if tx.Statement.Table != "devices" || !strings.Contains(tx.Statement.SQL.String(), "FOR UPDATE") {
							return
						}
						once.Do(func() {
							close(locked[i])
							select {
							case <-locked[1-i]:
							case <-time.After(30 * time.Second):
								t.Error("the other import never held its first device")
							}
						})
					}))
			}
			entry := func(n int, filed string) string {
				return fmt.Sprintf("  - mac: AABBCC00000%d\n    name: %s\n    address: 192.0.2.%d\n", n, filed, 20+n)
			}
			files := []string{entry(1, "one") + entry(2, "one"), entry(2, "two") + entry(1, "two")}

			var wg stdsync.WaitGroup
			for i, engine := range engines {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, err := engine.ImportDevicesFile(context.Background(),
						[]byte("format: shelly-manager-devices\nversion: 1\ndevices:\n"+files[i]),
						DevicesImportChoice{ReplaceDevices: []string{"AABBCC000001", "AABBCC000002"}}, false)
					assert.NoError(t, err)
				}()
			}
			wg.Wait()

			var names []string
			require.NoError(t, dbA.GetDB().Model(&database.Device{}).Order("mac").Pluck("name", &names).Error)
			require.Len(t, names, 2)
			assert.Contains(t, []string{"one", "two"}, names[0])
			assert.Equal(t, names[0], names[1])
		})
	}
}

// A waiting Send sends what is saved when the device wakes, so an import that changes a device's
// settings ends its send and names it (ginsys/shelly-manager#1221). The read that is waited for goes
// on, and so does the send of a device whose settings stay. A check ends nothing.
func TestDevicesFileImport_ChangedSettingsEndTheWaitingSend(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	checkWaitingSendEnds(t, engine, manager)
}

func TestExportStoreProviders_DevicesFileImportWaitingSend(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			manager := openImportManager(t, providerImportConfig(t, name))
			checkWaitingSendEnds(t, devicesFileEngineOn(t, manager), manager)
		})
	}
}

func checkWaitingSendEnds(t *testing.T, engine *SyncEngine, manager *database.Manager) {
	t.Helper()
	template := addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Plugs", Scope: "global", Config: json.RawMessage(`{"mqtt":{"keep_alive":60}}`),
	})
	db := manager.GetDB()
	// Each device waits: 1 and 4 get new settings, 2 a new name only, 3 follows the replaced template.
	ids := map[int]uint{}
	for n := 1; n <= 4; n++ {
		device := database.Device{MAC: fmt.Sprintf("AABBCC00000%d", n), IP: fmt.Sprintf("192.0.2.%d", 20+n),
			Name: "stored", DesiredConfig: `{"mqtt":{"keep_alive":30}}`, Overrides: `{"mqtt":{"keep_alive":30}}`}
		if n == 3 {
			device.TemplateIDs, device.Overrides = asJSON(t, []uint{template}), ""
			device.DesiredConfig = `{"mqtt":{"keep_alive":60}}`
		}
		ids[n] = addFileDevice(t, manager, device)
		require.NoError(t, database.PressDeviceWait(db, ids[n], "run", n != 4, time.Now(), time.Hour))
		require.NoError(t, db.Model(&database.DeviceWait{}).Where("device_id = ?", ids[n]).
			UpdateColumn("answer", `{"status":500}`).Error)
	}
	content := []byte("format: shelly-manager-devices\nversion: 1\ntemplates:\n" +
		"  - name: Plugs\n    scope: global\n    settings: {mqtt: {keep_alive: 90}}\ndevices:\n" +
		"  - mac: AABBCC000001\n    name: stored\n    address: 192.0.2.21\n    settings: {mqtt: {keep_alive: 45}}\n" +
		"  - mac: AABBCC000002\n    name: renamed\n    address: 192.0.2.22\n    settings: {mqtt: {keep_alive: 30}}\n" +
		"  - mac: AABBCC000004\n    name: stored\n    address: 192.0.2.24\n    settings: {mqtt: {keep_alive: 45}}\n")
	choice := DevicesImportChoice{
		ReplaceDevices:   []string{"AABBCC000001", "AABBCC000002", "AABBCC000004"},
		ReplaceTemplates: []string{"Plugs"},
	}
	waits := func() map[int]database.DeviceWait {
		out := map[int]database.DeviceWait{}
		for n, id := range ids {
			wait, err := database.GetDeviceWait(db, id)
			require.NoError(t, err)
			require.NotNil(t, wait)
			out[n] = *wait
		}
		return out
	}
	before := waits()
	named := []string{"stored (AABBCC000001)", "stored (AABBCC000003)"}

	report, err := engine.ImportDevicesFile(context.Background(), content, choice, true)

	require.NoError(t, err)
	assert.ElementsMatch(t, named, report.SendAgain)
	assert.Equal(t, before, waits(), "a check ends nothing")

	report = importFile(t, engine, content, choice)

	assert.ElementsMatch(t, named, report.SendAgain)
	after := waits()
	for _, n := range []int{1, 3} {
		want := before[n]
		want.Send, want.Answer = false, ""
		assert.Equal(t, want, after[n], "device %d", n)
	}
	for _, n := range []int{2, 4} {
		assert.Equal(t, before[n], after[n], "device %d", n)
	}
}

// A MAC address typed in another form names the saved device.
func TestDevicesFileImport_MACInAnotherForm(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	seedDevicesFile(t, manager)

	report := importFile(t, engine, []byte("format: shelly-manager-devices\nversion: 1\ndevices:\n"+
		"  - mac: 'aa:bb:cc:00:00:02'\n    name: Hallway\n    address: 192.0.2.22\n"), DevicesImportChoice{})

	assert.Empty(t, report.NewDevices)
	require.Len(t, report.Different, 1)
	assert.Equal(t, "AABBCC000002", report.Different[0].Key)
}

// An import that fails at its last step leaves what was there.
func TestDevicesFileImport_FailedRecomputeWritesNothing(t *testing.T) {
	source, sourceDB := devicesFileEngine(t)
	seedDevicesFile(t, sourceDB)
	content := fileContent(t, source, true, "yaml")
	target, manager := devicesFileEngine(t)
	require.NoError(t, manager.GetDB().Callback().Update().Before("gorm:update").Register("test:no_desired_config",
		func(db *gorm.DB) {
			if values, ok := db.Statement.Dest.(map[string]any); ok {
				if _, desired := values["desired_config"]; desired {
					_ = db.AddError(errors.New("no desired configuration today"))
				}
			}
		}))

	_, err := target.ImportDevicesFile(context.Background(), content, DevicesImportChoice{}, false)

	require.ErrorContains(t, err, "recompute device")
	for _, table := range []any{&database.Device{}, &configuration.ConfigTemplate{}} {
		var count int64
		require.NoError(t, manager.GetDB().Model(table).Count(&count).Error)
		assert.Zero(t, count, "%T", table)
	}
}

// A template that is saved under the same name while the import runs is named, not written over.
func TestDevicesFileImport_TemplateSavedMeanwhile(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	saved := false
	require.NoError(t, manager.GetDB().Callback().Create().Before("gorm:create").Register("test:same_name",
		func(db *gorm.DB) {
			if db.Statement.Table != "config_templates" || saved {
				return
			}
			saved = true
			require.NoError(t, db.Session(&gorm.Session{NewDB: true}).Create(&configuration.ConfigTemplate{
				Name: "Plugs", Scope: "global", Config: json.RawMessage(`{}`),
			}).Error)
		}))

	_, err := engine.ImportDevicesFile(context.Background(), []byte("format: shelly-manager-devices\nversion: 1\n"+
		"templates:\n  - name: Plugs\n    scope: global\n    settings: {mqtt: {keep_alive: 60}}\n"),
		DevicesImportChoice{}, false)

	require.ErrorIs(t, err, ErrDevicesFileMistake)
	assert.Contains(t, err.Error(), "template Plugs")
}

// A file with a mistake changes nothing, and the message says where the mistake is, without a value.
func TestDevicesFileImport_MistakesChangeNothing(t *testing.T) {
	source, sourceDB := devicesFileEngine(t)
	seedDevicesFile(t, sourceDB)
	good := string(fileContent(t, source, true, "json"))
	goodYAML := string(fileContent(t, source, true, "yaml"))
	replaced := func(old, new string) string {
		require.Contains(t, good, old)
		return strings.Replace(good, old, new, 1)
	}
	cases := map[string]struct{ content, place string }{
		"no JSON":              {replaced(`"version": 1,`, `"version": 1 Xk9`), "line 3"},
		"no YAML":              {"format: x\n  Xk9: [\n", "line "},
		"other format":         {replaced("shelly-manager-devices", "Xk9"), "format"},
		"later version":        {replaced(`"version": 1,`, `"version": 2,`), "version"},
		"a name twice":         {replaced(`"version": 1,`, `"version": 1, "version": 1,`), "line 3"},
		"a YAML name twice":    {goodYAML + "version: 1\n", "line "},
		"a YAML anchor":        {strings.Replace(goodYAML, "version: 1", "version: &a 1", 1), "line 2"},
		"unknown field":        {replaced(`"name": "Hall"`, `"nmae": "Hall"`), "device AABBCC000002"},
		"wrong type":           {replaced(`"generation": 1`, `"generation": "Xk9"`), "generation"},
		"page mask":            {replaced("login-pw", "********"), "device AABBCC000001"},
		"unknown setting":      {replaced(`"keep_alive": 30`, `"keep_alvie": 30`), "device AABBCC000002"},
		"unknown template":     {replaced(`"Home network",`, `"Xk9 gone",`), "device AABBCC000001"},
		"one MAC twice":        {replaced(`"mac": "AABBCC000002"`, `"mac": "aa:bb:cc:00:00:01"`), "device aa:bb:cc:00:00:01"},
		"one address twice":    {replaced("192.0.2.22", "192.0.2.21"), "address"},
		"a template twice":     {replaced(`"name": "Plugs"`, `"name": "Home network"`), "template Home network"},
		"a scope that is none": {replaced(`"scope": "global"`, `"scope": "Xk9"`), "template Home network"},
	}
	nameless := strings.NewReplacer(`"mac": "AABBCC000002",`, "", `"address": "192.0.2.22",`, "").Replace(good)
	cases["no MAC and no address"] = struct{ content, place string }{nameless, "device 2"}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			engine, manager := devicesFileEngine(t)

			_, err := engine.ImportDevicesFile(context.Background(), []byte(c.content), DevicesImportChoice{}, false)

			require.ErrorIs(t, err, ErrDevicesFileMistake)
			assert.Contains(t, err.Error(), c.place)
			assert.NotContains(t, err.Error(), "Xk9")
			for _, table := range []any{&database.Device{}, &configuration.ConfigTemplate{}} {
				var count int64
				require.NoError(t, manager.GetDB().Model(table).Count(&count).Error)
				assert.Zero(t, count)
			}
		})
	}
}
