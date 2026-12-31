package sync

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	stdsync "sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
)

const fileHead = "format: shelly-manager-devices\nversion: 1\n"

// refused imports content and returns the message of the mistake it must be.
func refused(t *testing.T, engine *SyncEngine, content string, choice DevicesImportChoice) string {
	t.Helper()
	_, err := engine.ImportDevicesFile(context.Background(), []byte(content), choice, false)
	require.ErrorIs(t, err, ErrDevicesFileMistake)
	return err.Error()
}

// A password goes to another service where the port, the certificate or the server name check of
// its server changes, as a rollback reads it.
func TestResolveDevicesFile_AnotherService(t *testing.T) {
	const saved = `{"settings":{"mqtt":{"server":"192.0.2.5","port":1883,"ssl_ca":"ca.pem","enable_sni":false,"pass":"mqtt-pw"}}}`
	file := strings.Replace(saved, "mqtt-pw", RedactedValue, 1)
	for field, change := range map[string][2]string{
		"port":       {`"port":1883`, `"port":1884`},
		"ssl_ca":     {`"ssl_ca":"ca.pem"`, `"ssl_ca":"*"`},
		"enable_sni": {`"enable_sni":false`, `"enable_sni":true`},
	} {
		got, _, lost, need := resolveDevice(t, strings.Replace(file, change[0], change[1], 1), saved)

		assert.NotContains(t, got, "mqtt-pw", field)
		assert.Equal(t, []string{"settings.mqtt.pass: the " + field + " changed, so type its password"}, need)
		assert.Equal(t, []string{"settings.mqtt.pass"}, lost, field)
	}
}

// A saved password is lost where its own place no longer holds it, also when another place has the
// same text. In a list, whose entries can move, the text anywhere in that list counts.
func TestResolveDevicesFile_LostByPlace(t *testing.T) {
	_, _, lost, _ := resolveDevice(t,
		`{"login":{"enabled":true,"user":"admin"},"settings":{"mqtt":{"server":"192.0.2.5","pass":"[REDACTED]"}}}`,
		`{"login":{"enabled":true,"user":"admin","password":"same-pw"},"settings":{"mqtt":{"server":"192.0.2.5","pass":"same-pw"}}}`)

	assert.Equal(t, []string{"login.password"}, lost)

	_, _, lost, _ = resolveDevice(t,
		`{"settings":{"nets":[{"ssid":"two","pass":"[REDACTED]"},{"ssid":"one","pass":"[REDACTED]"}]}}`,
		`{"settings":{"nets":[{"ssid":"one","pass":"one-pw"},{"ssid":"two","pass":"two-pw"}]}}`)

	assert.Empty(t, lost)
}

// A choice that names no record of the file, or two, is refused and names it. A MAC address is
// compared in the form it is stored in. A choice for a record that is equal is no mistake, so the
// same import can be sent twice.
func TestDevicesFileImport_Choices(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	seedDevicesFile(t, manager)
	addFileDevice(t, manager, database.Device{IP: "AABBCC000001", Name: "Odd host"})
	saved := string(fileContent(t, engine, true, "json"))

	for name, choice := range map[string]DevicesImportChoice{
		"AABBCC000009": {ReplaceDevices: []string{"AABBCC000009"}},
		"Plgs":         {ReplaceTemplates: []string{"Plgs"}},
	} {
		assert.Contains(t, refused(t, engine, saved, choice), name)
	}

	changed := strings.NewReplacer("Kitchen plug", "Kettle", "Odd host", "Other").Replace(saved)
	message := refused(t, engine, changed, DevicesImportChoice{ReplaceDevices: []string{"AABBCC000001"}})
	assert.Contains(t, message, "AABBCC000001 fits two records")
	assert.Equal(t, saved, string(fileContent(t, engine, true, "json")))

	choice := DevicesImportChoice{ReplaceDevices: []string{"aa:bb:cc:00:00:01"}}
	report := importFile(t, engine, []byte(changed), choice)

	stored, err := manager.GetDeviceByMAC("AABBCC000001")
	require.NoError(t, err)
	assert.Equal(t, "Kettle", stored.Name)
	assert.Len(t, report.Different, 2)

	again := importFile(t, engine, []byte(changed), choice)
	assert.Len(t, again.Different, 1, "only the record that was not chosen")
	assert.Equal(t, report.SameDevices+1, again.SameDevices)
}

