package configuration

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// madeUpReading is a stored reading of a made-up device that reports every setting a firmware can
// lack, without the keys named in lacks.
func madeUpReading(t *testing.T, lacks ...string) json.RawMessage {
	t.Helper()
	doc := map[string]any{"wifi_sta": map[string]any{}}
	for _, s := range unreportedSettings {
		object, field, nested := strings.Cut(s.key, ".")
		if !nested {
			doc[object] = false
			continue
		}
		inner, _ := doc[object].(map[string]any)
		if inner == nil {
			inner = map[string]any{}
			doc[object] = inner
		}
		inner[field] = false
	}
	for _, key := range lacks {
		object, field, nested := strings.Cut(key, ".")
		if !nested {
			delete(doc, object)
			continue
		}
		delete(doc[object].(map[string]any), field)
	}
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	return raw
}

func firstGen(name, model string, reading json.RawMessage) FitDevice {
	return FitDevice{Name: name, Model: model, Generation: 1, Reading: reading}
}

// formFields is every field the template form offers, by path, with whether no device in use can
// take it.
func formFields(devices ...FitDevice) (map[string]bool, map[string]map[string]interface{}, TypeCheck) {
	schema := GetTemplateConfigurationSchema()
	AnnotateNotOn(schema, devices)
	leaves := map[string]map[string]interface{}{}
	schemaLeaves("", schema, leaves)
	hidden := map[string]bool{}
	for path, leaf := range leaves {
		// An entry's id names the entry and is no setting.
		if leaf[SchemaKeyApplicable] != true || strings.HasSuffix(path, "[].id") {
			continue
		}
		hidden[path] = leaf[SchemaKeyNoDevice] == true
	}
	check, _ := schema[SchemaKeyTypeCheck].(TypeCheck)
	return hidden, leaves, check
}

func countHidden(fields map[string]bool) (shown, hidden int) {
	for _, h := range fields {
		if h {
			hidden++
		} else {
			shown++
		}
	}
	return shown, hidden
}

func TestInUse_FourModelsHideWhatNoneOfThemCanTake(t *testing.T) {
	models := []string{"SHSW-1", "SHSW-PM", "SHPLG-S", "SHIX3-1"}
	var devices []FitDevice
	own := map[string]map[string]map[string]interface{}{}
	for _, model := range models {
		devices = append(devices, firstGen(model, model, madeUpReading(t)))
		own[model] = map[string]map[string]interface{}{}
		schemaLeaves("", GetDeviceConfigurationSchemaFor(model, 1), own[model])
	}

	fields, _, check := formFields(devices...)

	for path, hidden := range fields {
		taken := false
		for _, model := range models {
			taken = taken || own[model][path][SchemaKeyApplicable] == true
		}
		assert.Equal(t, !taken, hidden, path)
	}
	for _, path := range []string{"roller.max_open_time", "cloud.server", "dimming.warmup_time"} {
		assert.True(t, fields[path], "%s: none of the four takes it", path)
	}
	assert.False(t, fields["mqtt.server"], "all four take the broker address")
	assert.Equal(t, TypeCheck{Devices: 4}, check)
	shown, hidden := countHidden(fields)
	assert.NotZero(t, hidden)
	t.Logf("shown %d, hidden %d of %d", shown, hidden, len(fields))
}

func TestInUse_WithoutADeviceOfKnownTypeNothingIsHidden(t *testing.T) {
	for name, devices := range map[string][]FitDevice{
		"no device":     nil,
		"unknown types": {{Name: "a", Model: "Smart Plug", Generation: 1}, {Name: "b", Model: "", Generation: 2}},
	} {
		fields, _, _ := formFields(devices...)
		_, hidden := countHidden(fields)
		assert.Zero(t, hidden, name)
	}
	// One known device turns it on, so the check above proves something.
	fields, _, _ := formFields(firstGen("a", "SHPLG-S", nil))
	_, hidden := countHidden(fields)
	assert.NotZero(t, hidden)
}

func TestInUse_AnOlderFirmwareIsCountedInTheNote(t *testing.T) {
	old := firstGen("Kitchen plug", "SHPLG-S", madeUpReading(t, "eco_mode_enabled"))
	current := firstGen("Desk plug", "SHPLG-S", madeUpReading(t))
	i3Dev := firstGen("Hall input", "SHIX3-1", madeUpReading(t))

	notes, _ := notesFor(old, current, i3Dev)
	fields, _, _ := formFields(old, current, i3Dev)

	want := []NotOnType{{DeviceType: "SHPLG-S", Name: "Shelly Plug S", Devices: 1, OlderFirmware: []string{"Kitchen plug"}}}
	assert.Equal(t, want, notes["system.device.eco_mode"])
	assert.False(t, fields["system.device.eco_mode"], "the other plug takes it")
}

