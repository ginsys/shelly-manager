package configuration

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// An answer that only says which firmware runs holds no settings: it shows nothing to be missing.
func TestUnreported_AnAnswerOfOnlyTheFirmwareHoldsNoSettings(t *testing.T) {
	dev := &applyTestClient{ip: "192.168.1.50", generation: 1,
		currentRaw: json.RawMessage(`{"fw":"20190516-073020/v1.5.6@c30657ba"}`)}

	result, err := applyWiFiAs(t, "SHSW-1", dev, &DeviceConfiguration{
		WiFi: &WiFiConfiguration{RoamEnable: BoolPtr(true)},
	})

	require.ErrorIs(t, err, ErrUnsupportedSettings)
	assert.Contains(t, err.Error(), "nothing was written")
	assert.Nil(t, result)
	assert.Empty(t, dev.configs)
}

// A part of an answer is no reading: it shows nothing to be missing.
func TestUnreported_APartOfAnAnswerHoldsNoSettings(t *testing.T) {
	desired := &DeviceConfiguration{System: &SystemConfiguration{Device: &TypedDeviceConfig{EcoMode: BoolPtr(true)}}}
	for _, raw := range []string{
		`{"error":"busy"}`, `{"name":"plug"}`,
		`{"_metadata":{},"device_info":{},"fw":"20190516-073020/v1.5.6@c30657ba","name":"plug"}`,
	} {
		_, left := withoutUnreported(desired, json.RawMessage(raw), nil)

		assert.Empty(t, left.Settings, raw)
	}
}

// A section the device does not report has its line although no value of it can be shown.
func TestDifferenceLines_AMissingSectionOfOnlyAPasswordHasItsLine(t *testing.T) {
	for _, d := range []ConfigDifference{
		{Path: "auth", Expected: &AuthConfiguration{Password: StringPtr("s3cret-login")}},
		{Path: "mqtt", Expected: &MQTTConfiguration{Password: StringPtr("s3cret-mqtt")}},
		{Path: "wifi.ap", Expected: &AccessPointConfig{}},
	} {
		lines := DifferenceLines(nil, d)

		require.NotEmpty(t, lines, d.Path)
		assert.NotContains(t, strings.Join(lines, " "), "s3cret", d.Path)
	}
}

// A send refuses what the model does not have, so a comparison does not leave it out either.
func TestUnreported_ASettingTheModelRefusesStaysADifference(t *testing.T) {
	dev := newOldPlug()
	svc, repo := newServiceWithDesiredName(t, "desk plug")
	dev.settings["name"] = "desk plug"
	setDesired(t, repo, &DeviceConfiguration{
		System: &SystemConfiguration{Device: &TypedDeviceConfig{Name: StringPtr("desk plug"), EcoMode: BoolPtr(true)}},
		WiFi:   &WiFiConfiguration{RecoveryReboot: BoolPtr(true)},
	})

	got, err := svc.VerifyDesiredConfig(context.Background(), 1, dev, "SHIX3-1")

	require.NoError(t, err)
	assert.False(t, got.Match)
	assert.Contains(t, resultPaths(got), "wifi.recovery_reboot")
	assert.NotContains(t, resultPaths(got), "system.device.eco_mode", "a setting the model takes is still left out")
}

func TestUnreported_ATimeServerObjectWithoutTheServerIsLeftOut(t *testing.T) {
	desired := &DeviceConfiguration{System: &SystemConfiguration{SNTP: &SNTPConfig{Server: "time.example.net"}}}

	_, left := withoutUnreported(desired, json.RawMessage(`{"wifi_sta":{},"name":"plug","sntp":{}}`), nil)

	assert.Equal(t, []string{"Time server"}, left.Settings)
}

// The refusal can name a leaf under the listed path.
func TestUnreported_ATimeServerASendRefusesStaysADifference(t *testing.T) {
	dev := newOldPlug()
	svc, repo := newServiceWithDesiredName(t, "desk plug")
	dev.settings["name"] = "desk plug"
	setDesired(t, repo, &DeviceConfiguration{System: &SystemConfiguration{SNTP: &SNTPConfig{Server: "not a host"}}})

	got, err := svc.VerifyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")

	require.NoError(t, err)
	assert.False(t, got.Match)
}

func TestRefusedWriteLine_SaysTheFormsTitles(t *testing.T) {
	for write, named := range map[string]string{
		"lights[0].btn_type":  "Light 0 › Button Type",
		"rollers[0].btn_type": SettingName(nil, "roller") + " › Button Type",
	} {
		assert.Equal(t, named+": the device did not confirm the write", RefusedWriteLine(write), write)
	}
}

// A device that reports no mqtt object at all is no old MQTT firmware: the setting is sent.
func TestUnreported_AnMQTTSettingWithoutAnMQTTObjectIsSent(t *testing.T) {
	desired := &DeviceConfiguration{MQTT: &MQTTConfiguration{UpdatePeriod: IntPtr(30)}}

	got, left := withoutUnreported(desired, json.RawMessage(`{"wifi_sta":{},"name":"plug"}`), nil)

	assert.Same(t, desired, got)
	assert.Empty(t, left.Settings)
}

