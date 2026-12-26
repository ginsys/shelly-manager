package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

// The typed read of a first-generation reading is the reader apply and verify use, so these pin what
// that reader gives and what the read still adds to it. Names, addresses and passwords are made up.

const oneReaderRelays = `{"name":"Kitchen light","mode":"relay","eco_mode_enabled":true,"discoverable":false,
	"device":{"type":"SHSW-25","hostname":"shellyswitch25-AA11","mac":"AABBCC000001"},
	"wifi_sta":{"enabled":true,"ssid":"testnet","key":"made-up-key","ipv4_method":"static",
		"ip":"192.0.2.10","mask":"255.255.255.0","gw":"192.0.2.1","dns":"192.0.2.53"},
	"mqtt":{"enable":true,"server":"broker.example.net:1884","clean_session":true,"update_period":45},
	"coiot":{"enabled":true,"update_period":20,"peer":""},
	"sntp":{"server":"time.example.net"},"timezone":"Europe/Brussels","lat":50.5,"lng":4.5,
	"relays":[{"name":"Lamp","default_state":"on","auto_on":5,"auto_off":0,"btn_type":"toggle"},
		{"name":"Fan","default_state":"off","auto_on":0,"auto_off":30}],
	"rollers":[{"maxtime_open":20,"maxtime_close":20}]}`

func readTyped(t *testing.T, model, document string) (*configuration.TypedConfiguration, *ConfigurationConversionInfo) {
	t.Helper()
	typed, info, err := (&Handler{}).convertToTypedConfig(json.RawMessage(document),
		&database.Device{Type: model, Settings: `{"model":"` + model + `","gen":1}`})
	require.NoError(t, err)
	return typed, info
}

func TestTypedReadUsesTheNamesOfTheDevice(t *testing.T) {
	typed, _ := readTyped(t, "SHSW-25", oneReaderRelays)

	require.NotNil(t, typed.System)
	require.NotNil(t, typed.System.Device)
	assert.Equal(t, configuration.BoolPtr(true), typed.System.Device.EcoMode, "eco mode")
	assert.Equal(t, strPtr("relay"), typed.System.Device.Mode)
	assert.Equal(t, strPtr("shellyswitch25-AA11"), typed.System.Device.Hostname)
	assert.Equal(t, strPtr("AABBCC000001"), typed.System.Device.MAC)
	assert.Nil(t, typed.System.Device.Profile, "the model is no setting")

	require.NotNil(t, typed.WiFi)
	assert.Equal(t, &configuration.StaticIPConfig{
		IP: strPtr("192.0.2.10"), Netmask: strPtr("255.255.255.0"),
		Gateway: strPtr("192.0.2.1"), Nameserver: strPtr("192.0.2.53"),
	}, typed.WiFi.StaticIP, "fixed address")

	require.NotNil(t, typed.MQTT)
	assert.Equal(t, strPtr("broker.example.net"), typed.MQTT.Server)
	assert.Equal(t, configuration.IntPtr(1884), typed.MQTT.Port)

	require.NotNil(t, typed.Location)
	assert.Equal(t, strPtr("Europe/Brussels"), typed.Location.Timezone)

	assertJSON(t, `{"enable":true,"update_period":20,"peer":""}`, typed.CoIoT)
	assert.Nil(t, typed.Roller, "a relay-mode device has no roller settings")
}

func assertJSON(t *testing.T, want string, got any) {
	t.Helper()
	out, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, want, string(out))
}

func TestTypedReadHoldsRelayValuesPerRelayOnly(t *testing.T) {
	typed, _ := readTyped(t, "SHSW-25", oneReaderRelays)

	require.NotNil(t, typed.Relay)
	assert.Nil(t, typed.Relay.DefaultState, "no default state for all relays")
	assert.Nil(t, typed.Relay.AutoOn, "no auto on for all relays")
	assert.Nil(t, typed.Relay.AutoOff, "no auto off for all relays")
	assert.Nil(t, typed.Relay.ButtonType)
	require.Len(t, typed.Relay.Relays, 2)
	assert.Equal(t, strPtr("on"), typed.Relay.Relays[0].DefaultState)
	assert.Equal(t, strPtr("off"), typed.Relay.Relays[1].DefaultState)
	assert.Equal(t, configuration.IntPtr(5), typed.Relay.Relays[0].AutoOn)
	assert.Equal(t, configuration.IntPtr(30), typed.Relay.Relays[1].AutoOff)
}

