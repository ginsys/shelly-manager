package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/shelly"
)

// A drift answer and a drift report never hold a saved secret (ginsys/shelly-manager#1083). Every
// value here is made up.

// settingsClient is a Gen1 device whose GET /settings answers raw.
func settingsClient(raw string) *mockShellyClient {
	c := new(mockShellyClient)
	c.On("GetInfo", mock.Anything).Return(&shelly.DeviceInfo{ID: "dev", MAC: driftTestMAC, Generation: 1, Model: "SHSW-1"}, nil).Maybe()
	c.On("GetConfig", mock.Anything).Return(&shelly.DeviceConfig{Raw: json.RawMessage(raw)}, nil).Maybe()
	c.On("GetGeneration").Return(1).Maybe()
	c.On("GetIP").Return("192.168.1.100").Maybe()
	return c
}

func configText(t *testing.T, config *DeviceConfiguration) string {
	t.Helper()
	raw, err := json.Marshal(config)
	require.NoError(t, err)
	return string(raw)
}

// A section the device does not report is one difference that holds the whole section. The MQTT
// password is the secret such a section reaches a drift answer with.
func TestDetectDrift_MasksThePasswordOfASectionTheDeviceDoesNotReport(t *testing.T) {
	service, _, _ := newDriftService(t, configText(t, &DeviceConfiguration{MQTT: &MQTTConfiguration{
		Server: StringPtr("broker.example"), Password: StringPtr("made-up-mqtt")}}))
	client := settingsClient(`{}`)

	// What apply and its read-back use holds the real value.
	compared, err := service.ConfigurationSvc.VerifyDesiredConfig(context.Background(), 1, client, "SHSW-1")
	require.NoError(t, err)
	held, err := json.Marshal(compared.Differences)
	require.NoError(t, err)
	require.Contains(t, string(held), "made-up-mqtt")

	drift, err := service.DetectDrift(1, client)
	require.NoError(t, err)
	require.NotNil(t, drift)
	require.Len(t, drift.Differences, len(compared.Differences))
	// The whole-fleet check, whose answer a scheduled run stores as its results.
	bulk, err := service.BulkDetectDrift(context.Background(), []uint{1},
		func(uint) (shelly.Client, error) { return client, nil }, false)
	require.NoError(t, err)

	for name, answer := range map[string]any{"drift": drift, "bulk": bulk} {
		raw, err := json.Marshal(answer)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "made-up-mqtt", name)
		assert.Contains(t, string(raw), "broker.example", name)
		assert.Contains(t, string(raw), "********", name)
	}
}

// The login and Wi-Fi passwords and keys are taken out before the comparison (comparableSettings).
func TestDetectDrift_HoldsNoWriteOnlyPassword(t *testing.T) {
	service, _, _ := newDriftService(t, configText(t, &DeviceConfiguration{
		WiFi: &WiFiConfiguration{SSID: StringPtr("shed"), Password: StringPtr("made-up-wifi"),
			AccessPoint: &AccessPointConfig{Password: StringPtr("made-up-ap"), Key: StringPtr("made-up-key")}},
		Auth: &AuthConfiguration{Username: StringPtr("keeper"), Password: StringPtr("made-up-login")},
	}))

	drift, err := service.DetectDrift(1, settingsClient(`{}`))

	require.NoError(t, err)
	require.NotNil(t, drift)
	raw, err := json.Marshal(drift)
	require.NoError(t, err)
	for _, secret := range []string{"made-up-wifi", "made-up-ap", "made-up-key", "made-up-login"} {
		assert.NotContains(t, string(raw), secret)
	}
	assert.Contains(t, string(raw), "shed")
	assert.Contains(t, string(raw), "keeper")
}

