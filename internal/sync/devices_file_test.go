package sync

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

func devicesFileEngine(t *testing.T) (*SyncEngine, *database.Manager) {
	t.Helper()
	manager, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	return devicesFileEngineOn(t, manager), manager
}

func devicesFileEngineOn(t *testing.T, manager *database.Manager) *SyncEngine {
	t.Helper()
	require.NoError(t, manager.GetDB().AutoMigrate(&configuration.DeviceConfig{}))
	logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
	require.NoError(t, err)
	return NewSyncEngine(manager, logger)
}

func addFileDevice(t *testing.T, manager *database.Manager, device database.Device) uint {
	t.Helper()
	if device.LastSeen.IsZero() {
		device.LastSeen = time.Now()
	}
	require.NoError(t, manager.AddDevice(&device))
	return device.ID
}

func addFileTemplate(t *testing.T, manager *database.Manager, template configuration.ConfigTemplate) uint {
	t.Helper()
	require.NoError(t, manager.GetDB().Create(&template).Error)
	return template.ID
}

// decodedFile is what a reader of the file gets, in either format.
func decodedFile(t *testing.T, file *DevicesFile, format string) map[string]any {
	t.Helper()
	raw, err := file.Encode(format)
	require.NoError(t, err)
	var out map[string]any
	if format == "json" {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		require.NoError(t, decoder.Decode(&out))
		return out
	}
	require.NoError(t, yaml.Unmarshal(raw, &out))
	return out
}

func asJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	require.NoError(t, err)
	return string(raw)
}

func TestDevicesFile_HoldsDevicesAndTemplates(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	home := addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Home network", Description: "Wi-Fi at home", Scope: "global",
		Config: json.RawMessage(`{"wifi":{"enable":true,"ssid":"ExampleNet"}}`),
	})
	plugs := addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Plugs", Scope: "device_type", DeviceType: "SHPLG-S", Generation: 1, IsDefault: true,
		Config: json.RawMessage(`{"mqtt":{"keep_alive":60}}`), Variables: json.RawMessage(`{"room":"kitchen"}`),
	})
	id := addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000001", IP: "192.0.2.21", Type: "Smart Plug", Name: "Kitchen plug", Description: "Behind the kettle",
		Firmware: "1.14.0", Status: "online",
		Settings:      `{"model":"SHPLG-S","gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"pw","fw_id":"x","mode":"relay"}`,
		TemplateIDs:   asJSON(t, []uint{plugs, 999, home}),
		Overrides:     `{"mqtt":{"id":"kitchen-plug"}}`,
		DesiredConfig: `{"mqtt":{"keep_alive":30}}`,
	})
	require.NoError(t, manager.GetDB().Table("devices").Where("id = ?", id).
		UpdateColumn("hostname", "shellyplug-s-000001").Error)

	file, err := engine.DevicesFile(context.Background(), true)
	require.NoError(t, err)

	assert.Equal(t, "shelly-manager-devices", file.Format)
	assert.Equal(t, 1, file.Version)
	assert.JSONEq(t, `[{
		"mac":"AABBCC000001","name":"Kitchen plug","description":"Behind the kettle","address":"192.0.2.21",
		"hostname":"shellyplug-s-000001","type":"Smart Plug","model":"SHPLG-S","generation":1,
		"login":{"enabled":true,"user":"admin","password":"pw"},
		"templates":["Plugs","Home network"],
		"settings":{"mqtt":{"id":"kitchen-plug"}}
	}]`, asJSON(t, file.Devices))
	assert.JSONEq(t, `[
		{"name":"Home network","description":"Wi-Fi at home","scope":"global",
		 "settings":{"wifi":{"enable":true,"ssid":"ExampleNet"}}},
		{"name":"Plugs","scope":"device_type","device_type":"SHPLG-S","generation":1,"is_default":true,
		 "variables":{"room":"kitchen"},"settings":{"mqtt":{"keep_alive":60}}}
	]`, asJSON(t, file.Templates))
}