// A place without a password is named also where the record is as the one saved here, so a second
// check says it too.
func TestDevicesFileImport_NeedPasswordOfAnEqualRecord(t *testing.T) {
	engine, _ := devicesFileEngine(t)
	content := []byte(fileHead +
		"templates:\n  - name: Net\n    scope: global\n    settings: {wifi: {ssid: net, password: '[REDACTED]'}}\n" +
		"devices:\n  - mac: AABBCC000001\n    generation: 1\n    login: {enabled: true, user: admin, password: '[REDACTED]'}\n")
	first := importFile(t, engine, content, DevicesImportChoice{})
	require.Len(t, first.NeedPassword, 2)

	second := importFile(t, engine, content, DevicesImportChoice{})

	assert.Equal(t, 1, second.SameDevices)
	assert.Equal(t, 1, second.SameTemplates)
	assert.Equal(t, first.NeedPassword, second.NeedPassword)
}

// A setting that the send cannot read is refused, not saved and then left out.
func TestDevicesFileImport_SettingTheSendCannotRead(t *testing.T) {
	engine, _ := devicesFileEngine(t)
	// JSON, which keeps the number as it is written.
	for name, list := range map[string]string{
		"device AABBCC000001": `"devices":[{"mac":"AABBCC000001","settings":{"mqtt":{"keep_alive":6e1}}}]`,
		"template Plugs":      `"templates":[{"name":"Plugs","scope":"global","settings":{"mqtt":{"keep_alive":6e1}}}]`,
	} {
		message := refused(t, engine, `{"format":"shelly-manager-devices","version":1,`+list+`}`, DevicesImportChoice{})

		assert.Contains(t, message, name)
		assert.Contains(t, message, "mqtt.keep_alive")
	}
}

// A device without settings of its own keeps none, so it is still read as before. A change of the
// model leaves what the file does not hold.
func TestDevicesFileImport_ClientSettings(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	other := addFileDevice(t, manager, database.Device{MAC: "AABBCC000002", Settings: `{"gen":1,"auth":true,"mode":"relay"}`})
	legacy := addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000003", Settings: `{"gen":1,"auth":{"username":"admin","password":"old-pw","realm":"home"}}`,
	})

	importFile(t, engine, []byte(fileHead+"devices:\n  - mac: AABBCC000001\n    name: New\n"+
		"  - mac: AABBCC000002\n    generation: 1\n    model: SHPLG-S\n"+
		"  - mac: AABBCC000003\n    generation: 1\n    model: SHPLG-S\n"+
		"    login: {enabled: true, user: admin, password: old-pw}\n"),
		DevicesImportChoice{ReplaceDevices: []string{"AABBCC000002", "AABBCC000003"}})

	added, err := manager.GetDeviceByMAC("AABBCC000001")
	require.NoError(t, err)
	assert.Empty(t, added.Settings)
	stored, err := manager.GetDevice(other)
	require.NoError(t, err)
	assert.JSONEq(t, `{"gen":1,"model":"SHPLG-S","auth":true,"mode":"relay"}`, stored.Settings)
	stored, err = manager.GetDevice(legacy)
	require.NoError(t, err)
	assert.JSONEq(t, `{"gen":1,"model":"SHPLG-S","auth":{"realm":"home"},
		"auth_enabled":true,"auth_user":"admin","auth_pass":"old-pw"}`, stored.Settings)
}

// A name or an address cannot be the marker, and a name and a description keep the limits of the
// device pages.
func TestDevicesFileImport_IdentityAndLimits(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	long := strings.Repeat("d", 501)
	for name, c := range map[string]struct{ content, place string }{
		"MAC":           {"devices:\n  - mac: '[REDACTED]'\n", "device 1"},
		"address":       {"devices:\n  - mac: AABBCC000001\n    address: '[REDACTED]'\n", "device AABBCC000001"},
		"device name":   {"devices:\n  - mac: AABBCC000001\n    name: 'x [REDACTED]'\n", "device AABBCC000001"},
		"template name": {"templates:\n  - name: '[REDACTED]'\n    scope: global\n", "[REDACTED]"},
		"description":   {"devices:\n  - mac: AABBCC000001\n    description: " + long + "\n", "field description"},
		"a NUL":         {"devices:\n  - mac: AABBCC000001\n    name: \"a\\0b\"\n", "field name"},
	} {
		assert.Contains(t, refused(t, engine, fileHead+c.content, DevicesImportChoice{}), c.place, name)
	}

	// A longer description that is saved here already is no reason to refuse its own file.
	id := addFileDevice(t, manager, database.Device{MAC: "AABBCC000002", Name: "old", Description: long})
	importFile(t, engine, []byte(fileHead+"devices:\n  - mac: AABBCC000002\n    name: new\n    description: "+long+"\n"),
		DevicesImportChoice{ReplaceDevices: []string{"AABBCC000002"}})
	stored, err := manager.GetDevice(id)
	require.NoError(t, err)
	assert.Equal(t, "new", stored.Name)
}

