package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/testutil"
)

// Beside what the devices share, the common-settings route answers what they do not: the settings they
// hold differently, those only some types have, and those that are equal but in no template
// (ginsys/shelly-manager#1058).

type namedDevice struct {
	ID   uint   `json:"device_id"`
	Name string `json:"device_name"`
}

type differenceAnswer struct {
	Path   string `json:"path"`
	Values []struct {
		Value   any           `json:"value"`
		Devices []namedDevice `json:"devices"`
	} `json:"values"`
	Missing []namedDevice `json:"missing"`
	Only    []string      `json:"only"`
}

type differencesAnswer struct {
	Common      map[string]any     `json:"common"`
	Differences []differenceAnswer `json:"differences"`
	OnlySome    []struct {
		Path  string   `json:"path"`
		Types []string `json:"types"`
	} `json:"only_some"`
	NotInTemplate []struct {
		Path   string `json:"path"`
		Reason string `json:"reason"`
	} `json:"not_in_template"`
	FormDeviceID uint `json:"form_device_id"`
}

// addCompared adds a device of the model and generation with its import. Generation 0 states none.
func addCompared(t *testing.T, h *Handler, n int, name, model string, generation int, config string) uint {
	t.Helper()
	device := testutil.TestDevice()
	device.MAC = fmt.Sprintf("A4:CF:12:34:56:%02X", n)
	device.IP = fmt.Sprintf("127.0.0.1:%d", 1000+n)
	device.Name = name
	device.Settings = fmt.Sprintf(`{"model":%q,"gen":%d}`, model, generation)
	if generation == 0 {
		device.Settings = fmt.Sprintf(`{"model":%q}`, model)
		device.Firmware = ""
	}
	require.NoError(t, h.DB.AddDevice(device))
	if config != "" {
		require.NoError(t, h.Service.ConfigSvc.UpdateDeviceConfigFromJSON(device.ID, json.RawMessage(config)))
	}
	return device.ID
}

func differencesFor(t *testing.T, h *Handler, ids ...uint) (differencesAnswer, string) {
	t.Helper()
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprint(id)
	}
	w := askCommon(h, `{"device_ids":[`+strings.Join(parts, ",")+`]}`)
	body := w.Body.String()
	require.Equal(t, http.StatusOK, w.Code, body)
	var answer differencesAnswer
	require.NoError(t, json.Unmarshal(dataOf(t, []byte(body)), &answer), body)
	return answer, body
}

// lines writes each difference as "path: value=names | value=names; missing names; only types".
func lines(answer differencesAnswer) []string {
	out := []string{}
	for _, d := range answer.Differences {
		var values []string
		for _, v := range d.Values {
			values = append(values, fmt.Sprintf("%v=%s", v.Value, names(v.Devices)))
		}
		line := d.Path + ": " + strings.Join(values, " | ")
		if len(d.Missing) > 0 {
			line += "; missing " + names(d.Missing)
		}
		if len(d.Only) > 0 {
			line += "; only " + strings.Join(d.Only, ",")
		}
		out = append(out, line)
	}
	return out
}

func names(devices []namedDevice) string {
	out := make([]string, len(devices))
	for i, d := range devices {
		out[i] = d.Name
	}
	return strings.Join(out, ",")
}

func onlySome(answer differencesAnswer) []string {
	out := []string{}
	for _, s := range answer.OnlySome {
		out = append(out, s.Path+": "+strings.Join(s.Types, ","))
	}
	return out
}

func notInTemplate(answer differencesAnswer) []string {
	out := []string{}
	for _, s := range answer.NotInTemplate {
		out = append(out, s.Path+": "+s.Reason)
	}
	return out
}

const eco = `{"system":{"device":{"eco_mode":%t}}}`

func TestCommonDifferences_NamesTheDeviceThatDiffers(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	shed := addCompared(t, h, 1, "Shed", "SHPLG-S", 1, fmt.Sprintf(eco, false))
	hall := addCompared(t, h, 2, "Hall", "SHPLG-S", 1, fmt.Sprintf(eco, true))
	kitchen := addCompared(t, h, 3, "Kitchen", "SHPLG-S", 1, fmt.Sprintf(eco, true))

	answer, body := differencesFor(t, h, shed, hall, kitchen)

	// The value more devices use comes first.
	assert.Equal(t, []string{"system.device.eco_mode: true=Hall,Kitchen | false=Shed"}, lines(answer), body)
	assert.Empty(t, onlySome(answer), body)
}