// A device with neither templates nor differences holds its saved settings only in the desired
// configuration. A device with only the older row has none: nothing sends that row.
func TestDevicesFile_SavedSettingsWithoutTemplatesOrDifferences(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	addFileDevice(t, manager, database.Device{MAC: "AABBCC000001", DesiredConfig: `{"mqtt":{"keep_alive":30}}`})
	older := addFileDevice(t, manager, database.Device{MAC: "AABBCC000002"})
	require.NoError(t, manager.GetDB().Create(&configuration.DeviceConfig{
		DeviceID: older, Config: json.RawMessage(`{"mqtt":{"keep_alive":90}}`), SyncStatus: "synced",
	}).Error)

	file, err := engine.DevicesFile(context.Background(), true)
	require.NoError(t, err)

	require.Len(t, file.Devices, 2)
	assert.JSONEq(t, `{"mqtt":{"keep_alive":30}}`, asJSON(t, file.Devices[0].Settings))
	assert.Empty(t, file.Devices[1].Settings)
}

// A login that only the older pair holds is the login the server uses, so it is the file's.
func TestDevicesFile_OlderLoginPair(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000001", Settings: `{"auth":{"username":"admin","password":"pw"}}`,
	})

	file, err := engine.DevicesFile(context.Background(), true)
	require.NoError(t, err)

	assert.JSONEq(t, `{"enabled":true,"user":"admin","password":"pw"}`, asJSON(t, file.Devices[0].Login))
}

// The login, model and generation are read as the client reads them, which takes a name in any case.
func TestDevicesFile_LoginAsTheClientReadsIt(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000001",
		// Two names that differ only in case, in a part the client does not read, stop nothing.
		Settings: `{"AUTH_USER":"admin","AUTH_PASS":"pw","Auth_Enabled":true,"Model":"SHSW-1","GEN":1,` +
			`"metadata":{"site":1,"Site":2}}`,
	})

	file, err := engine.DevicesFile(context.Background(), true)
	require.NoError(t, err)

	assert.JSONEq(t, `{"enabled":true,"user":"admin","password":"pw"}`, asJSON(t, file.Devices[0].Login))
	assert.Equal(t, "SHSW-1", file.Devices[0].Model)
	assert.Equal(t, 1, file.Devices[0].Generation)
}

// Template variables are an object or a list of variables. A password is left out of either.
func TestDevicesFile_VariableList(t *testing.T) {
	const word = "Xk9-made-up-word"
	const list = `[{"name":"wifi_password","type":"string","default_value":"` + word + `"},` +
		`{"name":"broker","default_value":"user:` + word + `@192.0.2.7"},{"name":"room","default_value":"hall"},` +
		`{"Name":"ap_password","DEFAULT_VALUE":"` + word + `"},` +
		`{"name":"feed","default_value":"home:pa/` + word + `@broker:1883"}]`
	engine, manager := devicesFileEngine(t)
	addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "List", Scope: "global", Config: json.RawMessage(`{}`), Variables: json.RawMessage(list),
	})

	file, err := engine.DevicesFile(context.Background(), true)
	require.NoError(t, err)
	assert.JSONEq(t, list, asJSON(t, file.Templates[0].Variables))

	file, err = engine.DevicesFile(context.Background(), false)
	require.NoError(t, err)
	assert.JSONEq(t, `[{"name":"wifi_password","type":"string","default_value":"[REDACTED]"},`+
		`{"name":"broker","default_value":"[REDACTED]@192.0.2.7"},{"name":"room","default_value":"hall"},`+
		`{"Name":"ap_password","DEFAULT_VALUE":"[REDACTED]"},`+
		`{"name":"feed","default_value":"[REDACTED]@broker:1883"}]`,
		asJSON(t, file.Templates[0].Variables))

	// Variables that cannot be read are no variables: the template is named.
	require.NoError(t, manager.GetDB().Table("config_templates").Where("name = ?", "List").
		UpdateColumn("variables", `{"room":`).Error)

	_, err = engine.DevicesFile(context.Background(), true)

	require.ErrorIs(t, err, ErrDevicesFileUnreadable)
	assert.Contains(t, err.Error(), `"List"`)
}

