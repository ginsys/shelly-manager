package configuration

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// A first generation reading and a second generation one, as the read of a device stores them.
const (
	keptGen1 = `{"_metadata":{"generation":1},"name":"porch","mqtt":{"enable":true,"server":"broker:1883","user":"shelly"},` +
		`"wifi_sta":{"enabled":true,"ssid":"home"},"login":{"enabled":false,"username":"admin"},` +
		`"relays":[{"name":"lamp","default_state":"off"},{"name":"fan","default_state":"on"}],"lat":50.85000,"lng":4.35}`
	keptGen2 = `{"_metadata":{"generation":2},"device_info":{"auth_en":true},"sys":{"device":{"name":"porch"}},` +
		`"switch:0":{"id":0,"name":"lamp","initial_state":"restore_last"},"switch:1":{"id":1,"name":"fan"}}`
)

// keptComparison compares the desired configuration with one stored reading of device 1.
func keptComparison(t *testing.T, desired, reading string) *KeptComparison {
	t.Helper()
	service, _, db := newDriftService(t, desired)
	if reading != "" {
		storeReading(t, db, reading, "synced")
	}
	got, err := service.CompareKeptReading(1)
	require.NoError(t, err)
	return got
}

func storeReading(t *testing.T, db *gorm.DB, reading, status string) {
	t.Helper()
	at := time.Date(2026, 12, 25, 9, 12, 0, 0, time.UTC)
	require.NoError(t, db.Create(&DeviceConfig{
		DeviceID: 1, Config: json.RawMessage(reading), LastSynced: &at, SyncStatus: status,
	}).Error)
}

func desiredJSON(t *testing.T, config *DeviceConfiguration) string {
	t.Helper()
	raw, err := json.Marshal(config)
	require.NoError(t, err)
	return string(raw)
}

func lineAt(t *testing.T, c *KeptComparison, path string) ComparisonLine {
	t.Helper()
	for _, line := range c.Lines {
		if line.Path == path {
			return line
		}
	}
	require.Failf(t, "no line", "no line for %s in %+v", path, c.Lines)
	return ComparisonLine{}
}

func TestCompareKeptReading_States(t *testing.T) {
	got := keptComparison(t, desiredJSON(t, &DeviceConfiguration{
		System: &SystemConfiguration{Device: &TypedDeviceConfig{Name: StringPtr("hall")}},
		MQTT:   &MQTTConfiguration{User: StringPtr("shelly")},
	}), keptGen1)

	differs := lineAt(t, got, "system.device.name")
	assert.Equal(t, LineDiffers, differs.State)
	assert.Equal(t, "hall", differs.Set)
	assert.Equal(t, "porch", differs.Device)
	assert.Equal(t, LineSame, lineAt(t, got, "mqtt.user").State)

	deviceOnly := lineAt(t, got, "mqtt.server")
	assert.Equal(t, LineNotSet, deviceOnly.State)
	assert.Nil(t, deviceOnly.Set)
	assert.Equal(t, "broker", deviceOnly.Device)

	assert.Equal(t, 1, got.Differs)
	require.NotNil(t, got.ReadAt)
	assert.Equal(t, 2026, got.ReadAt.Year())
}

func TestCompareKeptReading_APasswordIsNeverComparedNorSent(t *testing.T) {
	got := keptComparison(t, desiredJSON(t, &DeviceConfiguration{
		WiFi: &WiFiConfiguration{Password: StringPtr("wifi-s3cret")},
		MQTT: &MQTTConfiguration{Password: StringPtr("mqtt-s3cret")},
		Auth: &AuthConfiguration{Password: StringPtr("login-s3cret")},
	}), keptGen1)

	for _, path := range []string{"wifi.password", "mqtt.pass", "auth.pass"} {
		line := lineAt(t, got, path)
		assert.Equal(t, LineNotChecked, line.State, path)
		assert.True(t, line.Secret, path)
		assert.Nil(t, line.Set, path)
		assert.Nil(t, line.Device, path)
	}
	body, err := json.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "s3cret")
	assert.Zero(t, got.Differs)
}