func TestCommonDifferences_ATieNamesEveryValueWithItsDevices(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	hall := addCompared(t, h, 1, "Hall", "SHPLG-S", 1, fmt.Sprintf(eco, true))
	shed := addCompared(t, h, 2, "Shed", "SHPLG-S", 1, fmt.Sprintf(eco, false))

	answer, body := differencesFor(t, h, hall, shed)

	assert.Equal(t, []string{"system.device.eco_mode: true=Hall | false=Shed"}, lines(answer), body)
}

// A Shelly Plug S has one relay and no roller. Neither is a difference.
func TestCommonDifferences_WhatATypeCannotTakeIsNotADifference(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	plug := addCompared(t, h, 1, "Hall", "SHPLG-S", 1, `{"relay":{"relays":[{"id":0,"default_state":"off"}]}}`)
	two := addCompared(t, h, 2, "Blind", "SHSW-25", 1,
		`{"relay":{"relays":[{"id":0,"default_state":"off"},{"id":1,"default_state":"on"}]},"roller":{"max_open_time":30}}`)

	answer, body := differencesFor(t, h, plug, two)

	assert.Empty(t, lines(answer), body)
	assert.Equal(t, []string{
		"relay.relays.1.default_state: Shelly 2.5",
		"roller.max_open_time: Shelly 2.5",
	}, onlySome(answer), body)
	// The first relay is the same on both, and in no template because the lists differ in length.
	assert.Equal(t, []string{"relay.relays.0.default_state: channel_count"}, notInTemplate(answer), body)
}

func TestCommonDifferences_ADifferenceAmongThoseThatHaveItNamesTheirTypes(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	plug := addCompared(t, h, 1, "Hall", "SHPLG-S", 1, `{"mqtt":{"enable":true}}`)
	a := addCompared(t, h, 2, "Blind", "SHSW-25", 1, `{"mqtt":{"enable":true},"roller":{"max_open_time":30}}`)
	b := addCompared(t, h, 3, "Gate", "SHSW-25", 1, `{"mqtt":{"enable":true},"roller":{"max_open_time":40}}`)

	answer, body := differencesFor(t, h, plug, a, b)

	assert.Equal(t, []string{"roller.max_open_time: 30=Blind | 40=Gate; only Shelly 2.5"}, lines(answer), body)
	assert.Empty(t, onlySome(answer), body)
}

func TestCommonDifferences_ASettingTheTypeHasButTheImportLacks(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	hall := addCompared(t, h, 1, "Hall", "SHPLG-S", 1, `{"cloud":{"enable":false},"mqtt":{"enable":true}}`)
	shed := addCompared(t, h, 2, "Shed", "SHPLG-S", 1, `{"mqtt":{"enable":true}}`)

	answer, body := differencesFor(t, h, hall, shed)

	assert.Equal(t, []string{"cloud.enable: false=Hall; missing Shed"}, lines(answer), body)
	assert.Empty(t, onlySome(answer), body)
}

// The schema of a Shelly Plug S does not let apply write a voltage limit. One plug holding it says
// more than the schema does.
func TestCommonDifferences_WhatOneDeviceOfATypeHoldsThatTypeHas(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	hall := addCompared(t, h, 1, "Hall", "SHPLG-S", 1, `{"relay":{"relays":[{"id":0,"default_state":"off","voltage_limit":250}]}}`)
	shed := addCompared(t, h, 2, "Shed", "SHPLG-S", 1, `{"relay":{"relays":[{"id":0,"default_state":"off"}]}}`)

	answer, body := differencesFor(t, h, hall, shed)

	assert.Equal(t, []string{"relay.relays.0.voltage_limit: 250=Hall; missing Shed"}, lines(answer), body)
	assert.Empty(t, onlySome(answer), body)
}

