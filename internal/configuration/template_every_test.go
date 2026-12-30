package configuration

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The settings a base template is made of (ginsys/shelly-manager#1120). Every device takes them.
var everyListed = map[string]string{
	"wifi":  `"wifi":{"enable":true,"ssid":"made-up-net","password":"made-up-secret","ipv4mode":"dhcp"}`,
	"login": `"auth":{"enable":true,"user":"admin","pass":"made-up-secret"}`,
	"mqtt": `"mqtt":{"enable":true,"server":"broker.example","port":1883,"user":"made-up-user",` +
		`"pass":"made-up-secret"}`,
	"time server":  `"system":{"sntp":{"server":"time.example"}}`,
	"location":     `"location":{"tz":"Europe/Brussels","lat":50.5,"lng":4.5}`,
	"cloud":        `"cloud":{"enable":false}`,
	"eco mode":     `"system":{"device":{"eco_mode":true}}`,
	"discoverable": `"system":{"device":{"discoverable":true}}`,
}

func everyListedTogether() string {
	var parts []string
	for name, part := range everyListed {
		if name != "time server" && name != "eco mode" && name != "discoverable" {
			parts = append(parts, part)
		}
	}
	parts = append(parts, `"system":{"sntp":{"server":"time.example"},"device":{"eco_mode":true,"discoverable":true}}`)
	return "{" + strings.Join(parts, ",") + "}"
}

func everyService() *ConfigurationService {
	svc := NewConfigurationService(newMockRepository(), nil, nil)
	svc.SetLoginHooks(&fakeLoginHooks{})
	return svc
}

func every(config string) *EveryDevice {
	return everyService().FitEveryDevice(&ServiceConfigTemplate{Name: "base", Scope: ScopeGlobal, Config: json.RawMessage(config)})
}

func refusing(t *testing.T, fit *EveryDevice, path string) EveryRefusing {
	t.Helper()
	require.NotNil(t, fit)
	for _, r := range fit.Refused {
		if r.Path == path {
			return r
		}
	}
	require.Failf(t, "setting is not named", "%s not in %+v", path, fit.Refused)
	return EveryRefusing{}
}

func TestFitEveryDevice_ListedSettingsFit(t *testing.T) {
	configs := map[string]string{"together": everyListedTogether()}
	for name, part := range everyListed {
		configs[name] = "{" + part + "}"
	}
	for name, config := range configs {
		t.Run(name, func(t *testing.T) {
			fit := every(config)
			require.NotNil(t, fit)
			assert.True(t, fit.Fits, "refused: %+v", fit.Refused)
			assert.Empty(t, fit.Refused)
			assert.Empty(t, fit.CheckFailed)
		})
	}
}

// For each model the answer agrees with what a send to it would refuse.
func TestFitEveryDevice_AgreesWithTheSendCheck(t *testing.T) {
	configs := []string{
		everyListedTogether(),
		`{"mqtt":{"keep_alive":60}}`,
		`{"coiot":{"enable":true}}`,
		`{"auth":{"enable":true,"user":"someone","pass":"made-up-secret"}}`,
		`{"relay":{"default_state":"off","relays":[{"id":0,"default_state":"off"}]}}`,
		`{"led":{"power_indication":true},"cloud":{"enable":true}}`,
		`{"system":{"device":{"eco_mode":true,"profile":"cover","tz":"Europe/Brussels"}}}`,
	}
	svc := everyService()
	for _, config := range configs {
		fit := every(config)
		require.NotNil(t, fit, config)
		desired, err := parseComparableDesiredConfig(config)
		require.NoError(t, err)

		_, gen1 := svc.checkFor(1, true)
		for _, info := range SupportedDeviceTypeInfos() {
			had, _ := withoutModelLacks(desired, info.DeviceType)
			paths, checkErr := gen1(had, info.DeviceType)
			require.NoError(t, checkErr)
			named := false
			for _, r := range fit.Refused {
				for _, model := range r.Models {
					named = named || model == info.Name
				}
			}
			assert.Equal(t, len(paths) > 0, named, "%s on %s: send refuses %v", config, info.DeviceType, paths)
		}
		_, gen2 := svc.checkFor(2, true)
		paths, err := gen2(desired, "")
		require.NoError(t, err)
		named := false
		for _, r := range fit.Refused {
			named = named || r.SecondGen == "every"
		}
		assert.Equal(t, len(paths) > 0, named, "%s on the second generation: send refuses %v", config, paths)
	}
}

func TestFitEveryDevice_NamesEachRefusedSettingAndWhoRefusesIt(t *testing.T) {
	keepAlive := refusing(t, every(`{"mqtt":{"keep_alive":60}}`), "mqtt.keep_alive")
	assert.Equal(t, "MQTT Settings › Keep Alive", keepAlive.Name)
	assert.Equal(t, "every", keepAlive.SecondGen)
	assert.Empty(t, keepAlive.Models)

	// A whole section that is refused is named by the settings the template holds under it.
	sysLoc := every(`{"system":{"location":{"tz":"Europe/Brussels","lat":50.5}}}`)
	tz := refusing(t, sysLoc, "system.location.tz")
	assert.True(t, tz.AllFirstGen)
	assert.Len(t, tz.Models, len(SupportedDeviceTypeInfos()))
	assert.Equal(t, "every", tz.SecondGen)

	// A setting that fits, beside one that does not, is not named.
	mixed := every(`{"system":{"device":{"eco_mode":true,"profile":"cover"}}}`)
	require.NotNil(t, mixed)
	require.Len(t, mixed.Refused, 1, "%+v", mixed.Refused)
	assert.Equal(t, "system.device.profile", mixed.Refused[0].Path)
}

// Only some second generation devices have these parts.
func TestFitEveryDevice_PartsOfSomeDevices(t *testing.T) {
	for path, config := range map[string]string{
		"relay.relays.0.default_state": `{"relay":{"relays":[{"id":0,"default_state":"off"}]}}`,
		"input.inputs.0.mode":          `{"input":{"inputs":[{"id":0,"mode":"momentary"}]}}`,
		"light.lights.0.default_state": `{"light":{"lights":[{"id":0,"default_state":"off"}]}}`,
		"roller.max_open_time":         `{"roller":{"max_open_time":20}}`,
		"network.eth.enable":           `{"network":{"eth":{"enable":true}}}`,
		"system.device.ble.rpc.enable": `{"system":{"device":{"ble":{"rpc":{"enable":false}}}}}`,
	} {
		t.Run(path, func(t *testing.T) {
			fit := every(config)
			got := refusing(t, fit, path)
			assert.Equal(t, "some", got.SecondGen)
			assert.True(t, len(got.Models) > 0 || len(fit.LeftOut) > 0, "a first generation model lacks it")
			assert.False(t, fit.Fits)
			assert.Len(t, fit.Refused, 1, "the id of an entry and an unset switch are no settings: %+v", fit.Refused)
		})
	}
}

// Apply also checks the device mode before it writes: the answer counts what the template alone decides.
func TestFitEveryDevice_ModeOfTheTemplate(t *testing.T) {
	for _, c := range []struct{ name, mode, settings, path, model string }{
		{"white has no effect", "white", `"light":{"lights":[{"id":0,"effect":1}]}`,
			"light.lights.0.effect", "Shelly RGBW2"},
		{"color has one channel", "color", `"light":{"lights":[{"id":1,"default_state":"off"}]}`,
			"light.lights.1.default_state", "Shelly RGBW2"},
		{"the inputs belong to the roller", "roller", `"input":{"inputs":[{"id":0,"mode":"momentary"}]}`,
			"input.inputs.0.mode", "Shelly 2.5"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fit := every(`{"system":{"device":{"mode":"` + c.mode + `"}},` + c.settings + `}`)
			assert.Contains(t, refusing(t, fit, c.path).Models, c.model)
		})
	}
}