// An address that another device here has names that device, so it can be chosen too.
func TestDevicesFileImport_AddressNamesItsHolder(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	addFileDevice(t, manager, database.Device{MAC: "AABBCC000001", IP: "192.0.2.10", Name: "Hall"})

	message := refused(t, engine, fileHead+"devices:\n  - mac: AABBCC000002\n    address: 192.0.2.10\n",
		DevicesImportChoice{})

	assert.Contains(t, message, "AABBCC000001")
}

// An import makes an applied device, and one that follows a replaced template, wait to be sent. A
// check leaves both as they are.
func TestDevicesFileImport_AppliedBecomesPending(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	template := addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Plugs", Scope: "global", Config: json.RawMessage(`{"mqtt":{"keep_alive":60}}`),
	})
	addFileDevice(t, manager, database.Device{MAC: "AABBCC000001", Overrides: `{"mqtt":{"keep_alive":30}}`,
		DesiredConfig: `{"mqtt":{"keep_alive":30}}`})
	addFileDevice(t, manager, database.Device{MAC: "AABBCC000002", TemplateIDs: asJSON(t, []uint{template}),
		DesiredConfig: `{"mqtt":{"keep_alive":60}}`})
	require.NoError(t, manager.GetDB().Model(&database.Device{}).Where("1 = 1").
		UpdateColumn("config_applied", true).Error)
	content := []byte(fileHead + "templates:\n  - name: Plugs\n    scope: global\n    settings: {mqtt: {keep_alive: 90}}\n" +
		"devices:\n  - mac: AABBCC000001\n    settings: {mqtt: {keep_alive: 45}}\n")
	choice := DevicesImportChoice{ReplaceDevices: []string{"AABBCC000001"}, ReplaceTemplates: []string{"Plugs"}}
	applied := func() []bool {
		var states []bool
		require.NoError(t, manager.GetDB().Model(&database.Device{}).Order("mac").Pluck("config_applied", &states).Error)
		return states
	}

	_, err := engine.ImportDevicesFile(context.Background(), content, choice, true)
	require.NoError(t, err)
	assert.Equal(t, []bool{true, true}, applied())

	importFile(t, engine, content, choice)
	assert.Equal(t, []bool{false, false}, applied())
}

// The older login pair goes in any spelling, as the client reads it in any spelling.
func TestDevicesFileImport_OlderPairInAnyCase(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	id := addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000001", Settings: `{"gen":1,"Auth":{"Username":"admin","Password":"old-pw"}}`,
	})

	report := importFile(t, engine, []byte(fileHead+"devices:\n  - mac: AABBCC000001\n    generation: 1\n"),
		DevicesImportChoice{ReplaceDevices: []string{"AABBCC000001"}})

	assert.Equal(t, []string{"login.password"}, report.Different[0].LostPasswords)
	stored, err := manager.GetDevice(id)
	require.NoError(t, err)
	assert.NotContains(t, stored.Settings, "old-pw")
}

// A record without a MAC address in the file can be chosen by its address, and also by the MAC
// address of the device here that has it, which the answer names.
func TestDevicesFileImport_ChoiceByTheFileAddress(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	id := addFileDevice(t, manager, database.Device{MAC: "AABBCC000001", IP: "192.0.2.10", Name: "old"})
	for name, key := range map[string]string{"by address": "192.0.2.10", "by MAC": "aa:bb:cc:00:00:01"} {
		importFile(t, engine, []byte(fileHead+"devices:\n  - address: 192.0.2.10\n    name: "+name+"\n"),
			DevicesImportChoice{ReplaceDevices: []string{key}})

		stored, err := manager.GetDevice(id)
		require.NoError(t, err)
		assert.Equal(t, name, stored.Name)
	}
}