func TestTypedReadInventsNoPowerCorrection(t *testing.T) {
	typed, _ := readTyped(t, "SHPLG-S", `{"name":"Porch","max_power":2500,"relays":[{"name":"Lamp"}]}`)

	require.NotNil(t, typed.PowerMetering)
	assert.Equal(t, configuration.IntPtr(2500), typed.PowerMetering.MaxPower)
	assert.Nil(t, typed.PowerMetering.PowerCorrection)

	typed, _ = readTyped(t, "SHSW-1", `{"name":"Porch","relays":[{"name":"Lamp"}]}`)
	assert.Nil(t, typed.PowerMetering, "a model with no power meter")
}

func TestTypedReadOfARollerModeDeviceHasNoRelaySection(t *testing.T) {
	typed, _ := readTyped(t, "SHSW-25", `{"name":"Blind","mode":"roller",
		"relays":[{"name":"up"},{"name":"down"}],"rollers":[{"maxtime_open":20,"maxtime_close":21}]}`)

	assert.Nil(t, typed.Relay)
	require.NotNil(t, typed.Roller)
	assert.Equal(t, configuration.IntPtr(20), typed.Roller.MaxOpenTime)
}

// Keys that neither a device nor the form has at that place are shown in the raw part, not dropped.
func TestTypedReadKeepsWhatItDoesNotReadInRaw(t *testing.T) {
	typed, info := readTyped(t, "SHSW-25", `{"name":"Porch",
		"relay":{"default_state":"on"},"relay_0":{"name":"Lamp"},"tz":"Europe/Brussels","eco_mode":true,
		"wifi":{"ssid":"testnet","pass":"made-up-raw-pass"}}`)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(typed.Raw, &raw))
	for _, key := range []string{"relay", "relay_0", "tz", "eco_mode", "wifi"} {
		assert.Contains(t, raw, key)
		require.Len(t, info.Warnings, 1)
		assert.Contains(t, info.Warnings[0], key)
	}
	assert.Nil(t, typed.WiFi)
	assert.Nil(t, typed.Relay)

	maskTypedSecrets(typed)
	masked, err := json.Marshal(typed)
	require.NoError(t, err)
	assert.NotContains(t, string(masked), "made-up-raw-pass")
}

// A stored value in the form's names, as a template leaves it, is read as such. The form has no light
// and no action section, so the read says it does not show them.
func TestTypedReadOfAStoredTemplateShape(t *testing.T) {
	typed, info := readTyped(t, "SHDM-2", `{"coiot":{"enable":true,"update_period":30},
		"light":{"lights":[{"id":0,"default_state":"on"}]},"actions":[],"system":{"device":{"eco_mode":true}}}`)

	assertJSON(t, `{"enable":true,"update_period":30}`, typed.CoIoT)
	require.NotNil(t, typed.System)
	assert.Equal(t, configuration.BoolPtr(true), typed.System.Device.EcoMode)
	assert.Empty(t, typed.Raw)
	assert.Equal(t, []string{"Settings the typed configuration has no place for, not shown: actions, light"}, info.Warnings)
}

func TestTypedReadOfACoIoTSectionSavedWithTheOldNames(t *testing.T) {
	typed, info := readTyped(t, "SHSW-25",
		`{"coiot":{"enabled":true,"server":"coiot.example.net","port":5683,"period":15}}`)

	assert.True(t, info.HasTypedConfig)
	assert.Empty(t, info.ConvertedFrom, "it is read as it was saved")
	out, err := json.Marshal(typed)
	require.NoError(t, err)
	assert.JSONEq(t, `{"coiot":{"enabled":true,"server":"coiot.example.net","port":5683,"period":15}}`, string(out))
	assert.True(t, NewConfigNormalizer().NormalizeTypedConfig(typed).CoIoT.Enabled)
}

// The normalized read follows the same reader: lights, the MQTT server with its port, and CoIoT.
func TestTypedNormalizedReadFollowsTheReader(t *testing.T) {
	typed, _ := readTyped(t, "SHPLG-S", `{"led_power_disable":true,"led_status_disable":false,
		"mqtt":{"enable":true,"server":"broker.example.net:1884"},"coiot":{"enabled":true}}`)

	got := NewConfigNormalizer().NormalizeTypedConfig(typed)
	assert.Equal(t, configuration.BoolPtr(true), got.Raw.LEDPowerDisable)
	assert.Equal(t, configuration.BoolPtr(false), got.Raw.LEDStatusDisable)
	assert.Equal(t, "broker.example.net:1884", got.MQTT.Server)
	assert.True(t, got.CoIoT.Enabled)
}

