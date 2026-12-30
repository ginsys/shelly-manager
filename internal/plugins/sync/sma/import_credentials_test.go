package sma

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/sync"
)

const loginMAC = "A1B2C3D4E5F6"

// archiveOf writes an archive that holds one device with exactly these settings. The plugin writes
// it, not the engine, so it can hold the older login form that the engine export no longer hands on
// (ginsys/shelly-manager#1210).
func (f *persistFixture) archiveOf(t *testing.T, settings string, excludeSensitive bool) string {
	t.Helper()
	var document map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(settings), &document))
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	plugin := NewPlugin().(*SMAPlugin)
	require.NoError(t, plugin.Initialize(logger))
	plugin.exportBaseDir = f.dir
	result, err := plugin.Export(context.Background(), &sync.ExportData{Devices: []sync.DeviceData{{
		ID: 1, MAC: loginMAC, IP: "192.0.2.30", Type: "Smart Plug", Name: "login", Status: "online",
		Settings: document,
	}}, Metadata: sync.ExportMetadata{DatabaseType: f.db.GetProvider().Name()}}, sync.ExportConfig{Config: map[string]interface{}{
		"output_path": f.dir, "exclude_sensitive": excludeSensitive,
	}})
	require.NoError(t, err)
	return result.OutputPath
}

// A forced import of an archive that holds the login in the older nested settings.auth form stores
// it in the newer form. Where the archive hides it, the login stored now stays, user and password
// (ginsys/shelly-manager#1210, and a review finding on ginsys/shelly-manager#378).
func TestForcedImportOfAnOlderLogin(t *testing.T) {
	const (
		older    = `{"gen":1,"auth":{"username":"admin","password":"archived"}}`
		searched = `{"gen":1,"auth_enabled":true,"auth_user":"found","auth_pass":"newpw"}`
		keptNew  = `{"gen":1,"auth_enabled":true,"auth_user":"found","auth_pass":"newpw"}`
		restored = `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"archived"}`
	)
	cases := []struct {
		name, stored, archived string
		hidden                 bool
		want                   string
	}{
		{"hidden, over a login the search found", searched, older, true, keptNew},
		{"hidden, over a stored older login", `{"gen":1,"auth":{"username":"found","password":"newpw"}}`,
			older, true, keptNew},
		{"hidden, over a stored record with both forms",
			`{"gen":1,"auth_enabled":true,"auth_user":"found","auth_pass":"newpw",` +
				`"auth":{"username":"admin","password":"stale"}}`, older, true, keptNew},
		{"hidden pair and hidden flat keys", searched,
			`{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"archived",` +
				`"auth":{"username":"admin","password":"archived"}}`, true, keptNew},
		{"hidden flag true beside a stored login",
			`{"gen":1,"auth":true,"auth_enabled":true,"auth_user":"found","auth_pass":"newpw"}`,
			`{"gen":1,"auth":true}`, true,
			`{"gen":1,"auth":true,"auth_enabled":true,"auth_user":"found","auth_pass":"newpw"}`},
		{"hidden flag false beside a stored login",
			`{"gen":1,"auth":false,"auth_enabled":true,"auth_user":"found","auth_pass":"newpw"}`,
			`{"gen":1,"auth":false}`, true,
			`{"gen":1,"auth":false,"auth_enabled":true,"auth_user":"found","auth_pass":"newpw"}`},
		{"hidden, over a record with no login", `{"gen":1}`, older, true, `{"gen":1}`},
		{"readable, over a login the search found", searched, older, false, restored},
		{"readable, over a record with no login", `{"gen":1}`, older, false, restored},
		{"two forms that differ: the flat keys win", `{"gen":1}`,
			`{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"archived",` +
				`"auth":{"username":"admin","password":"stale"}}`, false, restored},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newPersistFixture(t)
			require.NoError(t, f.db.AddDevice(&database.Device{
				IP: "192.0.2.30", MAC: loginMAC, Type: "Smart Plug", Name: "login",
				Status: "online", Settings: tc.stored,
			}))

			_, err := f.importFile(t, f.archiveOf(t, tc.archived, tc.hidden),
				sync.ImportOptions{ForceOverwrite: true})
			require.NoError(t, err)

			var device database.Device
			require.NoError(t, f.db.GetDB().Where("mac = ?", loginMAC).First(&device).Error)
			assert.JSONEq(t, tc.want, device.Settings)
		})
	}
}