// A holder of an address whose MAC is none is named by its number, so its text stays out.
func TestDevicesFileImport_AddressHolderWithoutAMAC(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	id := addFileDevice(t, manager, database.Device{MAC: "user:pa55@host", IP: "192.0.2.10"})

	message := refused(t, engine, fileHead+"devices:\n  - mac: AABBCC000002\n    address: 192.0.2.10\n",
		DevicesImportChoice{})

	assert.NotContains(t, message, "pa55")
	assert.Contains(t, message, fmt.Sprintf("the device %d here", id))
}

// The scope is checked on the template as it is written, after the marker is taken out.
func TestDevicesFileImport_ScopeOfTheWrittenTemplate(t *testing.T) {
	engine, _ := devicesFileEngine(t)

	message := refused(t, engine,
		fileHead+"templates:\n  - name: Plugs\n    scope: device_type\n    device_type: '[REDACTED]'\n",
		DevicesImportChoice{})

	assert.Contains(t, message, "field scope")
}

// A login needs a generation, from the file or saved here: the client refuses settings without one.
func TestDevicesFileImport_LoginNeedsAGeneration(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	id := addFileDevice(t, manager, database.Device{
		MAC:      "AABBCC000001",
		Settings: `{"gen":2,"auth_enabled":true,"auth_user":"admin","auth_pass":"old-pw"}`,
	})
	addFileDevice(t, manager, database.Device{MAC: "AABBCC000002"})
	login := "    login: {enabled: true, user: admin, password: new-pw}\n"
	for mac, choice := range map[string]DevicesImportChoice{
		"AABBCC000002": {ReplaceDevices: []string{"AABBCC000002"}}, // saved here
		"AABBCC000003": {},                                         // new
	} {
		message := refused(t, engine, fileHead+"devices:\n  - mac: "+mac+"\n"+login, choice)

		assert.Contains(t, message, "field generation", mac)
	}

	importFile(t, engine, []byte(fileHead+"devices:\n  - mac: AABBCC000001\n"+login),
		DevicesImportChoice{ReplaceDevices: []string{"AABBCC000001"}})

	stored, err := manager.GetDevice(id)
	require.NoError(t, err)
	assert.JSONEq(t, `{"gen":2,"auth_enabled":true,"auth_user":"admin","auth_pass":"new-pw"}`, stored.Settings)
}

// An empty list or object of variables is none, as what is saved is read.
func TestDevicesFileImport_EmptyVariables(t *testing.T) {
	engine, _ := devicesFileEngine(t)
	for name, variables := range map[string]string{"List": "[]", "Object": "{}"} {
		content := []byte(fileHead + "templates:\n  - name: " + name + "\n    scope: global\n    variables: " + variables + "\n")
		importFile(t, engine, content, DevicesImportChoice{})

		again := importFile(t, engine, content, DevicesImportChoice{})

		assert.Empty(t, again.Different, name)
	}
}

// In a list, each saved password needs a place of its own: two equal ones and one left is one lost.
func TestResolveDevicesFile_LostInAListByCount(t *testing.T) {
	_, _, lost, _ := resolveDevice(t,
		`{"settings":{"nets":[{"ssid":"one","pass":"[REDACTED]"}]}}`,
		`{"settings":{"nets":[{"ssid":"one","pass":"same-pw"},{"ssid":"two","pass":"same-pw"}]}}`)

	assert.Equal(t, []string{"settings.nets[1].pass"}, lost)
}

// A login that is on and has no password is named, unless the device is not chosen.
func TestDevicesFileImport_NeedPasswordOfAnEmptyLogin(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	addFileDevice(t, manager, database.Device{
		MAC:      "AABBCC000001",
		Settings: `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"old-pw"}`,
	})
	content := []byte(fileHead +
		"devices:\n  - mac: AABBCC000001\n    generation: 1\n    login: {enabled: true, user: admin}\n" +
		"  - mac: AABBCC000002\n    generation: 1\n    login: {enabled: true, user: admin}\n" +
		"  - mac: AABBCC000003\n    generation: 1\n    login: {enabled: false, user: admin}\n")

	unchosen, err := engine.ImportDevicesFile(context.Background(), content, DevicesImportChoice{}, true)
	require.NoError(t, err)
	chosen := importFile(t, engine, content, DevicesImportChoice{ReplaceDevices: []string{"AABBCC000001"}})

	assert.Equal(t, []string{"device AABBCC000002: login.password"}, unchosen.NeedPassword)
	assert.Equal(t, []string{
		"device AABBCC000001: login.password", "device AABBCC000002: login.password",
	}, chosen.NeedPassword)
}

