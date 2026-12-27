package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/shelly"
)

// twoChannelDevice is a relay device that keeps both channels in its "relays" array and records the
// channel of every write.
type twoChannelDevice struct {
	*fakeInputDevice
}

func newTwoChannelDevice() *twoChannelDevice {
	d := &twoChannelDevice{newFakeInputDevice(true)}
	d.settings["mode"] = "relay"
	d.settings["relays"] = []interface{}{
		map[string]interface{}{"name": "lamp", "auto_off": float64(30), "btn_type": "momentary", "btn_reverse": float64(0)},
		map[string]interface{}{"name": "fan", "auto_off": float64(90), "btn_type": "momentary", "btn_reverse": float64(0)},
	}
	return d
}

func (d *twoChannelDevice) SetRelaySettings(ctx context.Context, channel int, form map[string]interface{}) error {
	d.relayWrites = append(d.relayWrites, relayWrite{channel: channel, form: form})
	return d.fakeInputDevice.SetRelaySettings(ctx, channel, form)
}

func (d *twoChannelDevice) relay(channel int) map[string]interface{} {
	return d.settings["relays"].([]interface{})[channel].(map[string]interface{})
}

func (d *twoChannelDevice) writtenChannels() []int {
	var channels []int
	for _, w := range d.relayWrites {
		channels = append(channels, w.channel)
	}
	return channels
}

func relaysOf(relays ...SingleRelayConfig) *DeviceConfiguration {
	return &DeviceConfiguration{Relay: &RelayConfig{Relays: relays}}
}

func applyGen1(t *testing.T, desired *DeviceConfiguration, dev ShellyClient, model string) (*ApplyVerifyResult, error) {
	t.Helper()
	svc, repo := newServiceWithDesiredName(t, "lone")
	setDesired(t, repo, desired)
	return svc.ApplyDesiredConfig(context.Background(), 1, dev, model)
}

func TestApplyDesiredConfig_Gen1WritesALoneLaterRelay(t *testing.T) {
	dev := newTwoChannelDevice()

	result, err := applyGen1(t, relaysOf(SingleRelayConfig{ID: 1, AutoOff: IntPtr(60)}), dev, "SHSW-25")

	require.NoError(t, err)
	assert.Equal(t, []int{1}, dev.writtenChannels(), "channel 0 gets no write")
	assert.EqualValues(t, 60, dev.relay(1)["auto_off"])
	assert.EqualValues(t, 30, dev.relay(0)["auto_off"])
	require.NotNil(t, result.VerifyResult)
	assert.True(t, result.ConfigApplied, "differences: %+v", result.VerifyResult.Differences)
}

func TestApplyDesiredConfig_Gen1WritesALoneLaterInput(t *testing.T) {
	dev := newTwoChannelDevice()
	desired := &DeviceConfiguration{Input: &InputConfig{Inputs: []SingleInputConfig{{ID: 1, Mode: StringPtr("follow")}}}}

	result, err := applyGen1(t, desired, dev, "SHSW-25")

	require.NoError(t, err)
	assert.Equal(t, []int{1}, dev.writtenChannels(), "channel 0 gets no write")
	assert.Equal(t, "toggle", dev.relay(1)["btn_type"])
	assert.Equal(t, "momentary", dev.relay(0)["btn_type"])
	require.NotNil(t, result.VerifyResult)
	assert.True(t, result.ConfigApplied, "differences: %+v", result.VerifyResult.Differences)
}

func TestApplyDesiredConfig_Gen1WritesALoneThirdInputOfAnI3(t *testing.T) {
	dev := newFakeInputDevice(false)
	third := map[string]interface{}{"name": "", "btn_type": "momentary", "btn_reverse": float64(0)}
	dev.settings["inputs"] = append(dev.settings["inputs"].([]interface{}), third)
	desired := &DeviceConfiguration{Input: &InputConfig{Inputs: []SingleInputConfig{{ID: 2, Mode: StringPtr("follow")}}}}

	result, err := applyGen1(t, desired, dev, "SHIX3-1")

	require.NoError(t, err)
	assert.Equal(t, "toggle", third["btn_type"])
	assert.Equal(t, "momentary", dev.settings["inputs"].([]interface{})[0].(map[string]interface{})["btn_type"])
	require.NotNil(t, result.VerifyResult)
	assert.True(t, result.ConfigApplied, "differences: %+v", result.VerifyResult.Differences)
}

