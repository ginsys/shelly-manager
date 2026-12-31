package seal

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every value here is made up.

func testKey(t testing.TB, fill byte) *Key {
	t.Helper()
	key, err := NewKey(bytes.Repeat([]byte{fill}, 32))
	require.NoError(t, err)
	return key
}

var sealedString = regexp.MustCompile(`"enc:v1:[A-Za-z0-9+/]{20,}={0,2}"`)

// marked writes "*" for each sealed value, so that a case shows which bytes changed and that no other did.
func marked(sealed []byte) string { return sealedString.ReplaceAllString(string(sealed), `"*"`) }

// Sealing changes the secret places and nothing else, and opening gives the text back byte for byte.
func TestSealText(t *testing.T) {
	long := strings.Repeat("a", 1<<20)
	cases := []struct{ name, in, want string }{
		{"spaces and line ends", "{ \"pass\" :\r\n\t\"w1\" ,\n \"n\" : 1 }\n", "{ \"pass\" :\r\n\t\"*\" ,\n \"n\" : 1 }\n"},
		{"key order", `{"z":1,"token":"w1","a":2}`, `{"z":1,"token":"*","a":2}`},
		{"a name given twice", `{"pass":"w1","pass":"w2","pass":""}`, `{"pass":"*","pass":"*","pass":""}`},
		{"number spellings", `{"api_key":1e3,"auth_pass":4503599627370497,"n":1.50}`, `{"api_key":"*","auth_pass":"*","n":1.50}`},
		{"escapes", `{"pass":"caf\u00e9","name":"caf\u00e9","key":"café"}`, `{"pass":"*","name":"caf\u00e9","key":"*"}`},
		{"a name written with escapes", `{"p\u0061ss":"w1"}`, `{"p\u0061ss":"*"}`},
		{"empty object", `{}`, `{}`},
		{"empty secrets stay", `{"pass":"","token":{},"key":[],"psk":null,"password_set":true,"secret":"********"}`,
			`{"pass":"","token":{},"key":[],"psk":null,"password_set":true,"secret":"********"}`},
		{"null", `null`, `null`},
		{"a number alone", `17`, `17`},
		{"nested lists", `[[{"list":[{"token":"w1"},{"label":"keep"}]}]]`, `[[{"list":[{"token":"*"},{"label":"keep"}]}]]`},
		{"a secret that is an object", `{"pass":{ "a" : "w1" },"n":1}`, `{"pass":"*","n":1}`},
		{"a secret that is a list", `{"api_tokens":[ "w1", "w2" ]}`, `{"api_tokens":"*"}`},
		{"action addresses", `{"actions":{"btn_on_url":[{"urls":["http://h.example/?t=w1"]}]},"secret_urls":["w2"]}`,
			`{"actions":{"btn_on_url":[{"urls":"*"}]},"secret_urls":"*"}`},
		{"any text with an @, in lists too", `{"a":"http://u:w1@h.example/x","b":["u:w2@h.example:1883"],"c":"http://h.example/x:y","d":"a@example.com"}`,
			`{"a":"*","b":["*"],"c":"http://h.example/x:y","d":"*"}`},
		{"secrets inside a secret, and a login before one", `{"a":{"token":{"pass":"w1","x":"u:w2@h"}},"pass":"w3","b":"u:w4@h"}`,
			`{"a":{"token":"*"},"pass":"*","b":"*"}`},
		{"a broker login with no password", `{"mqtt":{"server":"u@broker.example"}}`, `{"mqtt":{"server":"*"}}`},
		{"a login before an address", `{"a":"u:w1@h.example/?next=http://x.example"}`, `{"a":"*"}`},
		{"a login with no password", `{"a":"http://w1@192.0.2.9","b":"http://u:12/w2@192.0.2.9","server":["w3@broker.example"]}`,
			`{"a":"*","b":"*","server":["*"]}`},
		{"the default of a variable with a secret name",
			`[{"name":"wifi_password","default_value":"w1"},{"Name":"ap_password","DEFAULT_VALUE":1234},{"name":"room","default_value":"hall"}]`,
			`[{"name":"wifi_password","default_value":"*"},{"Name":"ap_password","DEFAULT_VALUE":"*"},{"name":"room","default_value":"hall"}]`},
		{"two names, a secret one decides", `[{"default_value":"w1","name":"wifi_password","NAME":"room"}]`,
			`[{"default_value":"*","name":"wifi_password","NAME":"room"}]`},
		{"a login after another address", `{"a":"http://h.example:80/x, ftp://u:w1@h.example","b":"see http://h.example:80/x u:w2@h.example"}`,
			`{"a":"*","b":"*"}`},
		{"a password with a slash or a mark in it", `{"a":"u:w/1@h.example","b":"mqtt://u:w?1@h.example","c":"u:w#1@h.example"}`,
			`{"a":"*","b":"*","c":"*"}`},
		{"a person's own prefixed value", `{"pass":"enc:v1:abc","name":"enc:v1:abc"}`, `{"pass":"*","name":"enc:v1:abc"}`},
		{"a lost value is not sealed again", `{"pass":"enc:lost","token":"w1"}`, `{"pass":"enc:lost","token":"*"}`},
		{"a lost login address", `"enc:lost"`, `"enc:lost"`},
		{"a large text", `{"pass":"` + long + `","note":"` + long + `"}`, `{"pass":"*","note":"` + long + `"}`},
		{"not JSON", `pass=w1`, `"*"`},
		{"JSON with more behind it", `{"a":1} x`, `"*"`},
		{"empty", ``, ``},
		{"the mask alone", `********`, `********`},
	}
	key := testKey(t, 1)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sealed := key.SealText([]byte(c.in), Rules{})
			assert.Equal(t, c.want, marked(sealed))
			assert.Equal(t, c.in, string(key.OpenText(sealed)))
		})
	}
}