// The login goes to a device only after it showed its stored MAC address, so it stays where the file
// gives that device another address.
func TestDevicesFileImport_LoginStaysAtANewAddress(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	id := addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000001", IP: "192.0.2.10",
		Settings: `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"old-pw"}`,
	})

	importFile(t, engine, []byte(fileHead+"devices:\n  - mac: AABBCC000001\n    address: 192.0.2.20\n"+
		"    generation: 1\n    login: {enabled: true, user: admin, password: '[REDACTED]'}\n"),
		DevicesImportChoice{ReplaceDevices: []string{"AABBCC000001"}})

	stored, err := manager.GetDevice(id)
	require.NoError(t, err)
	assert.Equal(t, "192.0.2.20", stored.IP)
	assert.Contains(t, stored.Settings, "old-pw")
}

// A template whose settings cannot be read gives the devices computed here nothing, so the answer
// names it, without a value of it.
func TestDevicesFileImport_UnreadableTemplate(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Broken", Scope: "global", Config: json.RawMessage(`{"mqtt":{"port":"made-up-word"}}`),
	})
	content := []byte(fileHead + "devices:\n  - mac: AABBCC000001\n    templates: [Broken]\n" +
		"  - mac: AABBCC000002\n    templates: [Broken]\n")

	for _, checkOnly := range []bool{true, false} {
		report, err := engine.ImportDevicesFile(context.Background(), content, DevicesImportChoice{}, checkOnly)
		require.NoError(t, err)

		assert.Equal(t, []string{"Broken"}, report.UnreadableTemplates)
		assert.NotContains(t, asJSON(t, report), "made-up-word")
	}
}

// The answer names a device as a person knows it: its name, then the key that chooses it.
func TestDevicesFileImport_AnswerNamesDevices(t *testing.T) {
	engine, _ := devicesFileEngine(t)
	report := importFile(t, engine, []byte(fileHead+"devices:\n"+
		"  - mac: AABBCC000001\n    name: Kitchen plug\n    generation: 1\n    login: {enabled: true, user: admin}\n"+
		"  - mac: AABBCC000002\n    name: AABBCC000002\n"+
		"  - address: 192.0.2.23\n"), DevicesImportChoice{})

	assert.Equal(t, []string{"Kitchen plug (AABBCC000001)", "AABBCC000002", "192.0.2.23"}, report.NewDevices)
	assert.Equal(t, []string{"device Kitchen plug (AABBCC000001): login.password"}, report.NeedPassword)
}

// A follower that no replace_devices entry can choose is named by its number, as a mistake names it.
func TestDevicesFileImport_FollowerWithoutAddress(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	home := addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Home", Scope: "global", Config: json.RawMessage(`{}`),
	})
	id := addFileDevice(t, manager, database.Device{Name: "Kitchen", TemplateIDs: asJSON(t, []uint{home})})

	report := importFile(t, engine, []byte(fileHead+
		"templates:\n  - name: Home\n    scope: global\n    description: new\n"),
		DevicesImportChoice{ReplaceTemplates: []string{"Home"}})

	assert.Equal(t, []string{fmt.Sprintf("Kitchen (device %d)", id)}, report.Followers)
}

// A device without a model is checked against its type, as the configuration routes take the model.
// An SHPLG-S is a plug and has no roller. A section left empty sets nothing, as a save reads it.
func TestDevicesFileImport_TypeStandsForAModel(t *testing.T) {
	engine, _ := devicesFileEngine(t)
	file := fileHead + "devices:\n  - mac: AABBCC000001\n    type: SHPLG-S\n    settings: {roller: %s}\n"

	_, err := engine.ImportDevicesFile(context.Background(),
		[]byte(fmt.Sprintf(file, "{max_open_time: 10}")), DevicesImportChoice{}, false)
	require.ErrorContains(t, err, "cannot be saved: roller")

	importFile(t, engine, []byte(fmt.Sprintf(file, "{}")), DevicesImportChoice{})
}