func TestApplyDesiredConfig_Gen1WritesALoneLaterLight(t *testing.T) {
	dev := newRGBW2Device("white")
	desired := &DeviceConfiguration{Light: &LightConfig{Lights: []SingleLightConfig{{ID: 1, AutoOff: IntPtr(30)}}}}

	result, err := applyGen1(t, desired, dev, "SHRGBW2")

	require.NoError(t, err)
	assert.Equal(t, []string{"white/1"}, dev.events, "channel 0 gets no write")
	require.NotNil(t, result.VerifyResult)
	assert.True(t, result.ConfigApplied, "differences: %+v", result.VerifyResult.Differences)
}

func TestApplyDesiredConfig_Gen1WritesInputsByIDWhateverTheirOrder(t *testing.T) {
	dev := newFakeInputDevice(false)
	second := map[string]interface{}{"name": "", "btn_type": "momentary", "btn_reverse": float64(0)}
	third := map[string]interface{}{"name": "", "btn_type": "momentary", "btn_reverse": float64(0)}
	first := dev.settings["inputs"].([]interface{})[0].(map[string]interface{})
	dev.settings["inputs"] = []interface{}{first, second, third}
	desired := &DeviceConfiguration{Input: &InputConfig{Inputs: []SingleInputConfig{
		{ID: 2, Mode: StringPtr("follow")}, {ID: 1, Inverted: BoolPtr(true)},
	}}}

	result, err := applyGen1(t, desired, dev, "SHIX3-1")

	require.NoError(t, err)
	assert.Equal(t, "toggle", third["btn_type"])
	assert.EqualValues(t, 1, second["btn_reverse"])
	assert.Equal(t, "momentary", second["btn_type"])
	assert.Equal(t, "momentary", first["btn_type"])
	require.NotNil(t, result.VerifyResult)
	assert.True(t, result.ConfigApplied, "differences: %+v", result.VerifyResult.Differences)
}

// A refusal read from the converted list names the channel that is set, not the empty places below it.
func TestApplyDesiredConfig_Gen1ModeRefusalsNameOnlyTheSetChannel(t *testing.T) {
	roller := newTwoChannelDevice()
	roller.settings["mode"] = "roller"
	input := &DeviceConfiguration{Input: &InputConfig{Inputs: []SingleInputConfig{{ID: 1, Mode: StringPtr("follow")}}}}

	_, err := applyGen1(t, input, roller, "SHSW-25")

	require.ErrorIs(t, err, ErrUnsupportedSettings)
	assert.Contains(t, err.Error(), "input.inputs[1]")
	assert.NotContains(t, err.Error(), "input.inputs[0]")
	assert.Empty(t, roller.writtenChannels())

	color := newRGBW2Device("color")
	light := &DeviceConfiguration{Light: &LightConfig{Lights: []SingleLightConfig{{ID: 2, AutoOff: IntPtr(30)}}}}

	_, err = applyGen1(t, light, color, "SHRGBW2")

	require.ErrorIs(t, err, ErrUnsupportedSettings)
	assert.Contains(t, err.Error(), "light.lights[2]")
	assert.NotContains(t, err.Error(), "light.lights[1]")
	assert.Empty(t, color.events)
}

// An entry with only an id is still declared, so the mode refusals hold for it: only the places no
// entry names are passed over.
func TestApplyDesiredConfig_Gen1ModeRefusalsHoldForAnEntryWithOnlyAnID(t *testing.T) {
	roller := newTwoChannelDevice()
	roller.settings["mode"] = "roller"
	input := &DeviceConfiguration{Input: &InputConfig{Inputs: []SingleInputConfig{{ID: 0}}}}

	_, err := applyGen1(t, input, roller, "SHSW-25")

	require.ErrorIs(t, err, ErrUnsupportedSettings)
	assert.Contains(t, err.Error(), "input.inputs[0]")

	color := newRGBW2Device("color")
	light := &DeviceConfiguration{Light: &LightConfig{Lights: []SingleLightConfig{{ID: 0, AutoOff: IntPtr(30)}, {ID: 1}}}}

	_, err = applyGen1(t, light, color, "SHRGBW2")

	require.ErrorIs(t, err, ErrUnsupportedSettings)
	assert.Contains(t, err.Error(), "light.lights[1]")
	assert.Empty(t, color.events)
}