// A reader of the older YAML rules takes these texts for something else unless they are quoted, and
// a number keeps every digit it was saved with.
func TestDevicesFile_YAMLForOtherReaders(t *testing.T) {
	long := strings.Repeat("n", 1025)
	engine, manager := devicesFileEngine(t)
	addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Values", Scope: "global", Config: json.RawMessage(`{}`),
		Variables: json.RawMessage(`{"on":"off","at":"12:34","big":9007199254740993.0,"low":1e3,"high":2.5E-7,"` + long + `":1}`),
	})

	file, err := engine.DevicesFile(context.Background(), true)
	require.NoError(t, err)

	raw, err := file.Encode("yaml")
	require.NoError(t, err)
	// A number with an exponent is a number to such a reader only with a point and a signed exponent.
	for _, text := range []string{`"on": "off"`, `at: "12:34"`, `big: 9007199254740993.0`, `low: 1.0e+3`, `high: 2.5e-7`} {
		assert.Contains(t, string(raw), text)
	}
	var out map[string]any
	require.NoError(t, yaml.Unmarshal(raw, &out))
	assert.Contains(t, asJSON(t, out), long)

	raw, err = file.Encode("json")
	require.NoError(t, err)
	assert.Contains(t, string(raw), "9007199254740993.0")
}

// A name that stands twice would lose one of its values without a word.
func TestDevicesFile_RepeatedSettingNamesTheDevice(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000001", Name: "Kitchen plug", Overrides: `{"mqtt":{"enable":true},"mqtt":{"keep_alive":30}}`,
	})

	_, err := engine.DevicesFile(context.Background(), true)

	require.ErrorIs(t, err, ErrDevicesFileUnreadable)
	assert.Contains(t, err.Error(), "Kitchen plug")
}

func TestDevicesFile_WithoutPasswordsHoldsNoPassword(t *testing.T) {
	const word = "Xk9-made-up-word"
	engine, manager := devicesFileEngine(t)
	settings := `{"wifi":{"password":"` + word + `","ap":{"pass":"` + word + `","key":"` + word + `"}},` +
		`"MQTT":{"Server":"user:` + word + `@192.0.2.5","pass":"` + word + `"},` +
		`"auth":{"password":"` + word + `"},"sta":{"paſſword":"` + word + `"},` +
		`"cloud":{"server":"user:` + word + `@192.0.2.6"},"api_tokens":{"` + word + `":true},` +
		`"note":"mqtt://user:` + word + `@192.0.2.8/topic",` +
		// A password that holds "://" is not a scheme, and a Wi-Fi name with ":" and "@" is no address.
		`"sntp":{"server":"user:` + word + `://@192.0.2.9"},"roam":{"ssid":"lab:west@home"},` +
		// A password that holds "/", "?" or "#" ends no URL host. A port and a path are no password.
		`"push":"http://user:pa/` + word + `@192.0.2.9","poll":"http://user:pa?` + word + `@192.0.2.9/in",` +
		`"pull":"http://user:pa#` + word + `@[2001:db8::1]:80","page":"http://192.0.2.9:8443/users/a@example.com",` +
		`"page6":"http://[2001:db8::1]:8443/users/a@example.com",` +
		// An address that starts with "//" is a URL without the name of its scheme.
		`"cdn":"//user:` + word + `@192.0.2.9/a",` +
		// A URL can follow a space or other words.
		`"hint":" http://user:` + word + `@192.0.2.9","memo":"backup at ftp://user:` + word + `@192.0.2.9/x",` +
		`"actions":[{"name":"out_on_url","index":0,"secret_urls":["http://192.0.2.9/` + word + `","http://192.0.2.9/b"]}]}`
	template := addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Secrets", Scope: "global", Config: json.RawMessage(settings),
		Variables: json.RawMessage(`{"wifi_password":{"default_value":"` + word + `"}}`),
	})
	addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000001", Settings: `{"auth_user":"admin","auth_pass":"` + word + `","auth":{"password":"` + word + `"}}`,
		TemplateIDs: asJSON(t, []uint{template}), Overrides: settings,
	})
	addFileDevice(t, manager, database.Device{MAC: "AABBCC000002", DesiredConfig: settings})

	file, err := engine.DevicesFile(context.Background(), false)
	require.NoError(t, err)

	for _, format := range []string{"yaml", "json"} {
		raw, encodeErr := file.Encode(format)
		require.NoError(t, encodeErr)
		assert.NotContains(t, string(raw), word, format)
	}
	assert.Equal(t, RedactedValue, file.Devices[0].Login.Password)
	assert.Equal(t, "admin", file.Devices[0].Login.User)
	assert.Contains(t, asJSON(t, file.Templates[0].Settings), `"secret_urls":["[REDACTED]","[REDACTED]"]`)
	assert.Contains(t, asJSON(t, file.Templates[0].Settings), `"Server":"[REDACTED]@192.0.2.5"`)
	assert.Contains(t, asJSON(t, file.Templates[0].Settings), `"ssid":"lab:west@home"`)
	for _, kept := range []string{
		`"push":"http://[REDACTED]@192.0.2.9"`, `"poll":"http://[REDACTED]@192.0.2.9/in"`,
		`"pull":"http://[REDACTED]@[2001:db8::1]:80"`, `"page":"http://192.0.2.9:8443/users/a@example.com"`,
		`"page6":"http://[2001:db8::1]:8443/users/a@example.com"`, `"cdn":"//[REDACTED]@192.0.2.9/a"`,
		`"hint":" http://[REDACTED]@192.0.2.9"`, `"memo":"backup at ftp://[REDACTED]@192.0.2.9/x"`,
	} {
		assert.Contains(t, asJSON(t, file.Templates[0].Settings), kept)
	}

	open, err := engine.DevicesFile(context.Background(), true)
	require.NoError(t, err)
	assert.Contains(t, asJSON(t, open), word)
}