// A default_value with a server of its own is still the value of its variable: under a new name
// nothing of it is filled.
func TestDevicesFileImport_RenamedVariableWithAnObjectDefault(t *testing.T) {
	for name, server := range map[string]string{"the name changed": "192.0.2.5", "and the server beside it": "192.0.2.6"} {
		t.Run(name, func(t *testing.T) {
			engine, manager := devicesFileEngine(t)
			id := addFileTemplate(t, manager, configuration.ConfigTemplate{
				Name: "Plugs", Scope: "global", Config: json.RawMessage(`{}`),
				Variables: json.RawMessage(`{"name":"broker","server":"192.0.2.5",` +
					`"default_value":{"server":"192.0.2.9","password":"made-up-pw"}}`),
			})
			report := importFile(t, engine, []byte(fileHead+"templates:\n  - name: Plugs\n    scope: global\n"+
				"    variables: {name: label, server: "+server+
				", default_value: {server: 192.0.2.9, password: '[REDACTED]'}}\n"),
				DevicesImportChoice{ReplaceTemplates: []string{"Plugs"}})

			var template configuration.ConfigTemplate
			require.NoError(t, manager.GetDB().Take(&template, id).Error)
			assert.Len(t, report.NeedPassword, 1)
			assert.NotContains(t, string(template.Variables), "made-up-pw")
		})
	}
}

// A variable's name says whether its value is a password. The saved value does not move to another
// name, where the next export would show it.
func TestDevicesFileImport_RenamedVariable(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	id := addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Plugs", Scope: "global", Config: json.RawMessage(`{}`),
		Variables: json.RawMessage(`{"name":"mqtt_password","default_value":"made-up-pw"}`),
	})
	file := fileHead + "templates:\n  - name: Plugs\n    scope: global\n" +
		"    variables: {name: %s, default_value: '[REDACTED]', note: new}\n"
	choice := DevicesImportChoice{ReplaceTemplates: []string{"Plugs"}}
	variables := func() string {
		var template configuration.ConfigTemplate
		require.NoError(t, manager.GetDB().Take(&template, id).Error)
		return string(template.Variables)
	}

	renamed, err := engine.ImportDevicesFile(context.Background(), []byte(fmt.Sprintf(file, "label")), choice, true)
	require.NoError(t, err)
	require.Len(t, renamed.NeedPassword, 1)
	assert.Contains(t, renamed.NeedPassword[0], "default_value")

	importFile(t, engine, []byte(fmt.Sprintf(file, "mqtt_password")), choice)
	assert.Contains(t, variables(), "made-up-pw")

	importFile(t, engine, []byte(fmt.Sprintf(file, "label")), choice)
	assert.NotContains(t, variables(), "made-up-pw")
}

// A variable's name says nothing of the other passwords beside its default_value, so a new name keeps
// them. A server that changes with the name takes them all.
func TestDevicesFileImport_RenamedVariableKeepsItsOtherPasswords(t *testing.T) {
	for _, tc := range []struct {
		name, server string
		asked        int
	}{
		{"the name changed", "192.0.2.5", 1},
		{"the name and the server changed", "192.0.2.6", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine, manager := devicesFileEngine(t)
			id := addFileTemplate(t, manager, configuration.ConfigTemplate{
				Name: "Plugs", Scope: "global", Config: json.RawMessage(`{}`),
				Variables: json.RawMessage(`{"name":"mqtt_password","default_value":"made-up-pw",` +
					`"password":"made-up-other","server":"192.0.2.5"}`),
			})
			report := importFile(t, engine, []byte(fileHead+"templates:\n  - name: Plugs\n    scope: global\n"+
				"    variables: {name: label, default_value: '[REDACTED]', password: '[REDACTED]', server: "+
				tc.server+"}\n"), DevicesImportChoice{ReplaceTemplates: []string{"Plugs"}})

			var template configuration.ConfigTemplate
			require.NoError(t, manager.GetDB().Take(&template, id).Error)
			assert.Len(t, report.NeedPassword, tc.asked)
			assert.NotContains(t, string(template.Variables), "made-up-pw")
			assert.Equal(t, tc.asked == 1, strings.Contains(string(template.Variables), "made-up-other"))
		})
	}
}