// A type that lacks a setting and an older device of a type that has it are both in the note, the
// type first.
func TestInUse_TheNoteNamesTheTypeAndTheOlderDevice(t *testing.T) {
	lacks := madeUpReading(t, "wifirecovery_reboot_enabled")
	notes, _ := notesFor(
		firstGen("Kitchen plug", "SHPLG-S", lacks),
		FitDevice{ID: 7, Model: "SHPLG-S", Generation: 1, Reading: lacks},
		firstGen("Hall input", "SHIX3-1", lacks))

	assert.Equal(t, []NotOnType{
		{DeviceType: "SHIX3-1", Name: "Shelly i3", Devices: 1},
		{DeviceType: "SHPLG-S", Name: "Shelly Plug S", Devices: 2, OlderFirmware: []string{"Kitchen plug", "Device 7"}},
	}, notes["wifi.recovery_reboot"])
}

func TestInUse_ASettingOnlyOlderFirmwareLacksIsHidden(t *testing.T) {
	old := firstGen("Kitchen plug", "SHPLG-S",
		madeUpReading(t, "eco_mode_enabled", "coiot", "sntp.server", "mqtt.keep_alive"))

	fields, _, _ := formFields(old)

	for _, path := range []string{"system.device.eco_mode", "coiot.enable", "coiot.peer",
		"system.sntp.server", "mqtt.keep_alive"} {
		assert.True(t, fields[path], path)
	}
	assert.False(t, fields["system.device.discoverable"])
	assert.False(t, fields["mqtt.server"])
}

// Nothing is called unable without proof: a device never read, and one whose stored answer is no
// reading, take what their model takes. The second generation has no such rule.
func TestInUse_ADeviceWithoutAReadingIsNotCalledOlder(t *testing.T) {
	devices := []FitDevice{
		firstGen("Never read", "SHPLG-S", nil),
		firstGen("Half answer", "SHPLG-S", json.RawMessage(`{"relays":[]}`)),
		{Name: "Second unread", Model: gen2TestModel, Generation: 2},
	}

	notes, check := notesFor(devices...)
	fields, _, _ := formFields(devices...)

	for _, s := range unreportedSettings {
		for _, note := range notes[s.path] {
			assert.Empty(t, note.OlderFirmware, s.path)
		}
	}
	assert.False(t, fields["system.device.eco_mode"])
	assert.Equal(t, TypeCheck{Devices: 3, Unread: 2}, check, "only the first generation is counted unread")
}

func TestInUse_ASecondGenerationReadingIsNotJudgedByTheFirstGenerationRule(t *testing.T) {
	device := FitDevice{Name: "Newer", Model: gen2TestModel, Generation: 2,
		Reading: madeUpReading(t, "eco_mode_enabled")}

	notes, _ := notesFor(device)
	fields, _, _ := formFields(device)

	assert.Nil(t, notes["system.device.eco_mode"])
	assert.False(t, fields["system.device.eco_mode"])
}

func TestInUse_EveryUnreportedSettingIsAFieldOfTheTemplateSchema(t *testing.T) {
	for _, s := range unreportedSettings {
		node := GetTemplateConfigurationSchema()
		for _, name := range strings.Split(s.path, ".") {
			node = childNodes(node)[name]
		}
		assert.NotNil(t, node, s.path)
	}
}

