package api

import (
	"encoding/json"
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
	assert.Equal(t, "mqtt: the device refused the write", failures[0])
	assert.NotContains(t, failures[0], "s3cret")
	assert.NotContains(t, failures[0], "10.0.0.5")
}

func TestApplyFailureMessages_EmptyIsNotNil(t *testing.T) {
	failures := applyFailureMessages(&configuration.ApplyVerifyResult{})

	assert.NotNil(t, failures, "the response always carries a failures list")
	assert.Empty(t, failures)
}

// A read-back difference is printed with both values: secrets masked, numbers as written.
func TestApplyFailureMessages_MaskReadBackDifferences(t *testing.T) {
	failures := applyFailureMessages(&configuration.ApplyVerifyResult{
		VerifyResult: &configuration.VerifyResult{Differences: []configuration.ConfigDifference{{
			Path: "mqtt", Expected: map[string]any{"pass": "made-up-mqtt", "port": 1000000},
		}}},
	})

	require.Len(t, failures, 1)
	assert.Equal(t, "verify mqtt: expected map[pass:"+redact.Placeholder+" port:1000000], device has <nil>", failures[0])
}
