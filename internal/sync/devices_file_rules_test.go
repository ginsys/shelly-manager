package sync

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A marker takes a saved password only where the text is exactly what the export writes for it.
func TestResolveDevicesFile_OnlyWhatTheExportWrote(t *testing.T) {
	got, _, _, need := resolveDevice(t, `{"settings":{"cloud":{"url":"[REDACTED]","pass":"[REDACTED]"}}}`,
		`{"settings":{"cloud":{"url":"https://u:url-pw@192.0.2.5","pass":""}}}`)

	assert.JSONEq(t, `{"settings":{"cloud":{}}}`, got)
	assert.Equal(t, []string{"settings.cloud.pass", "settings.cloud.url"}, need)
}

// A password is not moved to another server, account or network.
func TestResolveDevicesFile_AnotherOwner(t *testing.T) {
	const saved = `{"login":{"enabled":true,"user":"admin","password":"login-pw"},
"settings":{"mqtt":{"server":"192.0.2.5","user":"alice","pass":"mqtt-pw"},"wifi":{"sta":{"ssid":"home","pass":"wifi-pw"}},
"gen":{"username":"carol","password":"gen-pw"},"old":{"auth_user":"dave","auth_pass":"old-pw"},
"long":{"ſerver":"192.0.2.5","pass":"long-pw"},"listed":{"server":"192.0.2.5","passwords":["listed-pw",{}]}}}`
	const file = `{"login":{"enabled":true,"user":"admin","password":"[REDACTED]"},
"settings":{"mqtt":{"server":"192.0.2.5","user":"alice","pass":"[REDACTED]"},"wifi":{"sta":{"ssid":"home","pass":"[REDACTED]"}},
"gen":{"username":"carol","password":"[REDACTED]"},"old":{"auth_user":"dave","auth_pass":"[REDACTED]"},
"long":{"ſerver":"192.0.2.5","pass":"[REDACTED]"},"listed":{"server":"192.0.2.5","passwords":["[REDACTED]",{}]}}}`
	cases := map[string]struct{ old, new, need string }{
		"server":   {`"mqtt":{"server":"192.0.2.5"`, `"mqtt":{"server":"192.0.2.9"`, "settings.mqtt.pass: the server changed, so type its password"},
		"user":     {`"user":"alice"`, `"user":"bob"`, "settings.mqtt.pass: the user changed, so type its password"},
		"ssid":     {`"ssid":"home"`, `"ssid":"cafe"`, "settings.wifi.sta.pass: the ssid changed, so type its password"},
		"login":    {`"user":"admin"`, `"user":"root"`, "login.password: the user changed, so type its password"},
		"username": {`"username":"carol"`, `"username":"eve"`, "settings.gen.password: the username changed, so type its password"},
		"auth_user": {`"auth_user":"dave"`, `"auth_user":"eve"`,
			"settings.old.auth_pass: the auth_user changed, so type its password"},
		"long s": {`"ſerver":"192.0.2.5"`, `"ſerver":"192.0.2.9"`, "settings.long.pass: the server changed, so type its password"},
		"a list with an object": {`"server":"192.0.2.5","passwords"`, `"server":"192.0.2.9","passwords"`,
			"settings.listed.passwords: the server changed, so type its password"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, lost, need := resolveDevice(t, strings.Replace(file, c.old, c.new, 1), saved)

			assert.Equal(t, []string{c.need}, need)
			require.Len(t, lost, 1)
			place, _, _ := strings.Cut(c.need, ":")
			assert.True(t, strings.HasPrefix(lost[0], place), "%v", lost) // a list is lost entry by entry
		})
	}
}

// A saved server that is the marker itself does not come back, so neither does its password.
func TestResolveDevicesFile_OwnerThatIsTheMarker(t *testing.T) {
	got, _, _, need := resolveDevice(t, `{"settings":{"mqtt":{"server":"[REDACTED]","pass":"[REDACTED]","n":1}}}`,
		`{"settings":{"mqtt":{"server":"[REDACTED]","pass":"mqtt-pw"}}}`)

	assert.NotContains(t, got, "mqtt-pw")
	assert.Len(t, need, 2)
}

// A saved field name with the marker does not come back with the part that was written as a whole.
func TestResolveDevicesFile_MarkerInASavedName(t *testing.T) {
	_, _, _, need := resolveDevice(t, `{"settings":{"password":"[REDACTED]"}}`,
		`{"settings":{"password":{"[REDACTED]":"inner-pw"}}}`)

	assert.Equal(t, []string{"settings.password"}, need)
}

