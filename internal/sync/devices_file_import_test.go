package sync

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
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
	assert.Equal(t, []string{"AABBCC000001"}, report.Followers)
	var device database.Device
	require.NoError(t, manager.GetDB().Where("mac = ?", "AABBCC000001").Take(&device).Error)
	assert.Contains(t, device.DesiredConfig, `"keep_alive":45`)
	assert.False(t, device.ConfigApplied)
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
			assert.NotContains(t, err.Error(), "Xk9 1")
			for _, table := range []any{&database.Device{}, &configuration.ConfigTemplate{}} {
				var count int64
				require.NoError(t, manager.GetDB().Model(table).Count(&count).Error)
				assert.Zero(t, count)
			}
		})
	}
}