// The common part pairs list items by position and drops an id that differs. A disagreement between the
// items of one id must not hide behind it.
func TestCommonDifferences_ChannelsInAnotherOrderAreComparedByTheirID(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	hall := addCompared(t, h, 1, "Hall", "SHSW-25", 1, `{"relay":{"relays":[{"id":0,"default_state":"off"},{"id":1,"default_state":"on"}]}}`)
	shed := addCompared(t, h, 2, "Shed", "SHSW-25", 1, `{"relay":{"relays":[{"id":1,"default_state":"off"},{"id":0,"default_state":"on"}]}}`)

	answer, body := differencesFor(t, h, hall, shed)

	assert.Equal(t, []string{
		"relay.relays.0.default_state: off=Hall | on=Shed",
		"relay.relays.1.default_state: on=Hall | off=Shed",
	}, lines(answer), body)
}

// A channel that keeps nothing but its id after the strip is still a channel of the device.
func TestCommonDifferences_AChannelWithOnlyItsNameIsStillThere(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	cellar := addCompared(t, h, 1, "Cellar", "SHSW-25", 1, `{"relay":{"relays":[{"id":0,"auto_off":0},{"id":1,"name":"Pump"}]}}`)
	attic := addCompared(t, h, 2, "Attic", "SNSW-102P16EU", 2, `{"relay":{"relays":[{"id":0,"auto_off":0},{"id":1,"auto_on":5}]}}`)

	answer, body := differencesFor(t, h, cellar, attic)

	assert.Equal(t, []string{"relay.relays.1.auto_on: 5=Attic; missing Cellar"}, lines(answer), body)
	assert.Empty(t, onlySome(answer), body)
	assert.Equal(t, []string{"relay.relays.0.auto_off: other_channel"}, notInTemplate(answer), body)
}

// "Only these types have it" says of every other type that it does not. No such sentence where a device
// without the setting is of a type the server does not know that of.
func TestCommonDifferences_NamesNoTypesWhereOneDeviceMayHaveTheSetting(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	cellar := addCompared(t, h, 1, "Cellar", "SHSW-25", 1, `{"relay":{"relays":[{"id":0,"auto_off":0},{"id":1,"auto_off":0}]}}`)
	plug := addCompared(t, h, 2, "Hall", "SHPLG-S", 1, `{"relay":{"relays":[{"id":0,"auto_off":0}]}}`)
	attic := addCompared(t, h, 3, "Attic", "SNSW-102P16EU", 2, `{"relay":{"relays":[{"id":0,"auto_off":0}]}}`)

	answer, body := differencesFor(t, h, cellar, plug, attic)

	assert.Equal(t, []string{"relay.relays.1.auto_off: 0=Cellar; missing Attic"}, lines(answer), body)
}

func TestCommonDifferences_NoFormDeviceWithoutAKnownModel(t *testing.T) {
	assert.Zero(t, formDeviceOf([]*comparedDevice{{id: 1, generation: 1}, {id: 2, generation: 1}}))
}

// One schema serves every second-generation model, so the server cannot say that such a type lacks a
// setting: it says the import does not hold it.
func TestCommonDifferences_NeverSaysASecondGenerationTypeLacksASetting(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	one := addCompared(t, h, 1, "Hall", "SNSW-001X16EU", 2, `{"relay":{"relays":[{"id":0,"default_state":"off"}]}}`)
	two := addCompared(t, h, 2, "Blind", "SNSW-002P16EU", 2,
		`{"relay":{"relays":[{"id":0,"default_state":"off"},{"id":1,"default_state":"on"}]},"roller":{"max_open_time":30}}`)

	answer, body := differencesFor(t, h, one, two)

	assert.Empty(t, onlySome(answer), body)
	assert.Equal(t, []string{
		"relay.relays.1.default_state: on=Blind; missing Hall",
		"roller.max_open_time: 30=Blind; missing Hall",
	}, lines(answer), body)
}