// A value apply moves to the channels is not refused because another one of its section is.
func TestFitEveryDevice_RoutedSettingOfARefusedSection(t *testing.T) {
	fit := every(`{"system":{"device":{"mode":"relay"}},"power_metering":{"max_power":100,"max_voltage":250}}`)
	assert.NotContains(t, refusing(t, fit, "power_metering.max_power").Models, "Shelly 2.5")
	assert.Contains(t, refusing(t, fit, "power_metering.max_voltage").Models, "Shelly 2.5")
}

// Ids that are not the channels are refused as ids: no setting the template does not hold is named.
func TestFitEveryDevice_NamesOnlyHeldSettings(t *testing.T) {
	fit := every(`{"system":{"device":{"mode":"white"}},` +
		`"light":{"lights":[{"id":1,"effect":1},{"id":0,"default_state":"off"}]}}`)
	require.NotNil(t, fit)
	for _, r := range fit.Refused {
		assert.NotEqual(t, "light.lights.0.effect", r.Path)
	}
}

// An entry that only has its id is still an input that a 2.5 in roller mode refuses.
func TestFitEveryDevice_RollerInputWithOnlyAnID(t *testing.T) {
	fit := every(`{"system":{"device":{"mode":"roller"}},"input":{"inputs":[{"id":0}]}}`)
	assert.Contains(t, refusing(t, fit, "input.inputs.0").Models, "Shelly 2.5")
}

// A list the template holds as one setting is named once.
func TestFitEveryDevice_NamesAListOnce(t *testing.T) {
	fit := every(`{"system":{"device":{"eco_mode":true,"lat_lon":[50.1,4.2]}}}`)
	require.NotNil(t, fit)
	require.Len(t, fit.Refused, 1, "%+v", fit.Refused)
	assert.Equal(t, "system.device.lat_lon", fit.Refused[0].Path)
}