// A string that the key opens reads back as written, wherever it stands, and opening goes one level deep.
func TestSealText_ALiteralValueOfTheKey(t *testing.T) {
	key := testKey(t, 1)
	envelope := string(key.Seal([]byte(`"made-up-word"`)))
	twice := string(key.Seal([]byte(envelope)))
	spelled := strings.Replace(envelope, "enc:", `enc\u003a`, 1)
	for _, c := range []struct {
		rules Rules
		text  string
	}{
		{Rules{}, `{"name":` + envelope + `}`},
		{Rules{}, `[` + envelope + `,{"pass":"x"}]`},
		{Rules{}, envelope},
		{Rules{}, `{"name":` + twice + `,"pass":` + envelope + `}`},
		// Texts that are sealed whole.
		{Rules{}, `name=` + envelope},
		{Rules{Differences: true}, `{"name":` + envelope + `}`},
		// Spelled with an escape it is no value of the writer, whatever else the text holds.
		{Rules{}, `{"name":` + spelled + `,"other":"enc:v1:"}`},
		{Rules{}, `{"name":` + spelled + `,"pass":"x"}`},
	} {
		sealed := key.SealText([]byte(c.text), c.rules)
		assert.Equal(t, c.text, string(key.OpenText(sealed)))
		again := key.SealText(sealed, c.rules)
		assert.Equal(t, string(sealed), string(key.OpenText(again)), "a sealed text of a sealed text")
	}
}

// A difference list with a number that no float holds is still read by its paths.
func TestPlaces_ALargeNumberInADifference(t *testing.T) {
	const text = `[{"path":"mqtt.user","actual":1e1000},{"path":"mqtt.pass","actual":"w1"}]`
	sealed := testKey(t, 1).SealText([]byte(text), RulesFor("config_histories", "changes"))
	assert.Equal(t, `[{"path":"mqtt.user","actual":1e1000},{"path":"mqtt.pass","actual":"*"}]`, marked(sealed))
}

