package configuration

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A Gen1 firmware can lack a setting that came later. It takes the write without an error and does
// not report the key, so the setting is left out and the rest is sent (ginsys/shelly-manager#1107).

// newOldPlug is a Plug S whose firmware reports no eco mode, no discoverable and no CoIoT.
func newOldPlug() *fakeGen1Device {
	d := newFakeGen1Device()
	d.settings["fw"] = "20190516-073020/v1.5.6@c30657ba"
	d.settings["wifi_sta"] = map[string]interface{}{"enabled": true, "ssid": "home", "ipv4_method": "dhcp"}
	d.settings["mqtt"] = map[string]interface{}{"enable": false, "server": "broker.local:1883", "user": ""}
	return d
}

func laterSettings() *DeviceConfiguration {
	return &DeviceConfiguration{
		System: &SystemConfiguration{Device: &TypedDeviceConfig{
			Name: StringPtr("desk plug"), EcoMode: BoolPtr(false), Discoverable: BoolPtr(true),
		}},
		CoIoT: &CoIoTConfiguration{Enable: BoolPtr(true)},
	}
}

func postedKeys(d *fakeGen1Device) []string {
	var keys []string
	for _, form := range d.posted {
		keys = append(keys, sortedKeys(form)...)
	}
	return keys
}

func resultPaths(result *VerifyResult) []string {
	var paths []string
	for _, d := range result.Differences {
		paths = append(paths, d.Path)
	}
	return paths
}

func sendTo(t *testing.T, dev ShellyClient, desired *DeviceConfiguration) (*ApplyVerifyResult, *ConfigurationService, *mockRepository) {
	t.Helper()
	svc, repo := newServiceWithDesiredName(t, "desk plug")
	setDesired(t, repo, desired)
	result, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")
	require.NoError(t, err)
	return result, svc, repo
}

func TestUnreported_TheRestIsSentAndTheThreeAreNamed(t *testing.T) {
	dev := newOldPlug()

	result, _, repo := sendTo(t, dev, laterSettings())

	assert.Equal(t, []string{"name"}, postedKeys(dev))
	assert.True(t, result.ConfigApplied, "differences: %+v", result.VerifyResult)
	assert.True(t, repo.devices[1].ConfigApplied)
	assert.Equal(t, []string{"Eco mode", "Discoverable", "CoIoT"}, result.ApplyResult.NotSent.Settings)
	assert.Equal(t, "1.5.6", result.ApplyResult.NotSent.Firmware)
	assert.Equal(t, 1, result.ApplyResult.SettingsCount)
	assert.Zero(t, dev.reboots)
}

func TestUnreported_ASendOfOnlySuchSettingsWritesNothing(t *testing.T) {
	dev := newOldPlug()
	desired := laterSettings()
	desired.System.Device.Name = nil

	result, _, _ := sendTo(t, dev, desired)

	assert.Zero(t, dev.setCalls)
	assert.Zero(t, dev.reboots)
	assert.True(t, result.ConfigApplied)
	assert.Len(t, result.ApplyResult.NotSent.Settings, 3)
}

func TestUnreported_AnMQTTSettingTheDeviceLacksDoesNotRestartIt(t *testing.T) {
	dev := newOldPlug()
	desired := &DeviceConfiguration{MQTT: &MQTTConfiguration{
		Enable: BoolPtr(false), Server: StringPtr("broker.local"), Port: IntPtr(1883), UpdatePeriod: IntPtr(30),
	}}

	first, svc, repo := sendTo(t, dev, desired)
	second, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")
	require.NoError(t, err)

	assert.False(t, first.ApplyResult.RequiresReboot)
	assert.False(t, second.ApplyResult.RequiresReboot)
	assert.Zero(t, dev.reboots)
	assert.True(t, second.ConfigApplied)

	desired.MQTT.Server = StringPtr("other.local")
	setDesired(t, repo, desired)
	changed, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")
	require.NoError(t, err)
	assert.True(t, changed.ApplyResult.RequiresReboot, "a real MQTT change still restarts")
}

func TestUnreported_RoamingAndRecoveryNoLongerRefuseTheSend(t *testing.T) {
	dev := newFakeWiFiDevice() // reports neither key
	desired := &DeviceConfiguration{
		System: &SystemConfiguration{Device: &TypedDeviceConfig{Name: StringPtr("desk plug")}},
		WiFi:   &WiFiConfiguration{RoamEnable: BoolPtr(true), RoamThreshold: IntPtr(-70), RecoveryReboot: BoolPtr(true)},
	}

	result, _, _ := sendTo(t, dev, desired)

	assert.Equal(t, []string{"name"}, postedKeys(dev.fakeGen1Device))
	assert.True(t, result.ConfigApplied)
	assert.Equal(t, []string{"Roaming", "Roaming threshold", "Wi-Fi recovery restart"}, result.ApplyResult.NotSent.Settings)
}