func TestCompareKeptReading_ToleranceAndSecondWordAreTheSame(t *testing.T) {
	gen1 := keptComparison(t, desiredJSON(t, &DeviceConfiguration{
		Location: &LocationConfiguration{Latitude: Float64Ptr(50.85001)},
	}), `{"_metadata":{"generation":1},"lat":50.85,"lng":4.35}`)
	assert.Equal(t, LineSame, lineAt(t, gen1, "location.lat").State)

	gen2 := keptComparison(t, desiredJSON(t, &DeviceConfiguration{
		Relay: &RelayConfig{Relays: []SingleRelayConfig{{ID: 0, DefaultState: StringPtr("last")}}},
	}), keptGen2)
	assert.Equal(t, LineSame, lineAt(t, gen2, "relay.relays.0.default_state").State)
}

// Apply pairs a channel of either generation by its id.
func TestCompareKeptReading_ChannelsArePairedAsApplyPairsThem(t *testing.T) {
	gen2 := keptComparison(t, desiredJSON(t, &DeviceConfiguration{
		Relay: &RelayConfig{Relays: []SingleRelayConfig{{ID: 1, Name: StringPtr("fan")}}},
	}), keptGen2)
	set := lineAt(t, gen2, "relay.relays.0.name")
	assert.Equal(t, LineSame, set.State)
	require.NotNil(t, set.Item)
	assert.Equal(t, 1, *set.Item)
	other := lineAt(t, gen2, "relay.relays.1.name")
	assert.Equal(t, LineNotSet, other.State)
	assert.Equal(t, "lamp", other.Device)
	require.NotNil(t, other.Item)
	assert.Equal(t, 0, *other.Item)

	gen1 := keptComparison(t, desiredJSON(t, &DeviceConfiguration{
		Relay: &RelayConfig{Relays: []SingleRelayConfig{{ID: 0, Name: StringPtr("lamp")}, {ID: 1, Name: StringPtr("heater")}}},
	}), keptGen1)
	assert.Equal(t, LineSame, lineAt(t, gen1, "relay.relays.0.name").State)
	assert.Equal(t, LineDiffers, lineAt(t, gen1, "relay.relays.1.name").State)

	// A lone later channel is the device's channel of that id, whatever its place here.
	lone := keptComparison(t, desiredJSON(t, &DeviceConfiguration{
		Relay: &RelayConfig{Relays: []SingleRelayConfig{{ID: 1, Name: StringPtr("lamp")}}},
	}), keptGen1)
	assert.Equal(t, LineDiffers, lineAt(t, lone, "relay.relays.0.name").State)
}

// What verify leaves out of the comparison and the device reports is still what is set here.
func TestCompareKeptReading_ASettingVerifyLeavesOutStaysSetHere(t *testing.T) {
	passwords := keptComparison(t, desiredJSON(t, &DeviceConfiguration{
		WiFi: &WiFiConfiguration{Password: StringPtr("wifi-s3cret")},
		MQTT: &MQTTConfiguration{Password: StringPtr("mqtt-s3cret")},
		Auth: &AuthConfiguration{Password: StringPtr("login-s3cret")},
	}), `{"_metadata":{"generation":1},"wifi_sta":{"enabled":true,"ssid":"home","key":"read-s3cret"},`+
		`"mqtt":{"enable":true,"pass":"read-s3cret"},"login":{"enabled":false,"password":"read-s3cret"}}`)
	for _, path := range []string{"wifi.password", "mqtt.pass", "auth.pass"} {
		line := lineAt(t, passwords, path)
		assert.Equal(t, LineNotChecked, line.State, path)
		assert.True(t, line.Secret, path)
		assert.Nil(t, line.Set, path)
		assert.Nil(t, line.Device, path)
	}
	body, err := json.Marshal(passwords)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "s3cret")

	// A dimmer that does not warm up keeps its warm-up values, which verify does not compare.
	service, _, _ := newDriftService(t, "")
	dimmer := &KeptComparison{}
	_, err = service.compareReading(dimmer, &DeviceConfiguration{Dimming: &DimmingConfig{
		WarmupEnabled: BoolPtr(false), WarmupBrightness: IntPtr(40),
	}}, map[string]string{"dimming.warmup_brightness": "house"},
		json.RawMessage(`{"_metadata":{"generation":1},"warm_up":{"enabled":false,"brightness":20}}`), "SHDM-2")
	require.NoError(t, err)
	line := lineAt(t, dimmer, "dimming.warmup_brightness")
	assert.Equal(t, LineNotChecked, line.State)
	assert.EqualValues(t, 40, deref(line.Set))
	assert.EqualValues(t, 20, deref(line.Device))
	assert.Equal(t, "house", line.Source)
}