// Every form of a login in front of an address, as a setting and as a template variable. Xk9 is the
// password. Where a form cannot be told from a login it is masked: the marker costs a person one
// value, a kept login costs the password.
func TestDevicesFile_AddressForms(t *testing.T) {
	const kept = "" // the text stays as it is
	type form struct{ text, setting, variable string }
	both := func(text, shown string) form { return form{text, shown, shown} }
	// Without a scheme a setting is an address only under "server"; a variable can be one anywhere.
	bare := func(text, shown string) form { return form{text, kept, shown} }

	forms := []form{
		both("http://u:Xk9@192.0.2.9", "http://[REDACTED]@192.0.2.9"),
		both("HTTP://u:Xk9@192.0.2.9", "HTTP://[REDACTED]@192.0.2.9"),
		both("//u:Xk9@192.0.2.9", "//[REDACTED]@192.0.2.9"),
		bare("u:Xk9@192.0.2.9", "[REDACTED]@192.0.2.9"),
		// A login of one name can be a token in a URL. Without a scheme it is a user or a mail address.
		both("http://Xk9@192.0.2.9", "http://[REDACTED]@192.0.2.9"),
		both("//Xk9@192.0.2.9/x", "//[REDACTED]@192.0.2.9/x"),
		both("admin@example.com", kept),
		both("http://:Xk9@192.0.2.9", "http://[REDACTED]@192.0.2.9"),
		both("//:Xk9@192.0.2.9", "//[REDACTED]@192.0.2.9"),
		bare(":Xk9@192.0.2.9", "[REDACTED]@192.0.2.9"),
		both("http://@192.0.2.9", kept),
		both("@home", kept),
		// Hosts.
		both("http://u:Xk9@broker", "http://[REDACTED]@broker"),
		both("http://u:Xk9@[2001:db8::1]", "http://[REDACTED]@[2001:db8::1]"),
		both("http://u:Xk9@[2001:db8::1]:80/x", "http://[REDACTED]@[2001:db8::1]:80/x"),
		both("mqtt://u:Xk9@broker.example:8883/x", "mqtt://[REDACTED]@broker.example:8883/x"),
		both("mqtt://u:Xk9@broker.example:", "mqtt://[REDACTED]@broker.example:"),
		// An "@" after a host is part of the path or the query.
		both("http://192.0.2.9:8443/users/a@example.com", kept),
		both("http://broker.example:/users/a@example.net", kept),
		both("http://[2001:db8::1]:8443/users/a@example.com", kept),
		both("http://broker/users/a@example.com", kept),
		both("http://192.0.2.9?to=a@example.com", kept),
		both("http://192.0.2.9#a@example.com", kept),
		// These cannot be told from a password that holds "/".
		both("http://broker:8443/a@example.com", "http://[REDACTED]@example.com"),
		both("http://u:12/Xk9@192.0.2.9", "http://[REDACTED]@192.0.2.9"),
		both("http://u:Xk9@192.0.2.9/a@example.com", "http://[REDACTED]@example.com"),
		both("http://u:p@Xk9/Xk9@192.0.2.9", "http://[REDACTED]@192.0.2.9"),
		// A second address in the same text.
		both("http://broker.example/x http://u:Xk9@192.0.2.9", "http://broker.example/x http://[REDACTED]@192.0.2.9"),
		both("http://proxy.example/?next=http://u:Xk9@192.0.2.9", "http://proxy.example/?next=http://[REDACTED]@192.0.2.9"),
		both("http://u:Xk9@broker.example/x http://v:Xk9@192.0.2.9", "http://[REDACTED]@192.0.2.9"),
		both("http://broker.example http://u:Xk9@192.0.2.9", "http://[REDACTED]@192.0.2.9"),
		// Text in front of the address.
		both(" http://u:Xk9@192.0.2.9", " http://[REDACTED]@192.0.2.9"),
		both("\nhttp://u:Xk9@192.0.2.9", "\nhttp://[REDACTED]@192.0.2.9"),
		both("backup at ftp://u:Xk9@192.0.2.9/x", "backup at ftp://[REDACTED]@192.0.2.9/x"),
		both("url=http://u:Xk9@192.0.2.9", "url=http://[REDACTED]@192.0.2.9"),
		bare(" u:Xk9@192.0.2.9", "[REDACTED]@192.0.2.9"),
		bare("at\nu:Xk9@192.0.2.9", "[REDACTED]@192.0.2.9"),
		// A password that holds "://" is no URL, and a variable of this form cannot be told from a login.
		bare("u:Xk9://@192.0.2.9", "[REDACTED]@192.0.2.9"),
		bare("lab:west@home", "[REDACTED]@home"),
	}
	for _, c := range []string{"/", "?", "#", "@", ":", "%40", " "} {
		login := "u:Xk9" + c + "Xk9@192.0.2.9"
		forms = append(forms, both("http://"+login, "http://[REDACTED]@192.0.2.9"),
			both("//"+login, "//[REDACTED]@192.0.2.9"), bare(login, "[REDACTED]@192.0.2.9"))
	}

	for _, f := range forms {
		for _, place := range []struct {
			variable bool
			shown    string
		}{{false, f.setting}, {true, f.variable}} {
			want := cmp.Or(place.shown, f.text)

			assert.Equal(t, want, withoutAddressLogin("url", f.text, place.variable), "%q variable %v", f.text, place.variable)
		}
		assert.NotContains(t, withoutAddressLogin("server", f.text, false), "Xk9", "%q under server", f.text)
	}
}