func TestDetectDrift_KeepsBothValuesOfASettingThatIsNoSecret(t *testing.T) {
	service, _, _ := newDriftService(t, desiredNamed(t, "tv-office"))

	drift, err := service.DetectDrift(1, settingsClient(`{"name":"tv-kitchen"}`))

	require.NoError(t, err)
	require.NotNil(t, drift)
	raw, err := json.Marshal(drift.Differences)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"expected":"tv-office"`)
	assert.Contains(t, string(raw), `"actual":"tv-kitchen"`)
}

// A report that an earlier version stored holds values: they are masked when it is read, and the
// stored row stays as it is.
func TestGetDriftReports_MasksAReportStoredWithValues(t *testing.T) {
	difference := `{"path":"wifi.password","expected":"made-up-stored","actual":"made-up-older","type":"modified"}`
	section := `{"path":"mqtt","expected":{"server":"broker.example","pass":"made-up-section"},"actual":null,"type":"removed"}`
	rows := map[string]string{
		"as written": `[{"device_id":1,"differences":[` + difference + `,` + section + `]}]`,
		// A read that fails on one field has filled the others.
		"with a field of the wrong type": `[{"device_id":"one","differences":[` + difference + `,` + section + `]}]`,
	}
	for name, stored := range rows {
		t.Run(name, func(t *testing.T) {
			service, db := setupTestService(t)
			report := &DriftReport{ReportType: "device", DevicesJSON: json.RawMessage(stored)}
			require.NoError(t, db.Create(report).Error)

			reports, err := service.GetDriftReports("", nil, 0)

			require.NoError(t, err)
			require.Len(t, reports, 1)
			raw, err := json.Marshal(reports)
			require.NoError(t, err)
			for _, secret := range []string{"made-up-stored", "made-up-older", "made-up-section"} {
				assert.NotContains(t, string(raw), secret)
			}
			assert.Contains(t, string(raw), "broker.example")
			assert.Contains(t, string(raw), "********")

			var kept string
			require.NoError(t, db.Raw("SELECT devices FROM drift_reports WHERE id = ?", report.ID).Scan(&kept).Error)
			assert.Equal(t, stored, kept)
		})
	}
}

// A number is written in the answer as it was, never as 1e+06: apply prints a difference with %v.
func TestMaskDifference_KeepsANumberAsWritten(t *testing.T) {
	masked := MaskDifference(ConfigDifference{
		Path:     "mqtt",
		Expected: &MQTTConfiguration{KeepAlive: IntPtr(1000000), Password: StringPtr("made-up-mqtt")},
		Actual:   map[string]any{"keep_alive": float64(2000000)},
	})

	text := fmt.Sprintf("%v %v", masked.Expected, masked.Actual)
	assert.Contains(t, text, "1000000")
	assert.Contains(t, text, "2000000")
	assert.NotContains(t, text, "made-up-mqtt")
}

func TestMaskDifference(t *testing.T) {
	cases := []struct {
		name        string
		path        string
		value, want any
	}{
		{"a secret leaf", "wifi.ap.key", "made-up", "********"},
		{"a secret key on the way", "api_key.value", "made-up", "********"},
		{"an action address the comparison replaced", "actions.0.secret_urls", "[redacted]", "********"},
		{"an empty secret", "mqtt.pass", "", ""},
		{"nothing", "mqtt.pass", nil, nil},
		{"a plain leaf", "system.device.name", "tv-office", "tv-office"},
		{"a whole configuration", "", map[string]any{"auth": map[string]any{"pass": "made-up"}},
			map[string]any{"auth": map[string]any{"pass": "********"}}},
		{"a value that cannot be written", "system", func() {}, "********"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			masked := MaskDifference(ConfigDifference{Path: tc.path, Expected: tc.value, Actual: tc.value,
				Type: "modified", Severity: "critical"})

			assert.Equal(t, tc.want, masked.Expected)
			assert.Equal(t, tc.want, masked.Actual)
			assert.Equal(t, ConfigDifference{Path: tc.path, Expected: tc.want, Actual: tc.want,
				Type: "modified", Severity: "critical"}, masked)
		})
	}
}

// No reading reports a secret only the device holds today (the comparison skips the passwords and
// an action address is replaced before it is stored), so the rule is shown on the difference itself.
func TestMaskDifference_AValueOnlyTheDeviceHolds(t *testing.T) {
	masked := MaskDifference(ConfigDifference{Path: "mqtt.pass", Expected: "", Actual: "made-up"})

	assert.Equal(t, "", masked.Expected)
	assert.Equal(t, "********", masked.Actual)
}
