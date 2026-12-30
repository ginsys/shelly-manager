package configuration

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A model can lack a part that another model has. A send leaves it out, names it and sends the rest
// (ginsys/shelly-manager#1190).

// newSwitch is a first generation switch: it has no LED keys.
func newSwitch() *fakeGen1Device {
	d := newFakeGen1Device()
	d.settings["wifi_sta"] = map[string]interface{}{"enabled": true, "ssid": "home", "ipv4_method": "dhcp"}
	d.settings["eco_mode_enabled"] = false
	return d
}

func ledAndEcoMode() *DeviceConfiguration {
	return &DeviceConfiguration{
		System: &SystemConfiguration{Device: &TypedDeviceConfig{EcoMode: BoolPtr(true)}},
		LED:    &LEDConfig{PowerIndication: BoolPtr(false), NetworkIndication: BoolPtr(true)},
	}
}

func onlyLED() *DeviceConfiguration {
	return &DeviceConfiguration{LED: ledAndEcoMode().LED}
}

func sendModel(t *testing.T, dev ShellyClient, model string, desired *DeviceConfiguration) (*ApplyVerifyResult, *ConfigurationService, *mockRepository, error) {
	t.Helper()
	svc, repo := newServiceWithDesiredName(t, "desk")
	setDesired(t, repo, desired)
	result, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, model)
	return result, svc, repo, err
}

func TestModelLacks_TheRestIsSentAndTheLEDIsNamed(t *testing.T) {
	for _, model := range []string{"SHSW-1", "SHSW-PM", "SHIX3-1"} {
		t.Run(model, func(t *testing.T) {
			dev := newSwitch()

			result, _, repo, err := sendModel(t, dev, model, ledAndEcoMode())

			require.NoError(t, err)
			assert.Equal(t, []string{"eco_mode_enabled"}, postedKeys(dev))
			assert.True(t, result.ConfigApplied, "differences: %+v", result.VerifyResult)
			assert.True(t, repo.devices[1].ConfigApplied)
			assert.Equal(t, []string{"LED Indicator"}, result.ApplyResult.NotSent.Model)
			assert.Empty(t, result.ApplyResult.NotSent.Settings)
			assert.Contains(t, repo.devices[1].DesiredConfig, "power_indication", "the stored settings stay")
		})
	}
}

func TestModelLacks_AModelWithTheLEDGetsBoth(t *testing.T) {
	dev := newSwitch()
	dev.settings["led_power_disable"] = false
	dev.settings["led_status_disable"] = true

	result, _, _, err := sendModel(t, dev, "SHPLG-S", ledAndEcoMode())

	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"eco_mode_enabled", "led_power_disable", "led_status_disable"}, postedKeys(dev))
	assert.True(t, result.ConfigApplied)
	assert.Empty(t, result.ApplyResult.NotSent.Model)
}

func TestModelLacks_ASingleSettingIsNamedUnderItsSection(t *testing.T) {
	dev := newSwitch()
	dev.settings["led_status_disable"] = true

	result, _, _, err := sendModel(t, dev, "SHDM-1", onlyLED())

	require.NoError(t, err)
	assert.Equal(t, []string{"led_status_disable"}, postedKeys(dev))
	assert.Equal(t, []string{"LED Indicator › Power Indication"}, result.ApplyResult.NotSent.Model)
}

func TestModelLacks_EverythingLeftOutWritesNothingAndCountsAsSent(t *testing.T) {
	dev := newSwitch()

	result, svc, repo, err := sendModel(t, dev, "SHSW-1", onlyLED())

	require.NoError(t, err)
	assert.Zero(t, dev.setCalls)
	assert.Zero(t, dev.reboots)
	assert.True(t, result.ConfigApplied)
	assert.True(t, repo.devices[1].ConfigApplied)
	assert.Equal(t, []string{"LED Indicator"}, result.ApplyResult.NotSent.Model)

	verified, err := svc.VerifyDesiredConfig(context.Background(), 1, dev, "SHSW-1")
	require.NoError(t, err)
	assert.True(t, verified.Match, "differences: %+v", verified.Differences)
}

func TestModelLacks_AWrongValueBesideItIsRefusedAndBothAreNamed(t *testing.T) {
	dev := newSwitch()
	desired := ledAndEcoMode()
	desired.Relay = &RelayConfig{Relays: []SingleRelayConfig{{ID: 0, DefaultState: StringPtr("restore_last")}}}

	_, _, _, err := sendModel(t, dev, "SHSW-1", desired)

	require.ErrorIs(t, err, ErrUnsupportedSettings)
	assert.Contains(t, err.Error(), "default_state")
	assert.Contains(t, err.Error(), "not on this model: LED Indicator")
	assert.Zero(t, dev.setCalls)
}