// Two numbers with absurd exponents are two numbers, also as an owner of a password.
func TestResolveDevicesFile_AbsurdExponents(t *testing.T) {
	got, _, _, need := resolveDevice(t, `{"settings":{"mqtt":{"user":1e-9223372036854775808,"pass":"[REDACTED]","n":1}}}`,
		`{"settings":{"mqtt":{"user":10e9223372036854775807,"pass":"mqtt-pw"}}}`)

	assert.NotContains(t, got, "mqtt-pw")
	assert.Equal(t, []string{"settings.mqtt.pass: the user changed, so type its password"}, need)
}

// The entries of a list have their own owners: a changed server above them takes no password away.
func TestResolveDevicesFile_ListUnderAChangedOwner(t *testing.T) {
	got, _, _, need := resolveDevice(t,
		`{"settings":{"group":{"server":"192.0.2.9","nets":[{"ssid":"three","pass":"[REDACTED]"},{"ssid":"two","pass":"[REDACTED]"}]}}}`,
		`{"settings":{"group":{"server":"192.0.2.5","nets":[{"ssid":"one","pass":"one-pw"},{"ssid":"two","pass":"two-pw"}]}}}`)

	assert.JSONEq(t, `{"settings":{"group":{"server":"192.0.2.9","nets":[{"ssid":"three"},{"ssid":"two","pass":"two-pw"}]}}}`, got)
	assert.Equal(t, []string{"settings.group.nets[0].pass"}, need)
}

// An object without an owner of its own belongs to the owner around it, also inside a list. A field
// "user" that holds null is no owner.
func TestResolveDevicesFile_PartWithoutAnOwner(t *testing.T) {
	for _, part := range []string{
		`{"auth":{"password":%s}}`,
		`{"logins":[{"id":1,"pass":%s}]}`,
		`{"deep":{"more":{"password":%s}}}`,
		`{"auth":{"user":null,"password":%s}}`,
	} {
		saved := fmt.Sprintf(part, `"part-pw"`)
		in := strings.Replace(fmt.Sprintf(part, `"[REDACTED]"`), "{", `{"server":"192.0.2.9",`, 1)

		got, _, _, need := resolveDevice(t, `{"settings":{"x":`+in+`}}`,
			`{"settings":{"x":`+strings.Replace(saved, "{", `{"server":"192.0.2.5",`, 1)+`}}`)

		assert.NotContains(t, got, "part-pw", part)
		require.Len(t, need, 1, part)
		assert.Contains(t, need[0], ": the server changed, so type its password", part)
	}
}

// Under a changed owner only the marker is left out: the plain values beside it stay, and an entry
// of a list that has its own owner keeps its password.
func TestResolveDevicesFile_PlainValuesUnderAChangedOwner(t *testing.T) {
	got, _, _, need := resolveDevice(t,
		`{"settings":{"wifi":{"ssid":"two","ap":{"enable":false,"pass":"[REDACTED]"},"nets":[{"ssid":"b","pass":"[REDACTED]"},{"id":1,"pass":"[REDACTED]"}]}}}`,
		`{"settings":{"wifi":{"ssid":"one","ap":{"enable":false,"pass":"ap-pw"},"nets":[{"ssid":"b","pass":"b-pw"},{"id":1,"pass":"id-pw"}]}}}`)

	assert.JSONEq(t, `{"settings":{"wifi":{"ssid":"two","ap":{"enable":false},"nets":[{"ssid":"b","pass":"b-pw"},{"id":1}]}}}`, got)
	assert.Equal(t, []string{
		"settings.wifi.ap.pass: the ssid changed, so type its password",
		"settings.wifi.nets[1].pass: the ssid changed, so type its password",
	}, need)
}

// Two spellings of "name" name no variable.
func TestResolveDevicesFile_VariableWithTwoNames(t *testing.T) {
	for range 20 {
		got, _, _, need := resolveDevice(t, `{"settings":{"vars":[{"Name":"feed","default_value":"[REDACTED]"}]}}`,
			`{"settings":{"vars":[{"name":"ap_password","Name":"feed","default_value":"var-pw"}]}}`)

		require.NotContains(t, got, "var-pw")
		require.NotEmpty(t, need)
	}
}

// Where the export wrote one marker for a whole part, nothing inside an edited copy of it is filled.
func TestResolveDevicesFile_PartMaskedAsAWhole(t *testing.T) {
	got, _, _, need := resolveDevice(t,
		`{"settings":{"password":{"list":[{"name":"x","default_value":"[REDACTED]"}]}}}`,
		`{"settings":{"password":{"list":[{"name":"x","default_value":"part-pw"}]}}}`)

	assert.NotContains(t, got, "part-pw")
	assert.NotEmpty(t, need)
}