func TestRefusedWriteLine_NamesTheFormField(t *testing.T) {
	for write, field := range map[string]string{
		"wifi_sta.key": "wifi.password", "wifi_sta.ssid": "wifi.ssid", "wifi_sta.enabled": "wifi.enable",
		"wifi_sta.ipv4_method": "wifi.ipv4mode", "wifi_sta.netmask": "wifi.static_ip.netmask",
		"wifi_sta.gateway": "wifi.static_ip.gw", "wifi_sta.dns": "wifi.static_ip.nameserver",
		"wifi_sta.ip": "wifi.static_ip.ip", "wifi_ap.key": "wifi.ap.pass", "wifi_ap.enabled": "wifi.ap.enable",
		"relays[1].auto_off": "relay.relays.1.auto_off", "lights[0].btn_type": "light.lights.0.btn_type",
		"inputs[1].btn_type": "input.inputs.1.mode", "inputs[1].btn_reverse": "input.inputs.1.inverted",
		"rollers[0].maxtime_open": "roller.max_open_time", "rollers[0].swap": "roller.motor_direction",
		"rollers[0].btn_type": "roller.button_type", "night_mode.brightness": "dimming.night_mode_brightness",
		"night_mode.enabled": "dimming.night_mode", "warm_up.time": "dimming.warmup_time",
		"pulse_mode": "dimming.leading_edge", "fade_rate": "dimming.fade_rate",
	} {
		assert.Equal(t, SettingName(nil, field)+": the device did not confirm the write", RefusedWriteLine(write), write)
	}
}

// echoingGen1 refuses every write that carries a secret, and says in its answer what it was sent.
type echoingGen1 struct{ *fakeWiFiDevice }

func echoOf(secret string) error {
	return &shelly.DeviceError{Operation: "POST", Message: "bad value " + url.QueryEscape(secret) + " " + secret[:4]}
}

func (d echoingGen1) SetConfig(_ context.Context, form map[string]interface{}) error {
	password, _ := form["mqtt_pass"].(string)
	if password == "" {
		return &shelly.DeviceError{Operation: "POST", Message: "the device's own words"}
	}
	return echoOf(password)
}

func (d echoingGen1) SetWiFiConfig(_ context.Context, form map[string]interface{}) error {
	return echoOf(form["key"].(string))
}

func (d echoingGen1) SetAPConfig(_ context.Context, form map[string]interface{}) error {
	return echoOf(form["key"].(string))
}

func (d echoingGen1) SetAuth(_ context.Context, _, password string) error { return echoOf(password) }

// A device can echo what it was sent in any shape, so none of its text is kept where the write
// carried a secret.
func TestApplyConfig_ADeviceThatEchoesASecretIsNeverQuoted(t *testing.T) {
	const secret = "s3cr&t w0rd"
	for name, desired := range map[string]*DeviceConfiguration{
		"mqtt": {MQTT: &MQTTConfiguration{Enable: BoolPtr(true), Server: StringPtr("broker.local"),
			User: StringPtr("iot"), Password: StringPtr(secret)}},
		"station": {WiFi: &WiFiConfiguration{SSID: StringPtr("shed"), Password: StringPtr(secret)}},
		"access point": {WiFi: &WiFiConfiguration{
			AccessPoint: &AccessPointConfig{Enable: BoolPtr(true), Password: StringPtr(secret)}}},
		"login": {Auth: &AuthConfiguration{Enable: BoolPtr(true), Username: StringPtr("admin"),
			Password: StringPtr(secret)}},
	} {
		t.Run(name, func(t *testing.T) {
			logFile := filepath.Join(t.TempDir(), "log")
			logger, err := logging.New(logging.Config{Level: logging.LevelDebug, Format: "json", Output: logFile})
			require.NoError(t, err)
			applier := NewConfigApplier(NewGen1Converter(nil), logger)
			applier.writeLogin = true

			result, err := applier.ApplyConfig(context.Background(), echoingGen1{newFakeWiFiDevice()}, desired, "SHSW-1")

			require.NoError(t, err)
			require.NotEmpty(t, result.Failures)
			answer, err := json.Marshal(result)
			require.NoError(t, err)
			logged, err := os.ReadFile(logFile)
			require.NoError(t, err)
			assert.Contains(t, string(logged), "withheld")
			for _, part := range []string{secret, url.QueryEscape(secret), secret[:4]} {
				assert.NotContains(t, string(logged), part)
				assert.NotContains(t, string(answer), part)
			}
		})
	}
}

// Without a password the device's own words stay: they help a person.
func TestApplyConfig_AnMQTTRefusalWithoutAPasswordKeepsTheDevicesWords(t *testing.T) {
	result, err := applyWiFiAs(t, "SHSW-1", echoingGen1{newFakeWiFiDevice()}, &DeviceConfiguration{
		MQTT: &MQTTConfiguration{Enable: BoolPtr(true), Server: StringPtr("broker.local")},
	})

	require.NoError(t, err)
	require.Len(t, result.Failures, 1)
	assert.Contains(t, result.Failures[0].Error, "the device's own words")
}
