package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/redact"
)

func TestMaskDifference_VerifySecretPathIsMasked(t *testing.T) {
	d := configuration.MaskDifference(configuration.ConfigDifference{
		Path: "wifi.password", Expected: "made-up-new", Actual: "made-up-old",
	})

	assert.Equal(t, "wifi.password", d.Path)
	assert.Equal(t, redact.Placeholder, d.Expected)
	assert.Equal(t, redact.Placeholder, d.Actual)
}

func TestMaskDifference_WholeSectionIsMaskedKeyByKey(t *testing.T) {
	d := configuration.MaskDifference(configuration.ConfigDifference{
		Path:     "mqtt",
		Expected: map[string]interface{}{"server": "broker:1883", "pass": "made-up-new", "user": "iot"},
		Actual:   &configuration.MQTTConfiguration{Server: configuration.StringPtr("broker"), Password: configuration.StringPtr("made-up-old")},
	})

	raw, err := json.Marshal([]any{d.Expected, d.Actual})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "made-up-new")
	assert.NotContains(t, string(raw), "made-up-old")
	assert.Contains(t, string(raw), "broker:1883")
	assert.Contains(t, string(raw), redact.Placeholder)
}

func TestMaskDifference_AccessPointKeyInASectionIsMasked(t *testing.T) {
	d := configuration.MaskDifference(configuration.ConfigDifference{
		Path:     "wifi.ap",
		Expected: map[string]interface{}{"ssid": "net", "key": "made-up-ap"},
	})

	raw, err := json.Marshal(d.Expected)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "made-up-ap")
	assert.Contains(t, string(raw), "net")
}

// The device's own error text can echo the value it was sent; it must not reach the caller.
func TestApplyFailureMessages_HideDeviceErrorText(t *testing.T) {
	result := &configuration.ApplyVerifyResult{
		ApplyResult: &configuration.ApplyResult{
			Failures: []configuration.ApplyFailure{
				{Path: "mqtt", Value: "mqtt_pass,mqtt_server", Error: "invalid mqtt_pass: s3cret at http://10.0.0.5/settings"},
			},
		},
	}

	failures := applyFailureMessages(result)

	require.Len(t, failures, 1)
	assert.Equal(t, "MQTT Settings: the device did not confirm the write", failures[0])
	assert.NotContains(t, failures[0], "s3cret")
	assert.NotContains(t, failures[0], "10.0.0.5")
}

func TestApplyFailureMessages_EmptyIsNotNil(t *testing.T) {
	failures := applyFailureMessages(&configuration.ApplyVerifyResult{})

	assert.NotNil(t, failures, "the response always carries a failures list")
	assert.Empty(t, failures)
}

// The page shows the lines of a send's answer: a login typed in front of the broker address is in none
// of them (ginsys/shelly-manager#1112).
func TestApplyFailureMessages_HideTheLoginInFrontOfTheBrokerAddress(t *testing.T) {
	server := func(address string) *configuration.MQTTConfiguration {
		return &configuration.MQTTConfiguration{Server: configuration.StringPtr(address)}
	}
	failures := applyFailureMessages(&configuration.ApplyVerifyResult{
		VerifyResult: &configuration.VerifyResult{Differences: []configuration.ConfigDifference{
			{Path: "mqtt.server", Expected: "made-up-user:made-up-pass@new:1883", Actual: "made-up-user:made-up-pass@old:1883"},
			{Path: "mqtt", Expected: server("made-up-user:made-up-pass@new:1883")},
		}},
	})

	lines := strings.Join(failures, "\n")
	assert.NotContains(t, lines, "made-up")
	assert.Contains(t, lines, "new:1883")
	assert.Contains(t, lines, "old:1883")
}

// A read-back difference says no secret and no code form, and numbers as written.
func TestApplyFailureMessages_MaskReadBackDifferences(t *testing.T) {
	failures := applyFailureMessages(&configuration.ApplyVerifyResult{
		VerifyResult: &configuration.VerifyResult{Differences: []configuration.ConfigDifference{
			{Path: "mqtt", Expected: map[string]any{"pass": "made-up-mqtt", "port": 1000000}},
			{Path: "mqtt.port", Expected: 1000000, Actual: 2000000},
		}},
	})

	assert.Equal(t, []string{
		"MQTT Settings: the device does not report it.",
		"MQTT Settings › Port: wanted 1000000, the device has 2000000.",
	}, failures)
}