// What the API masks is sealed. The texts are the examples of the masking tests, and "sealed" names every
// value of them that those tests expect to be hidden.
func TestSealText_WhatTheAPIMasks(t *testing.T) {
	channel := RulesFor("notification_channels", "config")
	changes := RulesFor("config_histories", "changes")
	cases := []struct {
		name  string
		rules Rules
		in    string
		want  string
	}{
		// api/config_history_secrets_test.go
		{"secret leaf", changes, `[{"path":"mqtt.pass","expected":"a","actual":"b"}]`, `[{"path":"mqtt.pass","expected":"*","actual":"*"}]`},
		{"secret ancestor, plain leaf", changes, `[{"path":"api_key.value","expected":"old","actual":"new","type":"modified"}]`,
			`[{"path":"api_key.value","expected":"*","actual":"*","type":"modified"}]`},
		{"secret list entry", changes, `[{"path":"relays[0].pass","expected":"a","actual":"b"}]`,
			`[{"path":"relays[0].pass","expected":"*","actual":"*"}]`},
		{"secret under a list key", changes, `[{"path":"tokens[2]","expected":"a","actual":"b"}]`,
			`[{"path":"tokens[2]","expected":"*","actual":"*"}]`},
		{"section that holds a secret", changes, `[{"path":"mqtt","expected":{"user":"u","pass":"p"},"actual":null}]`,
			`[{"path":"mqtt","expected":{"user":"u","pass":"*"},"actual":null}]`},
		{"plain values stay", changes, `[{"path":"mqtt.user","expected":"a","actual":"b"}]`, `[{"path":"mqtt.user","expected":"a","actual":"b"}]`},
		{"a side that is absent", changes, `[{"path":"mqtt.pass","actual":"b"}]`, `[{"path":"mqtt.pass","actual":"*"}]`},
		{"no path", changes, `[{"expected":{"pass":"p"},"actual":"x"}]`, `"*"`},
		{"an empty path", changes, `[{"path":"","expected":{"pass":"p"},"actual":"x"}]`, `[{"path":"","expected":{"pass":"*"},"actual":"x"}]`},
		{"a key with literal brackets", changes, `[{"path":"mqtt.credentials[password]","expected":"a","actual":"b"}]`,
			`[{"path":"mqtt.credentials[password]","expected":"*","actual":"*"}]`},
		{"a secret field outside expected and actual", changes, `[{"path":"mqtt.user","expected":"a","actual":"b","password":"p"}]`,
			`[{"path":"mqtt.user","expected":"a","actual":"b","password":"*"}]`},
		{"an object that is no difference", changes, `[{"password":"p"}]`, `"*"`},
		{"a path that is not text", changes, `[{"path":7,"expected":"a","actual":"b"}]`, `"*"`},
		{"an item that is not an object", changes, `[{"path":"mqtt.pass","actual":"b"},null]`, `"*"`},
		{"an object instead of a list", changes, `{"path":"mqtt.pass","actual":"b"}`, `"*"`},
		{"a string instead of a list", changes, `"w1"`, `"*"`},
		{"the JSON null", changes, `null`, `null`},
		{"an empty list", changes, `[]`, `[]`},
		{"a secret path named after its values", changes, `[{"expected":"a","actual":"b","path":"mqtt.pass"}]`,
			`[{"expected":"*","actual":"*","path":"mqtt.pass"}]`},
		{"two paths, one secret", changes, `[{"path":"mqtt.pass","path":"mqtt.user","expected":"a","actual":"b"}]`,
			`[{"path":"mqtt.pass","path":"mqtt.user","expected":"*","actual":"*"}]`},
		// configuration/drift_mask_test.go
		{"a stored report", Rules{}, `[{"device_id":1,"differences":[{"path":"wifi.password","expected":"a","actual":"b"},` +
			`{"path":"mqtt","expected":{"server":"broker.example","pass":"p"},"actual":null}]}]`,
			`[{"device_id":1,"differences":[{"path":"wifi.password","expected":"*","actual":"*"},` +
				`{"path":"mqtt","expected":{"server":"broker.example","pass":"*"},"actual":null}]}]`},
		{"an action address the comparison replaced", Rules{}, `{"path":"actions.0.secret_urls","expected":"[redacted]","actual":""}`,
			`{"path":"actions.0.secret_urls","expected":"*","actual":""}`},
		{"a broker login in a difference", Rules{}, `[{"path":"mqtt.server","expected":"u@broker.example","actual":"broker.example"}]`,
			`[{"path":"mqtt.server","expected":"*","actual":"broker.example"}]`},
		// notification/config_secrets_test.go
		{"every channel slot", channel, `{"url":"https://h.example/hook?t=tok","method":"POST","timeout":5,"secret":"s3",` +
			`"headers":{"Authorization":"Bearer b","X-Env":"prod"},"api_key":12345,"token_list":["a","b"],` +
			`"opts":{"password":"pw","name":"n"}}`,
			`{"url":"*","method":"POST","timeout":5,"secret":"*","headers":"*","api_key":"*","token_list":"*",` +
				`"opts":{"password":"*","name":"n"}}`},
		{"slack", channel, `{"webhook_url":"https://hooks.slack.com/services/T/B/X","channel":"#ops"}`, `{"webhook_url":"*","channel":"#ops"}`},
		{"slots in other spellings", channel, `{"URL":"u","Webhook_URL":"v","Headers":{"A":"b"},"opts":{"url":"plain","headers":{"a":"b"}}}`,
			`{"URL":"*","Webhook_URL":"*","Headers":"*","opts":{"url":"plain","headers":{"a":"b"}}}`},
		// The one place where more is sealed than the API masks: an @ is not looked into.
		{"an e-mail address is sealed too", channel, `{"recipients":["a@example.com"],"subject":"s"}`,
			`{"recipients":["*"],"subject":"s"}`},
		{"a table name in capitals", RulesFor("NOTIFICATION_CHANNELS", "config"), `{"webhook_url":"u"}`, `{"webhook_url":"*"}`},
		{"a url is a slot in a channel only", Rules{}, `{"url":"https://h.example/x"}`, `{"url":"https://h.example/x"}`},
		// redact/redact_test.go and redact/walker_test.go
		{"key names", Rules{}, `{"psk":"a","client_secret":"a","wifi_key":"a","PASS":"a","PIN_CODE":1234,"ſecret":"a","apiKey":"a",` +
			`"pin":1,"keys_total":2,"ssid":"home","keep_alive":60}`,
			`{"psk":"*","client_secret":"*","wifi_key":"*","PASS":"*","PIN_CODE":"*","ſecret":"*","apiKey":"*",` +
				`"pin":1,"keys_total":2,"ssid":"home","keep_alive":60}`},
	}
	key := testKey(t, 1)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sealed := key.SealText([]byte(c.in), c.rules)
			assert.Equal(t, c.want, marked(sealed))
			assert.Equal(t, c.in, string(key.OpenText(sealed)))
		})
	}
}