// The recompute leaves out a device's own settings as a whole when it cannot read them. The import
// refuses instead of taking the settings from the device, and names it without a value.
func TestDevicesFileImport_UnreadableDeviceSettings(t *testing.T) {
	engine, manager := devicesFileEngine(t)
	template := addFileTemplate(t, manager, configuration.ConfigTemplate{
		Name: "Plugs", Scope: "global", Config: json.RawMessage(`{}`),
	})
	const desired = `{"wifi":{"enable":true,"ssid":"home"}}`
	id := addFileDevice(t, manager, database.Device{
		MAC: "AABBCC000001", TemplateIDs: fmt.Sprintf("[%d]", template), DesiredConfig: desired,
		Overrides: `{"wifi":{"enable":true,"ssid":"home"},"mqtt":{"keep_alive":"made-up-word"}}`,
	})

	message := refused(t, engine, fileHead+"templates:\n  - name: Plugs\n    scope: global\n    description: new\n",
		DevicesImportChoice{ReplaceTemplates: []string{"Plugs"}})

	assert.Contains(t, message, "device AABBCC000001, field settings")
	assert.NotContains(t, message, "made-up-word")
	stored, err := manager.GetDevice(id)
	require.NoError(t, err)
	assert.Equal(t, desired, stored.DesiredConfig)
}

// MySQL takes names that differ only in accents for one. Such a template is not reported as added,
// also where the server counts a matched row as a changed one.
func TestExportStoreProviders_DevicesFileImportNames(t *testing.T) {
	shared := providerImportConfig(t, "mysql")
	first := openImportManager(t, shared)
	addFileTemplate(t, first, configuration.ConfigTemplate{Name: "Cafe", Scope: "global", Config: json.RawMessage(`{}`)})
	for _, option := range []string{"", "&clientFoundRows=true"} {
		cfg := shared
		cfg.DSN += option
		engine := devicesFileEngineOn(t, openImportManager(t, cfg))

		message := refused(t, engine, fileHead+"templates:\n  - name: Café\n    scope: global\n", DevicesImportChoice{})

		assert.Contains(t, message, "takes for the same", option)
	}
}

// Another server gives a device the template that the import replaces, while the import runs. The
// device ends with the new template, whichever of the two writes first.
func TestExportStoreProviders_DevicesFileImportAttach(t *testing.T) {
	for _, name := range []string{"postgresql", "mysql"} {
		t.Run(name, func(t *testing.T) {
			shared := providerImportConfig(t, name)
			dbA, dbB := openImportManager(t, shared), openImportManager(t, shared)
			engine := devicesFileEngineOn(t, dbA)
			template := addFileTemplate(t, dbA, configuration.ConfigTemplate{
				Name: "Plugs", Scope: "global", Config: json.RawMessage(`{"mqtt":{"keep_alive":60}}`),
			})
			id := addFileDevice(t, dbA, database.Device{MAC: "AABBCC000001"})
			logger, err := logging.New(logging.Config{Level: "error", Format: "text"})
			require.NoError(t, err)
			other := configuration.NewConfigurationService(configuration.NewGormConfigRepository(dbB.GetDB(), logger), nil, logger)

			// Right after the import has listed the devices, server B attaches the template.
			done := make(chan error, 1)
			var once stdsync.Once
			require.NoError(t, dbA.GetDB().Callback().Query().After("gorm:query").Register("test:attach",
				func(tx *gorm.DB) {
					if tx.Statement.Table != "devices" || strings.Contains(tx.Statement.SQL.String(), "WHERE") {
						return
					}
					once.Do(func() {
						go func() { done <- other.SetDeviceTemplates(id, []uint{template}) }()
						// Without a row lock server B finishes within this time.
						select {
						case failed := <-done:
							done <- failed
						case <-time.After(3 * time.Second):
						}
					})
				}))

			importFile(t, engine, []byte(fileHead+"templates:\n  - name: Plugs\n    scope: global\n"+
				"    settings: {mqtt: {keep_alive: 90}}\n"), DevicesImportChoice{ReplaceTemplates: []string{"Plugs"}})

			select {
			case failed := <-done:
				require.NoError(t, failed, "server B")
			case <-time.After(time.Minute):
				t.Fatal("server B's attach did not return")
			}
			stored, err := dbB.GetDevice(id)
			require.NoError(t, err)
			assert.Contains(t, stored.DesiredConfig, `"keep_alive":90`)
		})
	}
}