// Where one channel of a list shares nothing, a template takes none of the list.
func TestCommonDifferences_SaysWhyAnEqualSettingIsInNoTemplate(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	a := addCompared(t, h, 1, "A", "SHSW-25", 1, `{"relay":{"relays":[{"id":0,"default_state":"off"},{"id":1,"auto_on":5}]}}`)
	b := addCompared(t, h, 2, "B", "SHSW-25", 1, `{"relay":{"relays":[{"id":0,"default_state":"off"},{"id":1,"auto_on":9}]}}`)

	answer, body := differencesFor(t, h, a, b)

	assert.Equal(t, []string{"relay.relays.0.default_state: other_channel"}, notInTemplate(answer), body)
	assert.Equal(t, []string{"relay.relays.1.auto_on: 5=A | 9=B"}, lines(answer), body)
}

// An empty list is what a device with no schedule rules holds. Against rules it is a difference; held
// by every device it is nothing a template could carry, and is listed nowhere.
func TestCommonDifferences_AnEmptyListAgainstRulesIsADifference(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	config := `{"mqtt":{"enable":true},"relay":{"relays":[{"id":0,"schedule_rules":%s}]}}`
	a := addCompared(t, h, 1, "A", "SHPLG-S", 1, fmt.Sprintf(config, `[]`))
	b := addCompared(t, h, 2, "B", "SHPLG-S", 1, fmt.Sprintf(config, `[]`))
	c := addCompared(t, h, 3, "C", "SHPLG-S", 1, fmt.Sprintf(config, `["0000-0123456-on"]`))

	same, body := differencesFor(t, h, a, b)
	assert.NotNil(t, same.Differences, body)
	assert.Empty(t, lines(same), body)
	assert.Empty(t, notInTemplate(same), body)

	mixed, body := differencesFor(t, h, a, b, c)
	assert.Equal(t, []string{"relay.relays.0.schedule_rules: []=A,B | [0000-0123456-on]=C"}, lines(mixed), body)
}

func TestCommonDifferences_ShowsNoSecretAndNothingOfOneDevice(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	config := func(secret, own string) string {
		return `{"wifi":{"ssid":"net","password":"` + secret + `"},"mqtt":{"enable":true,"pass":"` + secret + `","id":"` + own + `"},` +
			`"auth":{"enable":true,"pass":"` + secret + `"},"system":{"device":{"name":"` + own + `"}}}`
	}
	a := addCompared(t, h, 1, "A", "SHPLG-S", 1, config("first-s3cret", "own-a"))
	b := addCompared(t, h, 2, "B", "SHPLG-S", 1, config("second-s3cret", "own-b"))

	answer, body := differencesFor(t, h, a, b)

	assert.NotNil(t, answer.Differences, body)
	assert.Empty(t, lines(answer), body)
	for _, hidden := range []string{"first-s3cret", "second-s3cret", "own-a", "own-b", "password", secretMask} {
		assert.NotContains(t, body, hidden)
	}
}

func TestCommonDifferences_ASkippedDeviceCountsNowhere(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	a := addCompared(t, h, 1, "A", "SHPLG-S", 1, fmt.Sprintf(eco, true))
	none := addCompared(t, h, 2, "None", "SHPLG-S", 1, "")
	b := addCompared(t, h, 3, "B", "SHPLG-S", 1, fmt.Sprintf(eco, false))

	answer, body := differencesFor(t, h, a, none, b)

	assert.Equal(t, []string{"system.device.eco_mode: true=A | false=B"}, lines(answer), body)
}

func TestCommonDifferences_ABrokerIsOneLine(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	a := addCompared(t, h, 1, "A", "SHPLG-S", 1, `{"mqtt":{"server":"mqtt.example.net","port":1883}}`)
	b := addCompared(t, h, 2, "B", "SHPLG-S", 1, `{"mqtt":{"server":"mqtt.example.net","port":1884}}`)

	answer, body := differencesFor(t, h, a, b)

	assert.Equal(t, []string{"mqtt.server: mqtt.example.net:1883=A | mqtt.example.net:1884=B"}, lines(answer), body)
}

func TestCommonDifferences_NamesADeviceWhoseFormBelongsToAll(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	config := `{"mqtt":{"enable":true}}`
	a := addCompared(t, h, 1, "A", "SHPLG-S", 1, config)
	b := addCompared(t, h, 2, "B", "SHPLG-S", 1, config)
	other := addCompared(t, h, 3, "C", "SHSW-25", 1, config)
	gen2 := addCompared(t, h, 4, "D", "SHPLG-S", 2, config)
	unknown := addCompared(t, h, 5, "E", "SHPLG-S", 0, config)

	form := func(ids ...uint) uint {
		answer, _ := differencesFor(t, h, ids...)
		return answer.FormDeviceID
	}
	assert.Equal(t, a, form(a, b))
	assert.Zero(t, form(a, other), "two models")
	assert.Zero(t, form(a, gen2), "two generations")
	assert.Zero(t, form(unknown), "a generation nothing states")
}