func TestFitEveryDevice_WhatTwoDevicesCannotShare(t *testing.T) {
	static := every(`{"wifi":{"ipv4mode":"static","static_ip":{"ip":"192.0.2.20","netmask":"255.255.255.0"}}}`)
	assert.Equal(t, "address", refusing(t, static, "wifi.ipv4mode").Shared)
	assert.Equal(t, "address", refusing(t, static, "wifi.static_ip.ip").Shared)
	assert.Len(t, static.Refused, 2, "%+v", static.Refused)
	assert.False(t, static.Fits)

	alone := every(`{"wifi":{"static_ip":{"ip":"192.0.2.20"}}}`)
	assert.Equal(t, "address", refusing(t, alone, "wifi.static_ip.ip").Shared)

	wired := refusing(t, every(`{"network":{"eth":{"ipv4mode":"static","ip":{"ip":"192.0.2.20"}}}}`), "network.eth.ipv4mode")
	assert.Equal(t, "address", wired.Shared)
	assert.True(t, wired.AllFirstGen)

	// The static mode alone gives no address that two devices could share.
	assert.Empty(t, refusing(t, every(`{"network":{"eth":{"ipv4mode":"static"}}}`), "network.eth.ipv4mode").Shared)

	client := refusing(t, every(`{"mqtt":{"id":"porch"}}`), "mqtt.id")
	assert.Equal(t, "client_id", client.Shared)
	assert.Empty(t, client.Models)
	assert.Empty(t, client.SecondGen)

	// DHCP, an address DHCP leaves unused, and names and coordinates are no reason.
	for _, config := range []string{
		`{"wifi":{"ipv4mode":"dhcp"}}`,
		`{"wifi":{"ipv4mode":"dhcp","static_ip":{"ip":"192.0.2.20"}}}`,
		`{"location":{"lat":50.5,"lng":4.5}}`,
	} {
		fit := every(config)
		require.NotNil(t, fit)
		assert.True(t, fit.Fits, "%s: %+v", config, fit.Refused)
	}
}

