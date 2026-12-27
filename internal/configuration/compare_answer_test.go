package configuration

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCompareAnswerBytes holds the answer of a comparison, which verify, the check after an apply and
// the drift check send, to the bytes it had before the comparator also recorded what it looked at.
func TestCompareAnswerBytes(t *testing.T) {
	expected := &DeviceConfiguration{
		System: &SystemConfiguration{Device: &TypedDeviceConfig{Name: StringPtr("porch")}},
		MQTT:   &MQTTConfiguration{Server: StringPtr("broker"), Password: StringPtr("not-compared")},
		Cloud:  &CloudConfiguration{Enable: BoolPtr(true)},
		Relay: &RelayConfig{Relays: []SingleRelayConfig{
			{ID: 0, Name: StringPtr("lamp"), ScheduleRules: &[]string{"0000-0-on"}},
			{ID: 1, Name: StringPtr("fan")},
		}},
	}
	actual := &DeviceConfiguration{
		System: &SystemConfiguration{Device: &TypedDeviceConfig{Name: StringPtr("hall"), EcoMode: BoolPtr(true)}},
		MQTT:   &MQTTConfiguration{Server: StringPtr("broker")},
		Relay: &RelayConfig{Relays: []SingleRelayConfig{
			{ID: 0, Name: StringPtr("lamp"), ScheduleRules: &[]string{"0000-0-on", "0100-0-off"}},
		}},
	}

	for name, comparator := range map[string]*ConfigComparator{
		"by position": NewConfigComparator(),
		"by id":       NewChannelIDConfigComparator(),
	} {
		got, err := json.Marshal(comparator.Compare(expected, actual))
		require.NoError(t, err, name)
		assert.Equal(t, compareAnswerWant, string(got), name)
	}
}

const compareAnswerWant = `{"match":false,"differences":[` +
	`{"path":"system.device.name","expected":"porch","actual":"hall","type":"modified","severity":"warning","category":"metadata","description":"Value mismatch at system.device.name","impact":"","suggestion":""},` +
	`{"path":"cloud","expected":{"enable":true},"actual":null,"type":"removed","severity":"critical","category":"network","description":"Value mismatch at cloud","impact":"","suggestion":""},` +
	`{"path":"relay.relays.0.schedule_rules.1","expected":null,"actual":"0100-0-off","type":"added","severity":"critical","category":"device","description":"Value mismatch at relay.relays.0.schedule_rules.1","impact":"","suggestion":""},` +
	`{"path":"relay.relays.1","expected":{"id":1,"name":"fan"},"actual":null,"type":"removed","severity":"critical","category":"device","description":"Value mismatch at relay.relays.1","impact":"","suggestion":""}]}`