// A key the device reported before the write and does not report after it is no missing firmware.
func TestUnreported_AKeyThatGoesMissingAfterTheWriteStaysAFailure(t *testing.T) {
	dev := newOldPlug()
	dev.settings["discoverable"] = false
	dev.onWrite = func() { delete(dev.settings, "discoverable") }

	result, _, repo := sendTo(t, dev, &DeviceConfiguration{
		System: &SystemConfiguration{Device: &TypedDeviceConfig{Discoverable: BoolPtr(true)}},
	})

	assert.Equal(t, []string{"discoverable"}, postedKeys(dev))
	assert.False(t, result.ConfigApplied)
	assert.False(t, repo.devices[1].ConfigApplied)
	require.NotNil(t, result.VerifyResult)
	assert.False(t, result.VerifyResult.Match)
}

// A key that is there with null, false, nothing or an unknown value is reported: it stays a difference.
func TestUnreported_AReportedKeyWithAnOddValueStaysAFailure(t *testing.T) {
	for name, value := range map[string]interface{}{"null": nil, "false": false, "text": "maybe", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			dev := newOldPlug()
			dev.settings["discoverable"] = value
			dev.settings["coiot"] = nil
			dev.settings["sntp"] = map[string]interface{}{"server": ""}
			dev.ignoreWrites = true

			result, _, _ := sendTo(t, dev, &DeviceConfiguration{
				System: &SystemConfiguration{
					Device: &TypedDeviceConfig{Discoverable: BoolPtr(true)},
					SNTP:   &SNTPConfig{Server: "time.example.net"},
				},
				CoIoT: &CoIoTConfiguration{Enable: BoolPtr(true)},
			})

			assert.ElementsMatch(t, []string{"discoverable", "coiot_enable", "sntp_server"}, postedKeys(dev))
			assert.False(t, result.ConfigApplied)
			assert.Empty(t, result.ApplyResult.NotSent.Settings)
		})
	}
}

// The list of what may be left out is closed: nothing that signs in, joins a network or holds a
// password is ever on it.
func TestUnreported_TheListIsClosed(t *testing.T) {
	everything := &DeviceConfiguration{
		WiFi: &WiFiConfiguration{
			Enable: BoolPtr(true), SSID: StringPtr("home"), Password: StringPtr("pw"), IPv4Mode: StringPtr("dhcp"),
			AccessPoint: &AccessPointConfig{Enable: BoolPtr(false), Password: StringPtr("pw")},
			RoamEnable:  BoolPtr(true), RoamThreshold: IntPtr(-70), RecoveryReboot: BoolPtr(true),
		},
		MQTT: &MQTTConfiguration{
			Enable: BoolPtr(true), Server: StringPtr("broker.local"), User: StringPtr("iot"), Password: StringPtr("pw"),
			ClientID: StringPtr("plug"), CleanSession: BoolPtr(true), KeepAlive: IntPtr(60), UpdatePeriod: IntPtr(30),
		},
		Auth: &AuthConfiguration{Enable: BoolPtr(true), Username: StringPtr("admin"), Password: StringPtr("pw")},
		System: &SystemConfiguration{
			Device: &TypedDeviceConfig{Name: StringPtr("n"), EcoMode: BoolPtr(true), Discoverable: BoolPtr(true), Mode: StringPtr("relay")},
			SNTP:   &SNTPConfig{Server: "time.example.net"},
		},
		Cloud:    &CloudConfiguration{Enable: BoolPtr(false)},
		Location: &LocationConfiguration{Timezone: StringPtr("Europe/Brussels")},
		LED:      &LEDConfig{PowerIndication: BoolPtr(true), NetworkIndication: BoolPtr(true)},
		CoIoT:    &CoIoTConfiguration{Enable: BoolPtr(true), UpdatePeriod: IntPtr(15), Peer: StringPtr("")},
	}
	before, err := json.Marshal(everything)
	require.NoError(t, err)

	// The mark of a whole answer is the wifi_sta object: a null or a number is none.
	for _, mark := range []string{`null`, `1`, `[]`, `"home"`} {
		assert.Nil(t, readingOf(json.RawMessage(`{"wifi_sta":`+mark+`,"name":"n"}`)), "wifi_sta %s", mark)
	}
	got, left := withoutUnreported(everything, json.RawMessage(`{"wifi_sta":{},"name":"n","mqtt":{}}`), nil)

	assert.Equal(t, []string{
		"system.device.eco_mode", "system.device.discoverable", "led.power_indication", "led.network_indication",
		"coiot.enable", "coiot.update_period", "coiot.peer", "system.sntp",
		"mqtt.clean_session", "mqtt.keep_alive", "mqtt.update_period",
		"wifi.roam_enable", "wifi.roam_threshold", "wifi.recovery_reboot",
	}, left.paths)
	kept, err := json.Marshal(got)
	require.NoError(t, err)
	for _, want := range []string{`"ssid":"home"`, `"password":"pw"`, `"user":"iot"`, `"user":"admin"`, `"mode":"relay"`, `"name":"n"`} {
		assert.Contains(t, string(kept), want)
	}
	assert.Equal(t, 4, strings.Count(string(kept), `"pw"`), "all four passwords stay")
	after, err := json.Marshal(everything)
	require.NoError(t, err)
	assert.JSONEq(t, string(before), string(after), "the caller's configuration is not changed")
}

