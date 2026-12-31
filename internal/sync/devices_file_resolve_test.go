package sync

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// resolveDevice fills the passwords of a device of a file from the saved device, if there is one.
func resolveDevice(t *testing.T, in, saved string) (result string, different, lost, need []string) {
	t.Helper()
	var incoming FileDevice
	require.NoError(t, unmarshalNumbers([]byte(in), &incoming))
	var view, masked *FileDevice
	if saved != "" {
		view = &FileDevice{}
		require.NoError(t, unmarshalNumbers([]byte(saved), view))
		var err error
		masked, err = maskedCopy(view, func(d *FileDevice) {
			(&DevicesFile{Devices: []FileDevice{*d}}).removePasswords()
		})
		require.NoError(t, err)
	}
	resolved, different, lost, need, err := resolveRecord(&incoming, view, masked)
	require.NoError(t, err)
	raw, err := json.Marshal(resolved)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), RedactedValue)
	return string(raw), different, lost, need
}

const savedDeviceForMarkers = `{"mac":"AABBCC000001","login":{"enabled":true,"user":"admin","password":"login-pw"},
"settings":{"mqtt":{"server":"u:server-pw@192.0.2.5:1883"},"wifi":{"pass":"wifi-pw"}}}`

// The marker keeps what is saved. Where nothing is saved, the place is left out and named.
func TestResolveDevicesFile_Marker(t *testing.T) {
	file := `{"mac":"AABBCC000001","login":{"enabled":true,"user":"admin","password":"[REDACTED]"},
"settings":{"mqtt":{"server":"[REDACTED]@192.0.2.5:1883"},"wifi":{"pass":"[REDACTED]"}}}`

	got, different, lost, need := resolveDevice(t, file, savedDeviceForMarkers)

	assert.JSONEq(t, savedDeviceForMarkers, got)
	assert.Empty(t, different)
	assert.Empty(t, lost)
	assert.Empty(t, need)

	got, _, _, need = resolveDevice(t, file, "")

	assert.JSONEq(t, `{"mac":"AABBCC000001","login":{"enabled":true,"user":"admin"},"settings":{"mqtt":{},"wifi":{}}}`, got)
	assert.Equal(t, []string{"login.password", "settings.mqtt.server", "settings.wifi.pass"}, need)
}

// A login in front of an address comes back only where the rest of the address is the same.
func TestResolveDevicesFile_LoginInAnotherAddress(t *testing.T) {
	got, different, lost, need := resolveDevice(t,
		`{"mac":"AABBCC000001","login":{"enabled":true,"user":"admin","password":"[REDACTED]"},
"settings":{"mqtt":{"server":"[REDACTED]@192.0.2.99:1883"},"wifi":{"pass":"[REDACTED]"}}}`, savedDeviceForMarkers)

	assert.NotContains(t, got, "server-pw")
	assert.Equal(t, []string{"settings"}, different)
	assert.Equal(t, []string{"settings.mqtt.server"}, lost)
	assert.Equal(t, []string{"settings.mqtt.server: the server changed, so type its password"}, need)
}

// Action addresses have nothing to be told apart by but their place, so the saved ones come back only
// where the file has as many actions and the action at that place is the same.
func TestResolveDevicesFile_ActionAddresses(t *testing.T) {
	saved := `{"settings":{"actions":[{"event":"on","secret_urls":["http://192.0.2.5/first"]},
{"event":"on","secret_urls":["http://192.0.2.5/second"]},{"event":"off","secret_urls":["http://192.0.2.5/third"]}]}}`

	got, _, _, need := resolveDevice(t, `{"settings":{"actions":[{"event":"on","secret_urls":["[REDACTED]"]},
{"event":"on","secret_urls":["[REDACTED]"]},{"event":"longpush","secret_urls":["[REDACTED]"]}]}}`, saved)

	assert.JSONEq(t, `{"settings":{"actions":[{"event":"on","secret_urls":["http://192.0.2.5/first"]},
{"event":"on","secret_urls":["http://192.0.2.5/second"]},{"event":"longpush"}]}}`, got)
	assert.Equal(t, []string{"settings.actions[2].secret_urls"}, need)

	// With the first action gone, the place no longer says which of the two equal ones this is.
	got, _, _, need = resolveDevice(t, `{"settings":{"actions":[{"event":"on","secret_urls":["[REDACTED]"]},
{"event":"off","secret_urls":["[REDACTED]"]}]}}`, saved)

	assert.JSONEq(t, `{"settings":{"actions":[{"event":"on"},{"event":"off","secret_urls":["http://192.0.2.5/third"]}]}}`, got)
	assert.Equal(t, []string{"settings.actions[0].secret_urls"}, need)
}

// A variable is found by its name, wherever it stands in the list. A place says nothing about any
// other entry.
func TestResolveDevicesFile_Lists(t *testing.T) {
	saved := `{"settings":{"wifi":[{"name":"mqtt_password","type":"string","default_value":"var-pw"},{"name":"b","default_value":1}],
"nets":[{"ssid":"one","pass":"one-pw"},{"ssid":"two","pass":"two-pw"}]}}`

	// The variable reads unlike the saved one, so only its name can find it.
	got, _, _, need := resolveDevice(t, `{"settings":{"wifi":[{"name":"b","default_value":2},
{"name":"mqtt_password","type":"text","default_value":"[REDACTED]"}],
"nets":[{"ssid":"changed","pass":"[REDACTED]"},{"ssid":"two","pass":"[REDACTED]"}]}}`, saved)

	assert.JSONEq(t, `{"settings":{"wifi":[{"name":"b","default_value":2},{"name":"mqtt_password","type":"text","default_value":"var-pw"}],
"nets":[{"ssid":"changed"},{"ssid":"two","pass":"two-pw"}]}}`, got)
	assert.Equal(t, []string{"settings.nets[0].pass"}, need)

	got, _, lost, need := resolveDevice(t, `{"settings":{"wifi":[{"name":"renamed","type":"string","default_value":"[REDACTED]"}]}}`, saved)

	assert.NotContains(t, got, "var-pw")
	assert.Contains(t, lost, "settings.wifi[0].default_value")
	assert.Equal(t, []string{"settings.wifi[0].default_value"}, need)
}

// A saved text that is the marker itself is not a password.
func TestResolveDevicesFile_SavedMarkerIsNotRestored(t *testing.T) {
	got, _, _, need := resolveDevice(t, `{"settings":{"wifi":{"pass":"[REDACTED]"}}}`,
		`{"settings":{"wifi":{"pass":"[REDACTED]"}}}`)

	assert.JSONEq(t, `{"settings":{"wifi":{}}}`, got)
	assert.Equal(t, []string{"settings.wifi.pass"}, need)
}