// A variable with two names is secret when either names a secret.
func TestDevicesFile_AnyNameOfAVariable(t *testing.T) {
	// A map is walked in a random order, so one run proves nothing.
	for range 50 {
		variable := map[string]any{"name": "ap_password", "Name": "feed", "default_value": "made-up"}

		withoutPasswords("", variable, true)

		require.Equal(t, RedactedValue, variable["default_value"])
	}
}

// What is saved comes out of both formats as it was, so no value is read as another one.
func TestDevicesFile_BothFormatsKeepValues(t *testing.T) {
	const saved = `{"a":"no","b":"1e3","c":"007","d":"","e":"two\nlines","f":4503599627370497,"g":0.1,` +
		`"h":false,"i":0,"j":[],"k":null,"l":{},"m":"  leading\nspace","n":"\ttab\nline","o":"null","p":"~",` +
		`"q":"2026-01-02","r":"yes","s":18446744073709551615,"t":"a\u007f\u0085\u2028b","u":"\n","v":"<&>"}`
	engine, manager := devicesFileEngine(t)
	addFileDevice(t, manager, database.Device{MAC: "001122334455", Name: "007", Overrides: saved})

	file, err := engine.DevicesFile(context.Background(), true)
	require.NoError(t, err)

	for _, format := range []string{"yaml", "json"} {
		devices, ok := decodedFile(t, file, format)["devices"].([]any)
		require.True(t, ok, format)
		device, ok := devices[0].(map[string]any)
		require.True(t, ok, format)
		assert.Equal(t, "001122334455", device["mac"], format)
		assert.Equal(t, "007", device["name"], format)
		assert.JSONEq(t, saved, asJSON(t, device["settings"]), format)
		assert.Contains(t, asJSON(t, device["settings"]), "4503599627370497", format)
	}
}