func TestFitTemplate_OlderFirmwareIsANoteAndNoRefusal(t *testing.T) {
	const eco = `{"system":{"device":{"eco_mode":true}}}`
	const light = `{"led":{"power_indication":true}}`
	older := madeUpReading(t, "eco_mode_enabled", "led_power_disable")
	fit := func(config, scope, model string, device FitDevice) TemplateFit {
		t.Helper()
		svc, repo := fitService(ServiceDevice{})
		template := fitTemplate(t, repo, "t", scope, model, config)
		device.ID = 1
		got, err := svc.FitTemplate(template, device)
		require.NoError(t, err)
		return got
	}

	plugOld := fit(eco, ScopeGlobal, "", firstGen("", "SHPLG-S", older))
	assert.Equal(t, []string{"Eco mode"}, plugOld.OlderFirmware)
	assert.Empty(t, plugOld.Blocked)

	assert.Empty(t, fit(eco, ScopeGlobal, "", firstGen("", "SHPLG-S", madeUpReading(t))).OlderFirmware)
	assert.Empty(t, fit(eco, ScopeGlobal, "", firstGen("", "SHPLG-S", nil)).OlderFirmware)

	// A Shelly 1 has no such light: that is the model, so the note does not speak of its firmware.
	relay := fit(light, ScopeGlobal, "", firstGen("", "SHSW-1", older))
	assert.Empty(t, relay.Blocked)
	assert.Equal(t, []string{"LED Indicator"}, relay.NotOnModel)
	assert.Empty(t, relay.OlderFirmware)

	other := fit(eco, ScopeDeviceType, "SHSW-25", firstGen("", "SHPLG-S", older))
	assert.True(t, other.OtherModel)
	assert.Empty(t, other.OlderFirmware)

	newer := fit(eco, ScopeGlobal, "", FitDevice{Model: gen2TestModel, Generation: 2, Reading: older})
	assert.Empty(t, newer.OlderFirmware)
}

func TestFitTemplate_OlderFirmwareNoteOfAnAssignedTemplate(t *testing.T) {
	older := madeUpReading(t, "mqtt.update_period", "led_power_disable")
	fit := func(model, desired, config string) TemplateFit {
		t.Helper()
		svc, repo := fitService(ServiceDevice{TemplateIDs: "[1]", DesiredConfig: desired})
		template := fitTemplate(t, repo, "t", ScopeGlobal, "", config)
		got, err := svc.FitTemplate(template, FitDevice{ID: 1, Model: model, Generation: 1, Reading: older})
		require.NoError(t, err)
		return got
	}

	// The stored settings omit the light, so no check refuses it: the model still has no such light.
	assert.Empty(t, fit("SHSW-1", "", `{"led":{"power_indication":true}}`).OlderFirmware)

	// What is refused only without the template does not hide the note with it.
	const period = `{"mqtt":{"enable":true,"server":"broker.local","update_period":30}}`
	svc, repo := fitService(ServiceDevice{DesiredConfig: `{"mqtt":{"update_period":-1}}`})
	template := fitTemplate(t, repo, "t", ScopeGlobal, "", period)
	added, err := svc.FitTemplate(template, FitDevice{ID: 1, Model: "SHPLG-S", Generation: 1, Reading: older})
	require.NoError(t, err)
	assert.Empty(t, added.Blocked)
	assert.Empty(t, added.AlreadyRefused)
	assert.Equal(t, []string{"MQTT update period"}, added.OlderFirmware)
}

func TestFitEveryDevice_NamesBelowAnAppliedKeyAreChecked(t *testing.T) {
	for name, config := range map[string]string{
		"a key in another case": `{"SYSTEM":{"foo":1}}`,
		"a repeated key":        `{"system":{},"system":{"foo":1}}`,
	} {
		t.Run(name, func(t *testing.T) {
			got := every(config)
			require.NotNil(t, got)
			assert.Contains(t, got.CheckFailed, ".foo")
		})
	}
	// The words of the check's messages are no part of a name.
	assert.Contains(t, every(`{"a; the key is b":1}`).CheckFailed, "a; the key is b")
}

func TestFitEveryDevice_AnUnknownSettingNameIsNamed(t *testing.T) {
	const want = "the template holds settings Shelly Manager does not know: system.foo"
	for name, config := range map[string]string{
		"beside a known one": `{"system":{"foo":1,"device":{"eco_mode":true}}}`,
		"alone":              `{"system":{"foo":1}}`,
	} {
		t.Run(name, func(t *testing.T) {
			got := every(config)
			require.NotNil(t, got)
			assert.Equal(t, want, got.CheckFailed)
			assert.False(t, got.Fits)

			_, reasons := everyService().BaseCheck(&ServiceConfigTemplate{
				Name: "base", Scope: ScopeGlobal, Config: json.RawMessage(config)})
			assert.Equal(t, []string{"It holds settings Shelly Manager does not know: system.foo."}, reasons)
		})
	}
	// A name in another case is applied, so it is not unknown.
	got := every(`{"MQTT":{"server":"broker.local"}}`)
	require.NotNil(t, got)
	assert.Empty(t, got.CheckFailed)
}