// Both generations' imports, as made up here, put the time zone, the time server, the broker and the
// Wi-Fi network on one path each.
func TestCommonDifferences_BothGenerationsShareTheirPaths(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	first := addCompared(t, h, 1, "Old", "SHPLG-S", 1, `{"timezone":"Europe/Brussels","sntp":{"server":"time.example.net"},`+
		`"mqtt":{"enable":true,"server":"mqtt.example.net:1883"},"wifi_sta":{"enabled":true,"ssid":"site-net"}}`)
	second := addCompared(t, h, 2, "New", "SNSW-001X16EU", 2, `{"sys":{"sntp":{"server":"time.example.net"},`+
		`"location":{"tz":"Europe/Brussels"}},"mqtt":{"enable":true,"server":"mqtt.example.net:1883"},`+
		`"wifi":{"sta":{"enable":true,"ssid":"site-net"}}}`)

	answer, body := differencesFor(t, h, first, second)

	for path, want := range map[string]any{
		"location.tz": "Europe/Brussels", "system.sntp.server": "time.example.net",
		"mqtt.server": "mqtt.example.net", "mqtt.port": float64(1883), "wifi.ssid": "site-net",
	} {
		got, _ := commonAt(answer.Common, strings.Split(path, ".")...)
		assert.Equal(t, want, got, "%s: %s", path, body)
	}
}

// Every setting a compared device holds is in the template or in exactly one of the three lists.
func TestCommonDifferences_LosesNoSetting(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	a := addCompared(t, h, 1, "A", "SHPLG-S", 1, `{"cloud":{"enable":false},"mqtt":{"enable":true,"server":"mqtt.example.net","port":1883},`+
		`"system":{"device":{"eco_mode":true}},"relay":{"relays":[{"id":0,"default_state":"off","auto_on":5,"schedule_rules":[]}]}}`)
	b := addCompared(t, h, 2, "B", "SHSW-25", 1, `{"mqtt":{"enable":true,"server":"mqtt.example.net","port":1883},`+
		`"system":{"device":{"eco_mode":false}},"roller":{"max_open_time":30},`+
		`"relay":{"relays":[{"id":0,"default_state":"off","auto_on":9},{"id":1,"default_state":"on"}]}}`)

	answer, body := differencesFor(t, h, a, b)

	listed := map[string]int{}
	for _, d := range answer.Differences {
		listed[d.Path]++
	}
	for _, s := range answer.OnlySome {
		listed[s.Path]++
	}
	for _, s := range answer.NotInTemplate {
		listed[s.Path]++
	}
	var commonPaths func(prefix string, node any)
	commonPaths = func(prefix string, node any) {
		switch n := node.(type) {
		case map[string]any:
			for key, child := range n {
				if key != "id" {
					commonPaths(strings.TrimPrefix(prefix+"."+key, "."), child)
				}
			}
		case []any:
			for i, element := range n {
				commonPaths(fmt.Sprintf("%s.%d", prefix, i), element)
			}
		default:
			// The broker is listed as one line, under its server.
			if prefix != "mqtt.port" {
				listed[prefix]++
			}
		}
	}
	commonPaths("", answer.Common)

	got := make([]string, 0, len(listed))
	for path, times := range listed {
		assert.Equal(t, 1, times, "%s is in %d places: %s", path, times, body)
		got = append(got, path)
	}
	sort.Strings(got)
	assert.Equal(t, []string{
		"cloud.enable", "mqtt.enable", "mqtt.server",
		"relay.relays.0.auto_on", "relay.relays.0.default_state",
		// A holds no schedule rules and B says nothing of them: nothing a template could carry.
		"relay.relays.1.default_state", "roller.max_open_time", "system.device.eco_mode",
	}, got, body)
}