// A new field of a device or a template is in the file, or it is left out for a stated reason.
func TestDevicesFile_EveryFieldIsCarriedOrLeftOut(t *testing.T) {
	check := func(stored, filed reflect.Type, carried, leftOut map[string]string) {
		for i := 0; i < stored.NumField(); i++ {
			name := stored.Field(i).Name
			in, isCarried := carried[name]
			reason, isLeftOut := leftOut[name]
			assert.True(t, isCarried != isLeftOut, "%s.%s is in the file or left out with a reason", stored.Name(), name)
			if isCarried {
				_, found := filed.FieldByName(in)
				assert.True(t, found, "%s.%s: the file has no field %s", stored.Name(), name, in)
			} else {
				assert.NotEmpty(t, reason, "%s.%s", stored.Name(), name)
			}
		}
	}
	check(reflect.TypeOf(database.Device{}), reflect.TypeOf(FileDevice{}),
		map[string]string{
			"IP": "Address", "MAC": "MAC", "Type": "Type", "Name": "Name", "Description": "Description",
			"Hostname": "Hostname", "Settings": "Login", "TemplateIDs": "Templates", "Overrides": "Settings",
			"DesiredConfig": "Settings",
		},
		map[string]string{
			"ID": "a number of this database", "Firmware": "a reading", "Status": "a reading", "LastSeen": "a reading",
			"CreatedAt": "local", "UpdatedAt": "local", "ConfigApplied": "local state", "PendingReboot": "local state",
			"SettingsSentAt": "local state", "FirstHostname": "a reading", "SearchName": "what a search found",
		})
	check(reflect.TypeOf(configuration.ConfigTemplate{}), reflect.TypeOf(FileTemplate{}),
		map[string]string{
			"Name": "Name", "Description": "Description", "Scope": "Scope", "DeviceType": "DeviceType",
			"Generation": "Generation", "Config": "Settings", "Variables": "Variables", "IsDefault": "IsDefault",
		},
		map[string]string{"ID": "a number of this database", "CreatedAt": "local", "UpdatedAt": "local"})
}

// A stored record that cannot be read fails the file by name, without a value of it.
func TestDevicesFile_UnreadableRecordNamesTheDevice(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	addFileDevice(t, manager, database.Device{MAC: "AABBCC000001", Name: "Kitchen plug", Overrides: `{"pass":"hidden"`})

	_, err := engine.DevicesFile(context.Background(), true)

	require.ErrorIs(t, err, ErrDevicesFileUnreadable)
	assert.Contains(t, err.Error(), "Kitchen plug")
	assert.NotContains(t, err.Error(), "hidden")

	// A second value after the object would be lost without a word.
	require.NoError(t, manager.GetDB().Table("devices").Where("mac = ?", "AABBCC000001").
		UpdateColumn("overrides", `{} {"pass":"hidden"}`).Error)

	_, err = engine.DevicesFile(context.Background(), true)

	require.ErrorIs(t, err, ErrDevicesFileUnreadable)
}

func TestDevicesFileProviders(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			manager := openImportManager(t, providerImportConfig(t, name))
			engine := devicesFileEngineOn(t, manager)
			template := addFileTemplate(t, manager, configuration.ConfigTemplate{
				Name: "Home network", Scope: "global", Config: json.RawMessage(`{"wifi":{"ssid":"ExampleNet"}}`),
			})
			addFileDevice(t, manager, database.Device{
				MAC: "AABBCC000001", IP: "192.0.2.21", Name: "Kitchen plug", TemplateIDs: asJSON(t, []uint{template}),
				Settings: `{"auth_user":"admin","auth_pass":"pw"}`,
			})

			file, err := engine.DevicesFile(context.Background(), false)
			require.NoError(t, err)

			require.Len(t, file.Devices, 1)
			assert.Equal(t, []string{"Home network"}, file.Devices[0].Templates)
			assert.Equal(t, RedactedValue, file.Devices[0].Login.Password)
			require.Len(t, file.Templates, 1)
			assert.JSONEq(t, `{"wifi":{"ssid":"ExampleNet"}}`, asJSON(t, file.Templates[0].Settings))

			// A template that is deleted while the file is read is still in it, with its devices.
			deleted := false
			require.NoError(t, manager.GetDB().Callback().Query().After("gorm:query").Register("test:delete_template",
				func(db *gorm.DB) {
					if db.Statement.Table != "devices" || deleted {
						return
					}
					deleted = true
					other := manager.GetDB().Session(&gorm.Session{NewDB: true})
					require.NoError(t, other.Exec("DELETE FROM config_templates WHERE id = ?", template).Error)
				}))

			file, err = engine.DevicesFile(context.Background(), false)

			require.NoError(t, err)
			require.True(t, deleted)
			assert.Equal(t, []string{"Home network"}, file.Devices[0].Templates)
			assert.Len(t, file.Templates, 1)
		})
	}
}
