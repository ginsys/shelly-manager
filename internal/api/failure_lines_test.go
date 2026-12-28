package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
)

func differing(diffs ...configuration.ConfigDifference) *configuration.ApplyVerifyResult {
	return &configuration.ApplyVerifyResult{VerifyResult: &configuration.VerifyResult{Differences: diffs}}
}

func TestFailureLines_SayWhatIsWantedAndWhatTheDeviceHas(t *testing.T) {
	lines := applyFailureMessages(differing(
		configuration.ConfigDifference{Path: "system.device.eco_mode", Expected: false, Actual: true},
		configuration.ConfigDifference{Path: "system.device.name", Expected: "kitchen"},
		configuration.ConfigDifference{Path: "mqtt.pass", Expected: "made-up-new", Actual: "made-up-old"},
	))

	assert.Equal(t, []string{
		"System Settings › Device Settings › Eco Mode: wanted off, the device has on.",
		"System Settings › Device Settings › Device Name: wanted kitchen, the device does not report it.",
		"MQTT Settings › Password: the device holds a different value.",
	}, lines)
}

func TestFailureLines_AMissingSectionIsOneLinePerSetting(t *testing.T) {
	lines := applyFailureMessages(differing(configuration.ConfigDifference{
		Path: "coiot",
		Expected: configuration.CoIoTConfiguration{
			Enable: configuration.BoolPtr(true), UpdatePeriod: configuration.IntPtr(15),
		},
	}))

	assert.Equal(t, []string{
		"CoIoT Settings › Enable CoIoT: wanted on, the device does not report it.",
		"CoIoT Settings › Update Period: wanted 15, the device does not report it.",
	}, lines)
}

func TestFailureLines_AChannelIsNamedByItsNumber(t *testing.T) {
	result := differing(configuration.ConfigDifference{Path: "relay.relays.0.name", Expected: "lamp", Actual: ""})
	result.VerifyResult.Desired = &configuration.DeviceConfiguration{Relay: &configuration.RelayConfig{
		Relays: []configuration.SingleRelayConfig{{ID: 1}},
	}}

	assert.Equal(t, []string{"Relay 1 › Name: wanted lamp, the device has nothing."}, applyFailureMessages(result))
}

func TestFailureLines_NeverShowCodeWords(t *testing.T) {
	result := differing(
		configuration.ConfigDifference{Path: "system.sntp", Expected: configuration.SNTPConfig{Server: "time.example.net"}},
		configuration.ConfigDifference{Path: "mqtt", Expected: map[string]any{"pass": "made-up"}},
		configuration.ConfigDifference{Path: "actions.0.urls", Expected: []string{"a"}, Actual: []string{}},
	)
	result.ApplyResult = &configuration.ApplyResult{Failures: []configuration.ApplyFailure{
		{Path: "eco_mode_enabled", Value: "true", Error: "made-up device text"},
		{Path: "sntp", Value: "time.example.net", Error: "made-up device text"},
	}}

	lines := applyFailureMessages(result)
	raw, err := json.Marshal(lines)
	require.NoError(t, err)

	for _, word := range []string{"<nil>", "map[", "verify", "made-up", "{"} {
		assert.NotContains(t, string(raw), word)
	}
	assert.Contains(t, lines, "System Settings › Device Settings › Eco Mode: the device did not confirm the write")
	assert.Contains(t, lines, "System Settings › Time Server: the device did not confirm the write")
	assert.True(t, strings.Contains(string(raw), "time.example.net"), "the wanted value is said")
}

func TestApplyAnswer_NamesWhatWasNotSent(t *testing.T) {
	answer := configApplyResponse(&configuration.ApplyVerifyResult{
		ConfigApplied: true,
		ApplyResult: &configuration.ApplyResult{Success: true, NotSent: configuration.NotSent{
			Settings: []string{"Eco mode"}, Firmware: "1.5.6",
		}},
	})

	raw, err := json.Marshal(answer)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"not_sent":{"settings":["Eco mode"],"firmware":"1.5.6"}`)

	nothing, err := json.Marshal(configApplyResponse(&configuration.ApplyVerifyResult{ApplyResult: &configuration.ApplyResult{}}))
	require.NoError(t, err)
	assert.NotContains(t, string(nothing), "not_sent")
}

func TestBulkEntry_NamesWhatWasNotSentAlsoWhenApplied(t *testing.T) {
	notSent := configuration.NotSent{Settings: []string{"Eco mode"}}

	applied := bulkApplyOutcome(bulkApplyEntry{}, &configuration.ApplyVerifyResult{
		ConfigApplied: true, ApplyResult: &configuration.ApplyResult{Success: true, NotSent: notSent},
	}, nil)
	different := bulkApplyOutcome(bulkApplyEntry{}, &configuration.ApplyVerifyResult{
		ApplyResult: &configuration.ApplyResult{Success: true, NotSent: notSent},
		VerifyResult: &configuration.VerifyResult{Differences: []configuration.ConfigDifference{
			{Path: "mqtt.server", Expected: "made-up-wanted", Actual: "made-up-held"},
		}},
	}, nil)

	assert.Equal(t, &notSent, applied.NotSent)
	assert.Equal(t, &notSent, different.NotSent)
	assert.Equal(t, []string{"MQTT Settings › Server: the device holds a different value"}, different.Failures)
}