// The i3's two push times have no setting apply can write, so they stay whole in the raw part under
// the device's own names.
func TestTypedReadKeepsThePushTimesOfAnI3InRaw(t *testing.T) {
	typed, info := readTyped(t, "SHIX3-1", `{"name":"Hall","inputs":[{"btn_type":"momentary","btn_reverse":0}],
		"longpush_duration_ms":{"min":800,"max":3000},"multipush_time_between_pushes_ms":{"max":500}}`)

	require.NotNil(t, typed.Input)
	assert.Nil(t, typed.Input.LongPushTime)
	assert.Nil(t, typed.Input.MultiPushTime)
	assert.JSONEq(t, `{"longpush_duration_ms":{"min":800,"max":3000},"multipush_time_between_pushes_ms":{"max":500}}`,
		string(typed.Raw))
	require.Len(t, info.Warnings, 1)
	assert.Contains(t, info.Warnings[0], "longpush_duration_ms")
}

// A reading holds the access point password as "pass". A client that still edits it as "key" removes
// or replaces it, and the old password does not stay behind.
func TestTypedEditOfTheOldAccessPointKeyLeavesNoOldPassword(t *testing.T) {
	for name, sent := range map[string]string{"removed": "null", "replaced": `"made-up-new"`, "cleared": `""`} {
		t.Run(name, func(t *testing.T) {
			h, cleanup := typedHandler(t)
			defer cleanup()
			id := typedDevice(t, h, `{"wifi_sta":{"enabled":true,"ssid":"testnet"},`+
				`"wifi_ap":{"enabled":false,"ssid":"shelly","key":"made-up-old"}}`)

			put := serve(h.UpdateTypedDeviceConfig, "PUT", "/api/v1/devices/1/config/typed", id,
				`{"configuration":{"wifi":{"enable":true,"ssid":"testnet",`+
					`"ap":{"enable":false,"ssid":"shelly","key":`+sent+`}}}}`)

			require.Equal(t, http.StatusOK, put.Code, put.Body.String())
			assert.NotContains(t, storedConfig(t, h, id), "made-up-old")
		})
	}
}

// A configuration can hold an access point password and a separate "key". Removing the key leaves the
// password.
func TestTypedEditOfASeparateAccessPointKeyKeepsThePassword(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	id := typedDevice(t, h, `{"wifi":{"enable":true,"ssid":"testnet",`+
		`"ap":{"enable":false,"pass":"made-up-pass","key":"made-up-key"}}}`)

	// The same edit sent again must answer the same way: the first one left no "key" behind.
	for _, send := range []string{"first", "again"} {
		put := serve(h.UpdateTypedDeviceConfig, "PUT", "/api/v1/devices/1/config/typed", id,
			`{"configuration":{"wifi":{"enable":true,"ssid":"testnet","ap":{"enable":false,"key":null}}}}`)

		require.Equal(t, http.StatusOK, put.Code, put.Body.String())
		assert.Contains(t, storedConfig(t, h, id), "made-up-pass", send)
		assert.NotContains(t, storedConfig(t, h, id), "made-up-key", send)
	}
}

// A reading can hold the access point password under the typed name, merged in by a client. The old
// name "key" then says nothing about it.
func TestTypedEditOfAReadingThatNamesThePasswordKeepsIt(t *testing.T) {
	for name, ap := range map[string]string{
		"pass alone": `{"enabled":false,"pass":"made-up-pass"}`,
		"both names": `{"enabled":false,"key":"made-up-old","pass":"made-up-pass"}`,
	} {
		t.Run(name, func(t *testing.T) {
			h, cleanup := typedHandler(t)
			defer cleanup()
			id := typedDevice(t, h, `{"wifi_sta":{"enabled":true,"ssid":"testnet"},"wifi_ap":`+ap+`}`)

			put := serve(h.UpdateTypedDeviceConfig, "PUT", "/api/v1/devices/1/config/typed", id,
				`{"configuration":{"wifi":{"enable":true,"ssid":"testnet","ap":{"enable":false,"key":null}}}}`)

			require.Equal(t, http.StatusOK, put.Code, put.Body.String())
			assert.Contains(t, storedConfig(t, h, id), "made-up-pass")
		})
	}
}