func TestUnreported_NoReadingLeavesNothingOut(t *testing.T) {
	for name, raw := range map[string]string{
		"absent": "", "empty object": "{}", "unreadable": "not json", "a list": "[]",
		"metadata only": `{"_metadata":{"generation":1},"device_info":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			desired := laterSettings()

			got, left := withoutUnreported(desired, json.RawMessage(raw), nil)

			assert.Same(t, desired, got)
			assert.Empty(t, left.Settings)
		})
	}
}

// Roaming rides the same POST as the name, so without a reading nothing is written.
func TestUnreported_ARoamingWriteWithoutAReadingIsStillRefused(t *testing.T) {
	for name, raw := range map[string]string{"empty object": "{}", "unreadable": "not json", "absent": ""} {
		t.Run(name, func(t *testing.T) {
			dev := &applyTestClient{ip: "192.168.1.50", generation: 1, currentRaw: json.RawMessage(raw)}

			result, err := applyWiFiAs(t, "SHSW-1", dev, &DeviceConfiguration{
				WiFi: &WiFiConfiguration{RecoveryReboot: BoolPtr(true)},
			})

			require.Error(t, err)
			assert.Nil(t, result)
			assert.Contains(t, err.Error(), "nothing was written")
			assert.Empty(t, dev.configs)
		})
	}
}

// Drift has no send: the reading alone decides, and a reading that holds the key shows it again.
func TestUnreported_ALaterReadingWithTheKeyDiffersAndCanBeSent(t *testing.T) {
	dev := newOldPlug()
	_, svc, _ := sendTo(t, dev, laterSettings())

	inStep, err := svc.VerifyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")
	require.NoError(t, err)
	assert.True(t, inStep.Match, "differences: %+v", inStep.Differences)

	// The new firmware.
	dev.settings["discoverable"] = false
	after, err := svc.VerifyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")
	require.NoError(t, err)
	assert.Equal(t, []string{"system.device.discoverable"}, resultPaths(after))

	sent, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")
	require.NoError(t, err)
	assert.True(t, sent.ConfigApplied)
	assert.Equal(t, true, dev.settings["discoverable"])
	assert.Equal(t, []string{"Eco mode", "CoIoT"}, sent.ApplyResult.NotSent.Settings)
}

// The table of the settings names them too, and counts none of them as differing.
func TestUnreported_TheStoredReadingListsThemAsNotReported(t *testing.T) {
	got := keptComparison(t, desiredJSON(t, &DeviceConfiguration{
		System: &SystemConfiguration{
			Device: &TypedDeviceConfig{Discoverable: BoolPtr(true)},
			SNTP:   &SNTPConfig{Server: "time.example.net"},
		},
	}), `{"_metadata":{"generation":1},"fw":"20190516-073020/v1.5.6@c30657ba","wifi_sta":{},"name":"plug"}`)

	assert.Zero(t, got.Differs, "%+v", got.Lines)
	require.NotNil(t, got.NotSent)
	assert.Equal(t, []string{"Discoverable", "Time server"}, got.NotSent.Settings)
	assert.Equal(t, "1.5.6", got.NotSent.Firmware)
	for _, path := range []string{"system.device.discoverable", "system.sntp.server"} {
		line := lineAt(t, got, path)
		assert.Equal(t, LineNotChecked, line.State, path)
		assert.Equal(t, WhyNotReported, line.Why, path)
	}
}