// A value sealed twice gives two texts, and one that a key does not authenticate is refused.
func TestSealOpen(t *testing.T) {
	key, other := testKey(t, 1), testKey(t, 2)
	value := []byte(`"made-up-word"`)
	one, two := key.Seal(value), key.Seal(value)
	require.NotEqual(t, string(one), string(two))

	var stored string
	require.NoError(t, json.Unmarshal(one, &stored))
	require.True(t, strings.HasPrefix(stored, "enc:v1:"), stored)
	sealed, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, "enc:v1:"))
	require.NoError(t, err)
	assert.Len(t, sealed, 12+len(value)+16, "nonce, ciphertext and tag")
	opened, err := key.Open(stored)
	require.NoError(t, err)
	assert.Equal(t, string(value), string(opened))

	sealed[len(sealed)-20] ^= 1
	refused := map[string]struct {
		key  *Key
		text string
	}{
		"one changed bit": {key, "enc:v1:" + base64.StdEncoding.EncodeToString(sealed)},
		"another key":     {other, stored},
		"cut text":        {key, stored[:len(stored)-4]},
		"cut to nothing":  {key, "enc:v1:"},
		"no prefix":       {key, strings.TrimPrefix(stored, "enc:v1:")},
		"the lost mark":   {key, "enc:lost"},
	}
	for name, c := range refused {
		got, err := c.key.Open(c.text)
		require.Error(t, err, name)
		assert.Empty(t, got, name)
		assert.NotContains(t, err.Error(), "made-up-word", name)
		assert.NotContains(t, err.Error(), "enc:v1:"+strings.TrimPrefix(stored, "enc:v1:")[:8], name)
	}

	// A text under another key reads as it is stored.
	text := key.SealText([]byte(`{"pass":"made-up-word"}`), Rules{})
	assert.Equal(t, string(text), string(other.OpenText(text)))
}