func TestModelLacks_AChannelTheDeviceDoesNotHaveStaysRefused(t *testing.T) {
	dev := newSwitch()
	desired := &DeviceConfiguration{Relay: &RelayConfig{Relays: []SingleRelayConfig{
		{ID: 1, DefaultState: StringPtr("off")},
	}}}

	_, _, _, err := sendModel(t, dev, "SHSW-1", desired)

	require.ErrorIs(t, err, ErrUnsupportedSettings)
	assert.Zero(t, dev.setCalls)
}

func TestModelLacks_TheStoredReadingSaysSoOnItsLineAndCountsNoDifference(t *testing.T) {
	// The helper's device is a Shelly 1.
	got := keptComparison(t, desiredJSON(t, ledAndEcoMode()),
		`{"_metadata":{"generation":1},"wifi_sta":{},"eco_mode_enabled":true}`)

	assert.Zero(t, got.Differs, "%+v", got.Lines)
	require.NotNil(t, got.NotSent)
	assert.Equal(t, []string{"LED Indicator"}, got.NotSent.Model)
	led := 0
	for _, line := range got.Lines {
		if !strings.HasPrefix(line.Path, "led.") {
			assert.NotEqual(t, WhyNotOnModel, line.Why, line.Path)
			continue
		}
		led++
		assert.Equal(t, WhyNotOnModel, line.Why, line.Path)
		assert.Equal(t, LineNotChecked, line.State, line.Path)
	}
	assert.Positive(t, led, "the value set here has its line: %+v", got.Lines)
}

func TestModelLacks_ADeviceWithOnlyThatSettingIsInSyncInTheList(t *testing.T) {
	service, _, db := newDriftService(t, desiredJSON(t, onlyLED()))
	storeReading(t, db, `{"_metadata":{"generation":1},"wifi_sta":{},"name":"desk"}`, "synced")

	checks, err := service.CheckKeptReadings([]ListedDevice{{
		ID: 1, Type: "SHSW-1", DesiredConfig: desiredJSON(t, onlyLED()), ConfigApplied: true,
		SettingsSentAt: &time.Time{},
	}})

	require.NoError(t, err)
	require.Contains(t, checks, uint(1))
	assert.Zero(t, checks[1].Differs)
	assert.Empty(t, checks[1].Reason)
}

func TestModelLacks_ATemplateCanBeTakenAndNamesWhatIsLeftOut(t *testing.T) {
	svc, repo := fitService(ServiceDevice{})
	template := fitTemplate(t, repo, "t", ScopeGlobal, "", desiredJSON(t, ledAndEcoMode()))

	fit, err := svc.FitTemplate(template, FitDevice{ID: 1, Model: "SHSW-1", Generation: 1})

	require.NoError(t, err)
	assert.Empty(t, fit.Blocked)
	assert.Empty(t, fit.AlreadyRefused)
	assert.Empty(t, fit.OlderFirmware)
	assert.Equal(t, []string{"LED Indicator"}, fit.NotOnModel)
}

func TestModelLacks_EveryDeviceFitsFirstGenerationAndSaysWhere(t *testing.T) {
	fit := every(desiredJSON(t, ledAndEcoMode()))

	require.NotNil(t, fit)
	for _, refused := range fit.Refused {
		assert.Empty(t, refused.Models, "%s is refused by a first generation model", refused.Path)
		assert.Equal(t, "every", refused.SecondGen)
	}
	// The switches lack the whole light, the Dimmers only its power light.
	require.Len(t, fit.LeftOut, 2)
	assert.Equal(t, "LED Indicator", fit.LeftOut[0].Name)
	assert.Equal(t, "LED Indicator › Power Indication", fit.LeftOut[1].Name)
	assert.Contains(t, fit.LeftOut[1].Models, "Shelly Dimmer 2")
	assert.Contains(t, fit.LeftOut[0].Models, "Shelly 1")
	assert.NotContains(t, fit.LeftOut[0].Models, "Shelly Plug S")
}