// A saved password whose text the result holds nowhere is named.
func TestResolveDevicesFile_Lost(t *testing.T) {
	_, _, lost, _ := resolveDevice(t, `{"settings":{"mqtt":{"server":"192.0.2.5"},"nets":[{"ssid":"two","pass":"[REDACTED]"}]}}`,
		`{"settings":{"mqtt":{"server":"a:server-pw@192.0.2.5"},"nets":[{"ssid":"one","pass":"one-pw"},{"ssid":"two","pass":"two-pw"}]}}`)

	assert.Equal(t, []string{"settings.mqtt.server", "settings.nets[0].pass"}, lost)
}

// A number is compared as written: who respells one beside a password types that password again.
func TestResolveDevicesFile_NumberSpelling(t *testing.T) {
	got, _, _, need := resolveDevice(t, `{"settings":{"mqtt":{"user":1000,"pass":"[REDACTED]"}}}`,
		`{"settings":{"mqtt":{"user":1e3,"pass":"mqtt-pw"}}}`)

	assert.NotContains(t, got, "mqtt-pw")
	assert.Equal(t, []string{"settings.mqtt.pass: the user changed, so type its password"}, need)
}

// Only mappings, lists and plain values are read, and a refusal names no value.
func TestReadDevicesFile_Refused(t *testing.T) {
	const yamlHead = "format: shelly-manager-devices\nversion: 1\n"
	const jsonHead = "{\"format\": \"shelly-manager-devices\",\n\"version\": 1"
	const device = yamlHead + "devices:\n  - mac: AABBCC000002\n    "
	deep := strings.Repeat("{a: ", 40) + "1" + strings.Repeat("}", 40)
	cases := map[string]struct{ content, place string }{
		"a tag directive":          {"%TAG !x! tag:Xk9,2000:\n---\n" + yamlHead, "line 1"},
		"a later directive":        {yamlHead + "...\n%TAG !x! tag:Xk9,2000:\n---\n", "line 4"},
		"an explicit number tag":   {device + "generation: !!int \"Xk9\"\n", "line 5"},
		"an explicit text tag":     {device + "name: !!str Xk9\n", "line 5"},
		"a tagged mapping":         {device + "settings: !Xk9 {}\n", "line 5"},
		"a number as a name":       {device + "settings: {1: Xk9}\n", "line 5"},
		"the marker as a name":     {device + "settings: {'[REDACTED]': 1}\n", "line 5"},
		"the marker as JSON name":  {jsonHead + ",\n\"devices\": [{\"mac\": \"x\", \"settings\": {\"[REDACTED]\": 1}}]}", "line 3"},
		"too deep":                 {device + "settings: " + deep + "\n", "line 5"},
		"too deep JSON":            {jsonHead + `,"devices":` + strings.Repeat("[", 40) + strings.Repeat("]", 40) + "}", "nested"},
		"no UTF-8":                 {device + "name: \"\xff\"\n", "UTF-8"},
		"a half character":         {jsonHead + `,"devices":[{"name":"\ud800"}]}`, "UTF-8"},
		"a replacement character":  {device + "name: \"\ufffd\"\n", "line 5"},
		"a replacement as a name":  {device + "settings: {\"\\uFFFD\": 1}\n", "line 5"},
		"an escaped replacement":   {jsonHead + `,"devices":[{"description":"\ufffd"}]}`, "line 2"},
		"the login twice":          {device + "login: {password: Xk9, Password: Xk9}\n", "field Password"},
		"an address with a login":  {yamlHead + "devices:\n  - address: 'u:Xk9@192.0.2.5'\n    generation: x\n", "device 1"},
		"a login where the MAC is": {yamlHead + "devices:\n  - mac: 'u:Xk9@x'\n    generation: x\n", "device 1"},
		"not a number":             {device + "settings: {x: .nan}\n", "line 5"},
		"a number in base 16":      {device + "settings: {x: 0x10}\n", "line 5: write this number in digits"},
		"a grouped number":         {device + "settings: {x: 1_000}\n", "line 5: write this number in digits"},
		"a bare point":             {device + "settings: {x: 9007199254740993.}\n", "line 5: write this number in digits"},
		"a plus sign":              {device + "settings: {x: +9007199254740993.0}\n", "line 5: write this number in digits"},
		"YAML that starts with {":  {"{format: shelly-manager-devices, version: 1}", "starts with {"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := readDevicesFile([]byte(c.content))

			require.ErrorIs(t, err, ErrDevicesFileMistake)
			assert.Contains(t, err.Error(), c.place)
			assert.NotContains(t, err.Error(), "Xk9")
		})
	}
}

// The mask that pages show is refused where a password stands, not in a name or a description.
func TestReadDevicesFile_StarsInAName(t *testing.T) {
	file, err := readDevicesFile([]byte("format: shelly-manager-devices\nversion: 1\n" +
		"devices:\n  - mac: AABBCC000002\n    name: '********'\n    description: '********'\n" +
		"    settings: {'custom********label': true}\n"))

	require.NoError(t, err)
	assert.Equal(t, "********", file.Devices[0].Description)
}