// deref is the value of a line, whether it holds the value or a pointer to it.
func deref(value any) any {
	if pointer, ok := value.(*int); ok {
		return *pointer
	}
	return value
}

// A reading lacks a single setting: that differs, and says nothing about a channel or section.
func TestCompareKeptReading_AMissingSettingIsNoMissingSection(t *testing.T) {
	got := keptComparison(t, desiredJSON(t, &DeviceConfiguration{
		MQTT: &MQTTConfiguration{Server: StringPtr("broker")},
	}), `{"_metadata":{"generation":1},"mqtt":{"enable":true}}`)

	line := lineAt(t, got, "mqtt.server")
	assert.Equal(t, LineDiffers, line.State)
	assert.Empty(t, line.Why)
}

func TestCompareKeptReading_AnActionNamesWhereItIsSet(t *testing.T) {
	service, _, _ := newDriftService(t, "")
	got := &KeptComparison{}

	_, err := service.compareReading(got, &DeviceConfiguration{
		Actions: &[]ActionConfig{{Name: "out_on_url", Index: 0, Enabled: BoolPtr(true)}},
	}, map[string]string{"actions": "house"}, json.RawMessage(keptGen1), "SHSW-1")

	require.NoError(t, err)
	assert.Equal(t, "house", lineAt(t, got, "actions.0.enabled").Source)
}

// An empty part, or a number that no generation has, says nothing about the generation.
func TestCompareKeptReading_AGenerationIsNotGuessed(t *testing.T) {
	for _, reading := range []string{`{"sys":null}`, `{"wifi_sta":null}`, `{"_metadata":{"generation":-1},"wifi_sta":{}}`} {
		got := keptComparison(t, desiredNamed(t, "hall"), reading)

		assert.Equal(t, reasonGeneration, got.Reason, reading)
		assert.Zero(t, got.Differs, reading)
	}
}

// The log says why, and quotes no value of the reading.
func TestCompareKeptReading_TheLogQuotesNoValue(t *testing.T) {
	file := filepath.Join(t.TempDir(), "log")
	logger, err := logging.New(logging.Config{Level: "debug", Output: file})
	require.NoError(t, err)
	service, _, db := newDriftService(t, desiredNamed(t, "hall"))
	service.logger = logger
	storeReading(t, db, `{}`, "synced")
	require.NoError(t, db.Exec("UPDATE device_configs SET config = ?",
		`{"_metadata":{"generation":1},"wifi_sta":{"key":987654321e999}}`).Error)

	got, err := service.CompareKeptReading(1)
	require.NoError(t, err)
	assert.Equal(t, reasonReading, got.Reason)

	logged, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Contains(t, string(logged), "cannot be read as")
	assert.NotContains(t, string(logged), "987654321")

	// A saved value that is no time is quoted by the decoder, also one with the words of another error.
	for _, value := range []string{"made-up-token", "unknown field made-up-token"} {
		_, err = parseComparableDesiredConfig(`{"power_metering":{"energy_reset":"` + value + `"}}`)
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrUnsupportedSettings)
		// The bulk download logs the error's own text.
		assert.NotContains(t, err.Error(), "made-up-token")
		service.logNotCompared(1, err)
		logged, err = os.ReadFile(file)
		require.NoError(t, err)
		assert.NotContains(t, string(logged), "made-up-token")
	}
}