// Every place where apply refuses before its first write: the card says what the template alone
// decides, and the guide names what hangs on the state of a device.
func TestFitEveryDevice_EveryRefusalBeforeTheFirstWrite(t *testing.T) {
	raw, err := os.ReadFile("../../docs/guides/ui-guide.md")
	require.NoError(t, err)
	guide := strings.Join(strings.Fields(string(raw)), " ")

	mode := func(mode, settings string) string {
		return `{"system":{"device":{"mode":"` + mode + `"}},` + settings + `}`
	}
	unordered := mode("white", `"light":{"lights":[{"id":1,"btn_reverse":true},{"id":0,"btn_reverse":true}]}`)
	const firmware = "a setting that old firmware does not know"

	for _, c := range []struct {
		name, config string
		// path is a row the card holds, with the second generation mark and a model it lists or not.
		path, second, model, notModel string
		// label is in the name the page shows for that row.
		label string
		// absent is a row the card does not hold.
		absent string
		fits   bool
		// leftOutOn is a model to which a send leaves a part of the template out.
		leftOutOn string
		// guide is what the guide says about a refusal that the card cannot know.
		guide string
	}{
		{name: "first generation check", config: `{"auth":{"enable":true,"user":"admin"}}`,
			path: "auth.pass", second: "every", model: "Shelly 1"},
		{name: "second generation check", config: `{"mqtt":{"keep_alive":60}}`, path: "mqtt.keep_alive", second: "every"},
		{name: "empty network name", config: `{"wifi":{"ssid":"","password":"made-up-secret"}}`,
			path: "wifi.ssid", second: "every", absent: "wifi.password"},
		{name: "color has one channel", config: mode("color", `"light":{"lights":[{"id":1,"default_state":"off"}]}`),
			path: "light.lights.1.default_state", second: "some", model: "Shelly RGBW2"},
		{name: "white has no effect", config: mode("white", `"light":{"lights":[{"id":0,"effect":1}]}`),
			path: "light.lights.0.effect", second: "every", model: "Shelly RGBW2"},
		{name: "white button on the first channel only", config: mode("white", `"light":{"lights":[{"id":1,"btn_type":"toggle"}]}`),
			path: "light.lights.1.btn_type", second: "every", model: "Shelly RGBW2"},
		{name: "light ids out of order", config: unordered,
			path: "light.lights.1.btn_reverse", second: "every", notModel: "Shelly RGBW2"},
		{name: "light ids out of order, the ids", config: unordered, path: "light.lights.1.id", model: "Shelly RGBW2"},
		{name: "inputs of a roller", config: mode("roller", `"input":{"inputs":[{"id":0,"mode":"momentary"}]}`),
			path: "input.inputs.0.mode", second: "some", model: "Shelly 2.5"},
		{name: "leading edge", config: `{"dimming":{"leading_edge":true}}`,
			path: "dimming.leading_edge", second: "every", notModel: "Shelly Dimmer 2", leftOutOn: "Shelly Dimmer"},
		{name: "a light the device does not report", config: `{"light":{"lights":[{"id":0}]}}`,
			leftOutOn: "Shelly 1", guide: "a part, input or light the device does not report"},
		{name: "a light with only its id", config: `{"light":{"lights":[{"id":0}]}}`,
			path: "light.lights.0", second: "some", label: "Item 0"},
		{name: "a light with only its id beside one with a setting", config: `{"light":{"lights":[{"id":0,"default_state":"off"},{"id":1}]}}`,
			path: "light.lights.1", second: "some", label: "Item 1"},
		{name: "a light with a negative number has one row", config: `{"light":{"lights":[{"id":-1}]}}`,
			path: "light.lights.-1.id", second: "every", absent: "light.lights.-1"},
		{name: "no cover profile", config: `{"roller":{"max_open_time":20}}`, path: "roller.max_open_time", second: "some",
			guide: "the mode or profile the device is in"},
		{name: "safety switch with two inputs", config: `{"roller":{"input_mode":"dual","safety_mode":"while_closing"}}`,
			path: "roller.safety_mode", second: "every"},
		{name: "two inputs with a safety switch", config: `{"roller":{"input_mode":"dual","safety_mode":"while_closing"}}`,
			path: "roller.input_mode", second: "some"},
		{name: "two inputs, safety switch off", config: `{"roller":{"input_mode":"dual","safety_mode":"disabled"}}`,
			path: "roller.input_mode", second: "some"},
		{name: "a static mode alone is passed on", config: `{"wifi":{"ipv4mode":"static"}}`, fits: true,
			guide: "a static Wi-Fi mode without an address"},
		{name: "a new network without a password", guide: "moves a device to another network is refused without one"},
		{name: "a login with a new network", guide: "a login change and a move to another network in one send"},
		{name: "access point off", guide: `take "off" in one send`},
		{name: "access point on", guide: `"On" needs a password`},
		{name: "keys the firmware does not report", guide: firmware},
		{name: "input wiring", guide: "the inputs and switches are wired another way"},
		{name: "pulse mode of a Dimmer 2", guide: "a Dimmer 2 that has not detected its pulse mode"},
		{name: "Ethernet", guide: "could cut Shelly Manager off"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.guide != "" {
				assert.Contains(t, guide, c.guide)
			}
			if c.config == "" {
				return
			}
			fit := every(c.config)
			require.NotNil(t, fit)
			assert.Equal(t, c.fits, fit.Fits, "refused: %+v", fit.Refused)
			if c.absent != "" {
				for _, r := range fit.Refused {
					assert.NotEqual(t, c.absent, r.Path)
				}
			}
			if c.leftOutOn != "" {
				var models []string
				for _, left := range fit.LeftOut {
					models = append(models, left.Models...)
				}
				assert.Contains(t, models, c.leftOutOn)
			}
			if c.path == "" {
				return
			}
			got := refusing(t, fit, c.path)
			assert.Equal(t, c.second, got.SecondGen)
			if c.model != "" {
				assert.Contains(t, got.Models, c.model)
			}
			assert.Contains(t, got.Name, c.label)
			if c.notModel != "" {
				assert.NotContains(t, got.Models, c.notModel)
			}
		})
	}
}

func TestFitEveryDevice_NeverHoldsAValue(t *testing.T) {
	fit := every(`{"wifi":{"ssid":"made-up-net","password":"made-up-secret","ipv4mode":"static"},` +
		`"auth":{"enable":true,"user":"someone","pass":"made-up-secret"},"mqtt":{"id":"made-up-id"}}`)
	require.NotNil(t, fit)
	raw, err := json.Marshal(fit)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "made-up")
	assert.False(t, fit.Fits)
}

func TestFitEveryDevice_WhenThereIsNothingToSay(t *testing.T) {
	svc := everyService()
	bound := &ServiceConfigTemplate{Scope: ScopeDeviceType, DeviceType: "SHSW-25", Config: json.RawMessage(`{"cloud":{"enable":true}}`)}
	assert.Nil(t, svc.FitEveryDevice(bound), "a template of one model")
	for _, config := range []string{`{}`, `{"mqtt":{}}`, `null`} {
		assert.Nil(t, every(config), config)
	}

	unreadable := every(`{"mqtt":"made-up-secret"}`)
	require.NotNil(t, unreadable)
	assert.False(t, unreadable.Fits)
	assert.Equal(t, "the template cannot be read", unreadable.CheckFailed)
}