// The model-wide limit goes to every channel of a 2.5, the ones no entry names included.
func TestApplyDesiredConfig_Gen1LoneLaterRelayWithTheModelWideLimitVerifies(t *testing.T) {
	dev := newTwoChannelDevice()
	desired := relaysOf(SingleRelayConfig{ID: 1, AutoOff: IntPtr(60)})
	desired.PowerMetering = &PowerMeteringConfig{MaxPower: IntPtr(2000)}

	result, err := applyGen1(t, desired, dev, "SHSW-25")

	require.NoError(t, err)
	assert.EqualValues(t, 2000, dev.relay(0)["max_power"])
	assert.EqualValues(t, 2000, dev.relay(1)["max_power"])
	assert.EqualValues(t, 30, dev.relay(0)["auto_off"])
	require.NotNil(t, result.VerifyResult)
	assert.True(t, result.ConfigApplied, "differences: %+v", result.VerifyResult.Differences)
}

// A list that cannot be told apart, and a channel the model does not have, stay refused.
func TestUnsupportedApplySettings_Gen1ChannelsThatStayRefused(t *testing.T) {
	converter := NewGen1Converter(nil)
	lights := func(ids ...int) *DeviceConfiguration {
		list := []SingleLightConfig{}
		for _, id := range ids {
			list = append(list, SingleLightConfig{ID: id, AutoOff: IntPtr(5)})
		}
		return &DeviceConfiguration{Light: &LightConfig{Lights: list}}
	}
	relays := func(ids ...int) *DeviceConfiguration {
		list := []SingleRelayConfig{}
		for _, id := range ids {
			list = append(list, SingleRelayConfig{ID: id, AutoOff: IntPtr(5)})
		}
		return relaysOf(list...)
	}

	for name, c := range map[string]struct {
		desired *DeviceConfiguration
		model   string
		want    []string
	}{
		"repeated id":             {relays(1, 1), "SHSW-25", []string{"relay.relays[0].id"}},
		"negative id":             {relays(-1), "SHSW-25", []string{"relay.relays[0].id"}},
		"id left out in a second": {relays(0, 0), "SHSW-25", []string{"relay.relays[1].id"}},
		// A left-out id cannot be told from a stated 0, so a 0 that is not first is not taken as named.
		"left out after a later id": {relays(1, 0), "SHSW-25", []string{"relay.relays[0].id", "relay.relays[1].id"}},
		"very high id":              {relays(4000), "SHSW-25", []string{"relay.relays[0].id"}},
		"relay a 1 does not have":   {relays(1), "SHSW-1", []string{"relay.relays[0].id"}},
		"relay of an unknown model": {relays(1), "SHXX-9", []string{"relay.relays[0].id"}},
		"light a dimmer has not":    {lights(1), "SHDM-2", []string{"light.lights[0].id"}},
		"light an RGBW2 has not":    {lights(4), "SHRGBW2", []string{"light.lights[0].id"}},
		"bulb has one channel":      {lights(1), "SHBLB-1", []string{"light.lights[0].id"}},
		"input a 2.5 does not have": {
			&DeviceConfiguration{Input: &InputConfig{Inputs: []SingleInputConfig{{ID: 2, Mode: StringPtr("follow")}}}},
			"SHSW-25", []string{"input.inputs[0].id"},
		},
	} {
		got, err := unsupportedApplySettings(converter, c.desired, c.model, false)
		require.NoError(t, err, name)
		assert.Equal(t, c.want, got, name)
	}
}

// keptRelays is a 2.5 whose two channels differ.
const keptRelays = `{"_metadata":{"generation":1},"mode":"relay","relays":[` +
	`{"name":"lamp","auto_off":30},{"name":"fan","auto_off":90}]}`