func TestCompareKeptReading_AChannelTheDeviceDoesNotHaveIsOneLine(t *testing.T) {
	got := keptComparison(t, desiredJSON(t, &DeviceConfiguration{
		Relay: &RelayConfig{Relays: []SingleRelayConfig{{ID: 3, Name: StringPtr("gate"), AutoOff: IntPtr(5)}}},
	}), keptGen2)

	line := lineAt(t, got, "relay.relays.0")
	assert.Equal(t, LineDiffers, line.State)
	assert.Equal(t, WhyNotOnDevice, line.Why)
	assert.Nil(t, line.Set)
	require.NotNil(t, line.Item)
	assert.Equal(t, 3, *line.Item)
	assert.Equal(t, 1, got.Differs)
	for _, other := range got.Lines {
		assert.False(t, strings.HasPrefix(other.Path, "relay.relays.0."), "%s stands beside the absent channel", other.Path)
	}
}

// What the table says differs is what verify names for the same answer of the device.
func TestCompareKeptReading_AgreesWithVerify(t *testing.T) {
	desired := &DeviceConfiguration{
		System:   &SystemConfiguration{Device: &TypedDeviceConfig{Name: StringPtr("hall")}},
		MQTT:     &MQTTConfiguration{Server: StringPtr("other:1884"), User: StringPtr("shelly")},
		Location: &LocationConfiguration{Latitude: Float64Ptr(51)},
		Relay: &RelayConfig{Relays: []SingleRelayConfig{
			{ID: 0, DefaultState: StringPtr("on")}, {ID: 1, DefaultState: StringPtr("on")},
		}},
	}
	got := keptComparison(t, desiredJSON(t, desired), keptGen1)

	client := new(mockShellyClient)
	client.On("GetConfig", mock.Anything).Return(&shelly.DeviceConfig{Raw: json.RawMessage(keptGen1)}, nil)
	client.On("GetIP").Return("192.0.2.1")
	verified, err := NewConfigVerifier(NewGen1Converter(nil), nil).VerifyConfig(context.Background(), client, desired, "SHSW-1")
	require.NoError(t, err)

	var named, shown []string
	for _, difference := range verified.Differences {
		named = append(named, difference.Path)
	}
	for _, line := range got.Lines {
		if line.State == LineDiffers {
			shown = append(shown, line.Path)
		}
	}
	require.NotEmpty(t, named)
	assert.ElementsMatch(t, named, shown)
	assert.Equal(t, len(named), got.Differs)
}

func TestCompareKeptReading_ActionsAreNotInAReading(t *testing.T) {
	got := keptComparison(t, desiredJSON(t, &DeviceConfiguration{
		Actions: &[]ActionConfig{{Name: "out_on_url", Index: 0, Enabled: BoolPtr(true), SecretURLs: &[]string{"http://192.0.2.9/t0ken"}}},
	}), keptGen1)

	enabled := lineAt(t, got, "actions.0.enabled")
	assert.Equal(t, LineNotChecked, enabled.State)
	assert.Equal(t, WhyNotInReading, enabled.Why)
	assert.Equal(t, "out_on_url", enabled.Name)
	assert.True(t, lineAt(t, got, "actions.0.secret_urls").Secret)
	body, err := json.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "t0ken")
	assert.Zero(t, got.Differs)
}

// A stored configuration that was edited or restored is no reading, and neither is no row at all.
func TestCompareKeptReading_OnlyAReadingIsCompared(t *testing.T) {
	desired := desiredNamed(t, "hall")
	for _, status := range []string{"pending", "error", ""} {
		service, _, db := newDriftService(t, desired)
		if status != "" {
			storeReading(t, db, keptGen1, status)
		}
		got, err := service.CompareKeptReading(1)
		require.NoError(t, err)

		assert.Nil(t, got.ReadAt, status)
		assert.Zero(t, got.Differs, status)
		require.Len(t, got.Lines, 1, status)
		assert.Equal(t, LineNotRead, got.Lines[0].State, status)
		assert.Equal(t, "hall", got.Lines[0].Set, status)
		assert.Nil(t, got.Lines[0].Device, status)
	}
}

func TestCompareKeptReading_AFailedReadKeepsTheLastReading(t *testing.T) {
	service, _, db := newDriftService(t, desiredNamed(t, "porch"))
	storeReading(t, db, keptGen1, "synced")
	silent := new(mockShellyClient)
	silent.On("GetInfo", mock.Anything).Return((*shelly.DeviceInfo)(nil), errors.New("no answer"))
	_, err := service.ImportFromDevice(1, silent)
	require.Error(t, err)

	got, err := service.CompareKeptReading(1)
	require.NoError(t, err)

	assert.Equal(t, LineSame, lineAt(t, got, "system.device.name").State)
	require.NotNil(t, got.ReadAt)
	assert.Equal(t, 25, got.ReadAt.UTC().Day())
}