// An access point the reader takes nothing from stays in the raw part.
func TestTypedReadKeepsAnAccessPointItTakesNothingFrom(t *testing.T) {
	typed, info := readTyped(t, "SHSW-25", `{"wifi_sta":{"ssid":"testnet"},"wifi_ap":{"enable":true}}`)

	assert.JSONEq(t, `{"wifi_ap":{"enable":true}}`, string(typed.Raw))
	assert.Contains(t, info.Warnings, "Unconverted settings stored in raw field: wifi_ap")
}

// A section key counts as shown only where the reader took something from it. Otherwise it stays in
// the raw part, with its warning, and its secrets stay masked.
func TestTypedReadKeepsASectionKeyItTakesNothingFrom(t *testing.T) {
	for _, key := range []string{"wifi_sta", "mqtt", "auth", "login", "cloud", "coiot", "sntp", "device"} {
		for name, value := range map[string]string{"unknown names": `{"made_up":1}`, "no object": `"made-up-text"`} {
			t.Run(key+" "+name, func(t *testing.T) {
				typed, info := readTyped(t, "SHSW-25", `{"name":"Hall","`+key+`":`+value+`}`)

				assert.JSONEq(t, `{"`+key+`":`+value+`}`, string(typed.Raw))
				assert.Contains(t, info.Warnings, "Unconverted settings stored in raw field: "+key)
			})
		}
	}

	t.Run("sections the reader takes", func(t *testing.T) {
		typed, info := readTyped(t, "SHSW-25", `{"wifi_sta":{"ssid":"testnet"},"mqtt":{"enable":false},`+
			`"login":{"enabled":false},"cloud":{"enabled":false},"coiot":{"enabled":false},`+
			`"sntp":{"server":"time.example.net"},"device":{"mac":"AABBCC000001"}}`)

		assert.Empty(t, typed.Raw)
		assert.Empty(t, info.Warnings)
	})

	t.Run("a secret in a kept section", func(t *testing.T) {
		h, cleanup := typedHandler(t)
		defer cleanup()
		id := typedDevice(t, h, `{"name":"Hall","mqtt":{"password":"made-up-secret"}}`)

		got := serve(h.GetTypedDeviceConfig, "GET", "/api/v1/devices/1/config/typed", id, "")

		require.Equal(t, http.StatusOK, got.Code, got.Body.String())
		assert.Contains(t, got.Body.String(), `"mqtt"`)
		assert.NotContains(t, got.Body.String(), "made-up-secret")
	})
}

// The limit the channels give is what apply writes. The normalized read shows it, and keeps a flat
// value that says something else beside it.
func TestNormalizedReadShowsThePowerLimitOfTheChannels(t *testing.T) {
	typed, _ := readTyped(t, "SHSW-25",
		`{"mode":"relay","relays":[{"max_power":1000},{"max_power":1000}],"max_power":0}`)

	got := NewConfigNormalizer().NormalizeTypedConfig(typed)

	assert.Equal(t, configuration.IntPtr(1000), got.Raw.MaxPower)
	assert.EqualValues(t, 0, got.Raw.Additional["max_power"])
}

// Apply refuses an input in roller mode, where the inputs belong to the roller.
func TestTypedReadOfARollerHasNoInputs(t *testing.T) {
	document := `{"mode":"roller","inputs":[{"btn_type":"toggle"}],"rollers":[{"maxtime_open":20}]}`

	typed, _ := readTyped(t, "SHSW-25", document)
	assert.Nil(t, typed.Input)

	typed, _ = readTyped(t, "SHSW-25", `{"mode":"relay","inputs":[{"btn_type":"toggle"}]}`)
	assert.NotNil(t, typed.Input, "control: a relay-mode reading keeps its inputs")
}

// A SHSW-25 in relay mode takes its overpower limit from the channels. A flat max_power that says
// something else stays in the raw part.
func TestTypedReadKeepsAFlatMaxPowerTheChannelsDoNotSay(t *testing.T) {
	channels := `"mode":"relay","relays":[{"max_power":1000},{"max_power":1000}]`

	typed, _ := readTyped(t, "SHSW-25", `{`+channels+`,"max_power":0}`)
	assert.JSONEq(t, `{"max_power":0}`, string(typed.Raw))

	typed, _ = readTyped(t, "SHSW-25", `{`+channels+`,"max_power":1000}`)
	assert.Empty(t, typed.Raw, "control: the flat value the channels give is not repeated")
}