// driftService25 is newDriftService with device 1 a Shelly 2.5 whose overrides are the given text,
// and the desired configuration computed from them.
func driftService25(t *testing.T, overrides string) (*Service, *gorm.DB) {
	t.Helper()
	service, repo, db := newDriftService(t, "")
	require.NoError(t, db.Model(&Device{}).Where("id = ?", 1).Update("type", "SHSW-25").Error)
	repo.devices[1].Overrides = overrides
	require.NoError(t, service.ConfigurationSvc.RecomputeDesiredConfig(1))
	return service, db
}

func TestCompareKeptReading_AGen1LoneLaterChannelIsHeldAgainstItself(t *testing.T) {
	for name, c := range map[string]struct {
		set   int
		state string
	}{
		"as channel 1 holds it": {90, LineSame},
		"as channel 0 holds it": {30, LineDiffers},
	} {
		service, db := driftService25(t, fmt.Sprintf(`{"relay":{"relays":[{"id":1,"auto_off":%d}]}}`, c.set))
		storeReading(t, db, keptRelays, "synced")

		answer, err := service.CompareKeptReading(1)

		require.NoError(t, err, name)
		line := lineAt(t, answer, "relay.relays.0.auto_off")
		assert.Equal(t, c.state, line.State, name)
		assert.EqualValues(t, c.set, deref(line.Set), name)
		assert.EqualValues(t, 90, deref(line.Device), name)
		assert.Equal(t, "device-override", line.Source, name)
		require.NotNil(t, line.Item, name)
		assert.Equal(t, 1, *line.Item, name)

		other := lineAt(t, answer, "relay.relays.1.auto_off")
		assert.Equal(t, LineNotSet, other.State, name)
		assert.EqualValues(t, 30, deref(other.Device), name)
		require.NotNil(t, other.Item, name)
		assert.Equal(t, 0, *other.Item, name)
	}
}

func TestDetectDrift_AGen1LoneLaterChannelIsHeldAgainstItself(t *testing.T) {
	for name, c := range map[string]struct {
		set     int
		drifted bool
	}{
		"as channel 1 holds it": {90, false},
		"as channel 0 holds it": {30, true},
	} {
		service, _ := driftService25(t, fmt.Sprintf(`{"relay":{"relays":[{"id":1,"auto_off":%d}]}}`, c.set))
		client := new(mockShellyClient)
		client.On("GetInfo", mock.Anything).Return(&shelly.DeviceInfo{ID: "dev", MAC: driftTestMAC, Generation: 1, Model: "SHSW-25"}, nil).Maybe()
		client.On("GetConfig", mock.Anything).Return(&shelly.DeviceConfig{Raw: json.RawMessage(keptRelays)}, nil).Maybe()
		client.On("GetGeneration").Return(1).Maybe()
		client.On("GetIP").Return("192.0.2.1").Maybe()

		drift, err := service.DetectDrift(1, client)

		require.NoError(t, err, name)
		if !c.drifted {
			assert.Nil(t, drift, name)
			continue
		}
		require.NotNil(t, drift, name)
		require.Len(t, drift.Differences, 1, name)
		assert.Equal(t, "relay.relays.0.auto_off", drift.Differences[0].Path, name)
		// The mask of saved passwords rebuilds the answer, so a number comes back as a json.Number.
		assert.Equal(t, "90", fmt.Sprint(deref(drift.Differences[0].Actual)), name)
	}
}

// Overrides that leave the ids out are numbered by the merge, so the table holds each entry against
// its own channel.
func TestCompareKeptReading_Gen1OverridesWithoutIDsGoByPlace(t *testing.T) {
	service, db := driftService25(t, `{"relay":{"relays":[{"auto_off":30},{"auto_off":90}]}}`)
	storeReading(t, db, keptRelays, "synced")

	got, err := service.CompareKeptReading(1)

	require.NoError(t, err)
	for place, value := range []int{30, 90} {
		line := lineAt(t, got, []string{"relay.relays.0.auto_off", "relay.relays.1.auto_off"}[place])
		assert.Equal(t, LineSame, line.State)
		assert.EqualValues(t, value, deref(line.Device))
		require.NotNil(t, line.Item)
		assert.Equal(t, place, *line.Item)
	}
}