// A reason says what failed, and quotes nothing that is stored: a stored value can be a secret.
func TestCompareKeptReading_AComparisonThatFailsSaysWhy(t *testing.T) {
	name := `{"system":{"device":{"name":"hall"}}}`
	for failure, stored := range map[string]struct{ desired, reading string }{
		"a setting nobody knows":  {`{"system":{"device":{"name":"hall"}},"s3cret-field":1}`, keptGen1},
		"no generation":           {name, `{"something":"s3cret"}`},
		"a value of a wrong kind": {name, `{"_metadata":{"generation":"s3cret"}}`},
		"a text that is no JSON":  {name, `{"s3cret":`},
	} {
		service, _, db := newDriftService(t, stored.desired)
		storeReading(t, db, `{}`, "synced")
		// Written past the model, which refuses to store a text that is no JSON.
		require.NoError(t, db.Exec("UPDATE device_configs SET config = ?", stored.reading).Error)
		got, err := service.CompareKeptReading(1)
		require.NoError(t, err, failure)

		assert.NotEmpty(t, got.Reason, failure)
		assert.NotContains(t, got.Reason, "s3cret", failure)
		assert.Zero(t, got.Differs, failure)
		require.NotEmpty(t, got.Lines, failure)
		for _, line := range got.Lines {
			assert.Equal(t, LineNotChecked, line.State, failure)
		}
	}
}

// Wanted settings that cannot be read are an error, never an empty set of settings.
func TestCompareKeptReading_UnreadableWantedSettingsAreAnError(t *testing.T) {
	service, _, _ := newDriftService(t, `{"system":`)

	_, err := service.CompareKeptReading(1)

	require.Error(t, err)
}

// Every difference the comparator finds is on a line that says so, and the number counts those lines.
func TestCompareKeptReading_NoDifferenceIsMissingFromTheLines(t *testing.T) {
	rules := []string{"0000-0123456-on"}
	desired := &DeviceConfiguration{
		System: &SystemConfiguration{Device: &TypedDeviceConfig{Name: StringPtr("hall")}},
		Cloud:  &CloudConfiguration{Enable: BoolPtr(true)},
		Relay: &RelayConfig{Relays: []SingleRelayConfig{
			{ID: 0, ScheduleRules: &rules, DefaultState: StringPtr("on")},
			{ID: 3, Name: StringPtr("gate"), AutoOff: IntPtr(5)},
		}},
	}
	for generation, stored := range map[string]struct{ reading, model string }{
		"first": {`{"_metadata":{"generation":1},"name":"porch","relays":[` +
			`{"default_state":"off","schedule_rules":["0000-0123456-on","0100-0123456-off"]}]}`, "SHSW-1"},
		"second": {keptGen2, "SNSW-001X16EU"},
	} {
		service, _, _ := newDriftService(t, desiredJSON(t, desired))
		answer := &KeptComparison{}

		result, err := service.compareReading(answer, desired, nil, json.RawMessage(stored.reading), stored.model)

		require.NoError(t, err, generation)
		require.NotEmpty(t, result.Differences, generation)
		differing := map[string]bool{}
		for _, line := range answer.Lines {
			if line.State == LineDiffers {
				differing[line.Path] = true
			}
		}
		assert.Equal(t, len(differing), answer.Differs, generation)
		for _, difference := range result.Differences {
			found := false
			for path := range differing {
				found = found || difference.Path == path || strings.HasPrefix(difference.Path, path+".")
			}
			assert.True(t, found, "%s: no line differs for %s", generation, difference.Path)
		}
		// A channel the device lacks is that one line, with none of its settings beside it.
		for _, line := range answer.Lines {
			assert.False(t, strings.HasPrefix(line.Path, "relay.relays.1.") && differing["relay.relays.1"],
				"%s: %s stands beside the line of its absent channel", generation, line.Path)
		}
	}
}