// Keys a client merged into a reading under a section's name, which nothing reads from a reading,
// stay in the raw part, with any secret inside masked.
func TestTypedReadKeepsMergedSectionsItDoesNotRead(t *testing.T) {
	typed, info := readTyped(t, "SHPLG-S", `{"name":"Hall","led":{"power_indication":true},`+
		`"schedule":{"enabled":true},"schedules":[{"id":1}],"actions":[{"name":"on","secret_urls":["made-up-url"]}]}`)

	require.Len(t, info.Warnings, 1)
	assert.Contains(t, info.Warnings[0], "actions, led, schedule, schedules")
	maskTypedSecrets(typed)
	assert.NotContains(t, string(typed.Raw), "made-up-url")
	assert.Contains(t, string(typed.Raw), "power_indication")
}

// A key the reader can take a value from, but took none from, stays in the raw part: a Dimmer's
// fade_rate of 0 is outside the range the reader reads.
func TestTypedReadKeepsAKeyItTookNoValueFrom(t *testing.T) {
	typed, info := readTyped(t, "SHDM-1", `{"name":"Hall","fade_rate":0,"transition":2.5,"night_mode":{},"max_power":150}`)

	assert.JSONEq(t, `{"fade_rate":0,"transition":2.5,"night_mode":{},"max_power":150}`, string(typed.Raw))
	require.Len(t, info.Warnings, 1)
	assert.Contains(t, info.Warnings[0], "fade_rate")
}

// The normalized read holds what the reader took: the overpower limit, a switched-off discovery and
// the time server.
func TestTypedNormalizedReadHoldsPowerDiscoveryAndTimeServer(t *testing.T) {
	typed, _ := readTyped(t, "SHPLG-S",
		`{"max_power":2500,"discoverable":false,"sntp":{"server":"time.example.net"}}`)

	got := NewConfigNormalizer().NormalizeTypedConfig(typed)

	assert.Equal(t, configuration.IntPtr(2500), got.Raw.MaxPower)
	assert.Equal(t, configuration.BoolPtr(false), got.Raw.Discoverable)
	assert.Equal(t, "time.example.net", got.SNTP.Server)
}

// A device's PIN is a secret: the raw part shows it as the mask, and a save that sends the mask back,
// or leaves the raw part out, keeps it.
func TestTypedReadMasksThePinCodeAndASaveKeepsIt(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	id := typedDevice(t, h, `{"wifi_sta":{"enabled":true,"ssid":"testnet"},"pin_code":"made-up-pin"}`)

	get := serve(h.GetTypedDeviceConfig, "GET", "/api/v1/devices/1/config/typed", id, "")
	require.Equal(t, http.StatusOK, get.Code, get.Body.String())
	assert.Contains(t, get.Body.String(), `"pin_code":"`+secretMask+`"`)
	assert.NotContains(t, get.Body.String(), "made-up-pin")

	for _, raw := range []string{`,"raw":{"pin_code":"` + secretMask + `"}`, ""} {
		put := serve(h.UpdateTypedDeviceConfig, "PUT", "/api/v1/devices/1/config/typed", id,
			`{"configuration":{"wifi":{"enable":true,"ssid":"testnet"}`+raw+`}}`)
		require.Equal(t, http.StatusOK, put.Code, put.Body.String())
		assert.Contains(t, storedConfig(t, h, id), "made-up-pin")
	}
}

// An access point password read under its old name "key" and saved back keeps the stored password.
func TestTypedSaveOfTheOldAccessPointKeyKeepsThePassword(t *testing.T) {
	h, cleanup := typedHandler(t)
	defer cleanup()
	id := typedDevice(t, h, `{"wifi_sta":{"enabled":true,"ssid":"testnet","key":"made-up-sta"},`+
		`"wifi_ap":{"enabled":false,"ssid":"shelly","key":"made-up-ap"}}`)

	put := serve(h.UpdateTypedDeviceConfig, "PUT", "/api/v1/devices/1/config/typed", id,
		`{"configuration":{"wifi":{"enable":true,"ssid":"testnet","password":"`+secretMask+`",`+
			`"ap":{"enable":false,"ssid":"shelly","key":"`+secretMask+`"}}}}`)
	require.Equal(t, http.StatusOK, put.Code, put.Body.String())

	got := storedConfig(t, h, id)
	assert.Contains(t, got, "made-up-ap")
	assert.Contains(t, got, "made-up-sta")
	assert.NotContains(t, got, secretMask)
}
