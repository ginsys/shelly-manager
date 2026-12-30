package configuration

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func relayIDs(ids ...int) *DeviceConfiguration {
	list := []SingleRelayConfig{}
	for _, id := range ids {
		list = append(list, SingleRelayConfig{ID: id, AutoOff: IntPtr(5)})
	}
	return relaysOf(list...)
}

func inputIDs(ids ...int) *DeviceConfiguration {
	list := []SingleInputConfig{}
	for _, id := range ids {
		list = append(list, SingleInputConfig{ID: id, Mode: StringPtr("momentary")})
	}
	return &DeviceConfiguration{Input: &InputConfig{Inputs: list}}
}

func lightIDs(ids ...int) *DeviceConfiguration {
	list := []SingleLightConfig{}
	for _, id := range ids {
		list = append(list, SingleLightConfig{ID: id, AutoOff: IntPtr(5)})
	}
	return &DeviceConfiguration{Light: &LightConfig{Lights: list}}
}

// A list is taken by place where an id lies outside the model, so each id can match its place while
// the model has no such channel (ginsys/shelly-manager#1194).
func TestUnsupportedApplySettings_ChannelTheModelDoesNotHave(t *testing.T) {
	converter := NewGen1Converter(nil)
	for _, c := range []struct {
		models       []string
		taken, extra *DeviceConfiguration
		want         string
	}{
		{[]string{"SHSW-1", "SHSW-PM", "SHPLG-S", "SHPLG-1"}, relayIDs(0), relayIDs(0, 1), "relay.relays[1].id"},
		{[]string{"SHSW-25"}, relayIDs(0, 1), relayIDs(0, 1, 2), "relay.relays[2].id"},
		{[]string{"SHSW-1", "SHSW-PM"}, inputIDs(0), inputIDs(0, 1), "input.inputs[1].id"},
		{[]string{"SHSW-25"}, inputIDs(0, 1), inputIDs(0, 1, 2), "input.inputs[2].id"},
		{[]string{"SHIX3-1"}, inputIDs(0, 1, 2), inputIDs(0, 1, 2, 3), "input.inputs[3].id"},
		{[]string{"SHDM-1", "SHDM-2"}, lightIDs(0), lightIDs(0, 1), "light.lights[1]"},
		// These four refused the entry already; they stay as they were.
		{[]string{"SHBLB-1", "SHBDUO-1", "SHVIN-1"}, lightIDs(0), lightIDs(0, 1), "light.lights[1]"},
		{[]string{"SHRGBW2"}, lightIDs(0, 1, 2, 3), lightIDs(0, 1, 2, 3, 4), "light.lights[4]"},
	} {
		for _, model := range c.models {
			got, err := unsupportedApplySettings(converter, c.extra, model, false)
			require.NoError(t, err, model)
			assert.Equal(t, []string{c.want}, got, model)

			got, err = unsupportedApplySettings(converter, c.taken, model, false)
			require.NoError(t, err, model)
			assert.Empty(t, got, "%s takes as many entries as it has", model)
		}
	}
}

func TestUnsupportedApplySettings_UnknownModelSaysNothingOfItsChannels(t *testing.T) {
	got, err := unsupportedApplySettings(NewGen1Converter(nil), relayIDs(0, 1), "SHXX-9", false)

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestApplyDesiredConfig_Gen1RefusesAnExtraChannelBeforeWriting(t *testing.T) {
	dev := newTwoChannelDevice()

	_, err := applyGen1(t, relayIDs(0, 1), dev, "SHSW-1")

	require.ErrorIs(t, err, ErrUnsupportedSettings)
	assert.Contains(t, err.Error(), "relay.relays[1].id")
	assert.Empty(t, dev.writtenChannels())
}

func TestFitTemplateAndFitEveryDevice_NameAnExtraChannel(t *testing.T) {
	const two = `{"relay":{"relays":[{"id":0,"auto_off":5},{"id":1,"auto_off":5}]}}`
	svc, repo := fitService(ServiceDevice{})
	template := fitTemplate(t, repo, "two relays", ScopeGlobal, "", two)

	fit, err := svc.FitTemplate(template, FitDevice{ID: 1, Model: "SHSW-1", Generation: 1})
	require.NoError(t, err)
	assert.Equal(t, []string{"relay.relays[1].id"}, fitPaths(fit.Blocked))

	every := svc.FitEveryDevice(template)
	require.NotNil(t, every)
	models := map[string][]string{}
	for _, refused := range every.Refused {
		models[refused.Path] = refused.Models
	}
	assert.Contains(t, models["relay.relays.1.id"], "Shelly 1")
	assert.NotContains(t, models["relay.relays.1.id"], "Shelly 2.5")
}
