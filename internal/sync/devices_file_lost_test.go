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

// A file of a server with lost values names each place under need_password, in an empty installation
// and on the same one with the device replaced. An import that replaces nothing keeps the marks.
func TestDevicesFileImport_LostValues(t *testing.T) {
	const settings = `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"enc:lost"}`
	source, sourceDB := devicesFileEngine(t)
	addFileDevice(t, sourceDB, database.Device{
		MAC: "AABBCC000001", IP: "192.0.2.21", Name: "plug", Settings: settings,
		Overrides: `{"mqtt":{"server":"192.0.2.5","pass":"enc:lost"}}`,
	})
	content := fileContent(t, source, true, "json")
	// A place names the device and the field. How it writes the device is not what this test holds.
	assertPlaces := func(places []string, when string) {
		t.Helper()
		require.Len(t, places, 2, when)
		assert.Regexp(t, `^device .*AABBCC000001\)?: login\.password$`, places[0], when)
		assert.Regexp(t, `^device .*AABBCC000001\)?: settings\.mqtt\.pass$`, places[1], when)
	}

	target, _ := devicesFileEngine(t)
	assertPlaces(importFile(t, target, content, DevicesImportChoice{}).NeedPassword, "empty installation")

	stored := func() database.Device {
		var device database.Device
		require.NoError(t, sourceDB.GetDB().First(&device).Error)
		return device
	}
	before := stored()
	importFile(t, source, content, DevicesImportChoice{})
	assert.Equal(t, before, stored(), "nothing replaced")

	renamed := []byte(strings.Replace(string(content), `"plug"`, `"renamed"`, 1))
	report := importFile(t, source, renamed, DevicesImportChoice{ReplaceDevices: []string{"AABBCC000001"}})
	assertPlaces(report.NeedPassword, "device replaced")
	assert.NotContains(t, stored().Settings+stored().Overrides, RedactedValue)
}

// ginsys/shelly-manager#1220: the devices file says that a password belongs where a lost or still
// encrypted value is, with and without passwords, so an import fills no place with one and leaves
// none out in silence.
func TestDevicesFile_MarksLostValues(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	id := addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Home", Scope: "global",
		Config: json.RawMessage(`{"wifi":{"ssid":"ExampleNet","password":"enc:lost"},` +
			`"actions":[{"name":"out_on_url","index":0,"secret_urls":["enc:lost"]}]}`),
		Variables: json.RawMessage(`{"room":"kitchen","secret":"enc:lost"}`),
	})
	addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000001", Name: "plug", TemplateIDs: asJSON(t, []uint{id}),
		Settings:  `{"auth_enabled":true,"auth_user":"admin","auth_pass":"enc:lost"}`,
		Overrides: `{"mqtt":{"server":"192.0.2.5","pass":"enc:v1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=="}}`,
	})

	// A text that is the whole of the variables.
	addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Whole", Scope: "global", Config: json.RawMessage(`{}`), Variables: json.RawMessage(`"enc:lost"`),
	})

	for _, includePasswords := range []bool{true, false} {
		file, err := engine.DevicesFile(context.Background(), includePasswords)
		require.NoError(t, err)

		assert.NotContains(t, asJSON(t, file), "enc:", "%v", includePasswords)
		require.Len(t, file.Devices, 1)
		assert.JSONEq(t, `{"enabled":true,"user":"admin","password":"[REDACTED]"}`, asJSON(t, file.Devices[0].Login))
		assert.JSONEq(t, `{"mqtt":{"server":"192.0.2.5","pass":"[REDACTED]"}}`, asJSON(t, file.Devices[0].Settings))
		require.Len(t, file.Templates, 2)
		assert.JSONEq(t, `"[REDACTED]"`, asJSON(t, file.Templates[1].Variables))
		assert.JSONEq(t, `{"wifi":{"ssid":"ExampleNet","password":"[REDACTED]"},`+
			`"actions":[{"name":"out_on_url","index":0,"secret_urls":["[REDACTED]"]}]}`,
			asJSON(t, file.Templates[0].Settings))
		assert.JSONEq(t, `{"room":"kitchen","secret":"[REDACTED]"}`, asJSON(t, file.Templates[0].Variables))
	}
}