func TestModelLacks_ADeviceThatWaitsWithNothingToCompareSaysSoToo(t *testing.T) {
	desired := desiredJSON(t, ledAndEcoMode())
	for name, reading := range map[string]string{"no reading": "", "a reading that cannot be compared": `[1]`} {
		t.Run(name, func(t *testing.T) {
			service, _, db := newDriftService(t, desired)
			if reading != "" {
				storeReadingFor(t, db, 1, reading)
			}

			found, _ := keptDifferences(t, service, waitingDevice(1, desired))

			require.Len(t, found, 1)
			require.NotNil(t, found[0].NotSent)
			assert.Equal(t, []string{"LED Indicator"}, found[0].NotSent.Model)
		})
	}
}

// The mode of an RGBW2 is read from the device, after the check of the saved settings.
func TestModelLacks_ARefusalFromTheDevicesModeStillNamesWhatIsLeftOut(t *testing.T) {
	desired := rgbw2Lights(SingleLightConfig{DefaultState: StringPtr("off")}, SingleLightConfig{DefaultState: StringPtr("on")})
	desired.Relay = &RelayConfig{Relays: []SingleRelayConfig{{ID: 0, DefaultState: StringPtr("off")}}}
	dev := newRGBW2Device("color")

	_, _, _, err := sendModel(t, dev, "SHRGBW2", desired)

	require.ErrorIs(t, err, ErrUnsupportedSettings)
	assert.Contains(t, err.Error(), "not on this model: Relay Settings")
	dev.nothingWritten(t)
}

// assertLeftOut sends the saved settings of device 1 and wants them taken, with something left out.
func assertLeftOut(t *testing.T, svc *ConfigurationService, dev ShellyClient, model string) {
	t.Helper()
	result, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, model)
	require.NoError(t, err)
	assert.NotEmpty(t, result.ApplyResult.NotSent.Model)
}

// everySetting is a configuration that holds every field of every section, a list with one entry.
func everySetting() *DeviceConfiguration {
	config := &DeviceConfiguration{}
	fill(reflect.ValueOf(config).Elem())
	return config
}

func fill(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem())
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Field(i).CanSet() && v.Type().Field(i).Name != "ID" {
				fill(v.Field(i))
			}
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0))
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(1)
	case reflect.Float64:
		v.SetFloat(1)
	}
}

// writesAt says that the schema has a setting at the path that apply writes, or one below it.
func writesAt(schema map[string]interface{}, path string) bool {
	node := schema
	for _, part := range strings.Split(path, ".") {
		if strings.Trim(part, "0123456789") == "" {
			continue
		}
		node = childNodes(node)[part]
	}
	return anyModelWrites(node)
}

func TestModelLacks_EveryModelLosesExactlyWhatItsSchemaLacks(t *testing.T) {
	full := everySetting()
	before := heldSettings(full)
	schemas := map[string]map[string]interface{}{}
	for _, model := range SupportedDeviceTypeInfos() {
		schemas[model.DeviceType] = GetDeviceConfigurationSchemaFor(model.DeviceType, 1)
	}
	inScope := func(path string) bool {
		section, _, _ := strings.Cut(path, ".")
		return slices.Contains([]string{"relay", "power_metering", "led", "input", "roller", "light", "dimming"}, section) ||
			path == "system.device.mode"
	}
	someModel := func(path string) bool {
		for _, schema := range schemas {
			if writesAt(schema, path) {
				return true
			}
		}
		return false
	}
	for model, schema := range schemas {
		t.Run(model, func(t *testing.T) {
			kept, names := withoutModelLacks(full, model)
			after := heldSettings(kept)
			for _, path := range before {
				if strings.HasSuffix(path, ".id") {
					continue
				}
				lacked := inScope(path) && !writesAt(schema, path) && someModel(path)
				assert.Equal(t, !lacked, slices.Contains(after, path), "%s kept, lacked=%v", path, lacked)
			}
			assert.Equal(t, len(before) == len(after), len(names) == 0, "removed and named go together: %v", names)
		})
	}
	assert.Equal(t, everySetting(), full, "the caller's configuration is not changed")
}

func TestModelLacks_AnUnknownModelStaysAsItIs(t *testing.T) {
	for _, model := range []string{"", "SHXX-9", "SNSW-001X16EU"} {
		desired := ledAndEcoMode()

		kept, names := withoutModelLacks(desired, model)

		assert.Same(t, desired, kept, model)
		assert.Empty(t, names, model)
	}
}

func TestModelLacks_ASectionIsNamedOnce(t *testing.T) {
	_, names := withoutModelLacks(ledAndEcoMode(), "SHSW-1")

	raw, err := json.Marshal(names)
	require.NoError(t, err)
	assert.Equal(t, `["LED Indicator"]`, string(raw))
}