// A value that does not open is sealed again at a secret place.
func TestSealText_AValueOfAnotherKey(t *testing.T) {
	key, other := testKey(t, 1), testKey(t, 2)
	theirs := other.SealText([]byte(`{"pass":"w1"}`), Rules{})
	ours := key.SealText(theirs, Rules{})
	assert.NotEqual(t, string(theirs), string(ours))
	assert.Equal(t, string(theirs), string(key.OpenText(ours)))
}

// Opening replaces values only, never a name.
func TestOpenText_LeavesNames(t *testing.T) {
	key := testKey(t, 1)
	sealed := string(key.Seal([]byte(`"w1"`)))
	text := `{` + sealed + `:` + sealed + `}`
	assert.Equal(t, `{`+sealed+`:"w1"}`, string(key.OpenText([]byte(text))))
}

func TestKey(t *testing.T) {
	_, err := NewKey(make([]byte, 16))
	assert.Error(t, err, "a key is 32 bytes")
	assert.Len(t, testKey(t, 1).ID(), 8)
	assert.Equal(t, testKey(t, 1).ID(), testKey(t, 1).ID())
	assert.NotEqual(t, testKey(t, 1).ID(), testKey(t, 2).ID())
}

// The text is read once: a deeply nested one of 1 MiB takes no longer than its size says. Reading what
// is left again at each level would read this one ten thousand times.
func TestSealText_DeeplyNested(t *testing.T) {
	const depth = 10000 // the most that json.Valid accepts
	nested := func(depth int) []byte {
		return []byte(strings.Repeat(`{"a":`, depth-1) + `{"token":"` + strings.Repeat("w", 1<<20) + `"}` +
			strings.Repeat(`}`, depth-1))
	}
	key := testKey(t, 1)
	text := nested(depth)
	require.True(t, json.Valid(text))

	started := time.Now()
	sealed := key.SealText(text, Rules{})
	opened := key.OpenText(sealed)
	assert.Less(t, time.Since(started), 10*time.Second)
	assert.Equal(t, string(nested(depth)[:20]), string(sealed[:20]), "the inner value is sealed, not the text")
	assert.Less(t, len(sealed), len(text)*3/2)
	assert.True(t, bytes.Equal(text, opened))

	deeper := nested(depth + 1)
	require.False(t, json.Valid(deeper))
	whole := key.SealText(deeper, Rules{})
	assert.Equal(t, `"enc:v1:`, string(whole[:8]))
	assert.True(t, bytes.Equal(deeper, key.OpenText(whole)))
}

func FuzzSealText(f *testing.F) {
	for _, seed := range []string{
		`{"pass":"w1","n":[1e3,{"token":{}}]}`, ` [ {"path":"a.key","expected":1,"actual":"u:p@h"} ] `,
		`{"url":"x","url":"enc:v1:abc"}`, `"enc:lost"`, `not json`, "\xff{}", `{"a":"\ud800"}`, ``,
	} {
		f.Add([]byte(seed))
	}
	key := testKey(f, 1)
	f.Fuzz(func(t *testing.T, text []byte) {
		for _, rules := range []Rules{{}, RulesFor("notification_channels", "config"), RulesFor("config_histories", "changes")} {
			sealed := key.SealText(text, rules)
			if opened := key.OpenText(sealed); !bytes.Equal(text, opened) {
				t.Fatalf("sealed %q, opened %q", sealed, opened)
			}
		}
	})
}
