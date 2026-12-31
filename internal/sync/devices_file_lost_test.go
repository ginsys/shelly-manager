package sync

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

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

	for _, includePasswords := range []bool{true, false} {
		file, err := engine.DevicesFile(context.Background(), includePasswords)
		require.NoError(t, err)

		assert.NotContains(t, asJSON(t, file), "enc:", "%v", includePasswords)
		require.Len(t, file.Devices, 1)
		assert.JSONEq(t, `{"enabled":true,"user":"admin","password":"[REDACTED]"}`, asJSON(t, file.Devices[0].Login))
		assert.JSONEq(t, `{"mqtt":{"server":"192.0.2.5","pass":"[REDACTED]"}}`, asJSON(t, file.Devices[0].Settings))
		require.Len(t, file.Templates, 1)
		assert.JSONEq(t, `{"wifi":{"ssid":"ExampleNet","password":"[REDACTED]"},`+
			`"actions":[{"name":"out_on_url","index":0,"secret_urls":["[REDACTED]"]}]}`,
			asJSON(t, file.Templates[0].Settings))
		assert.JSONEq(t, `{"room":"kitchen","secret":"[REDACTED]"}`, asJSON(t, file.Templates[0].Variables))
	}
}
