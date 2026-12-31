package seal

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// What a backup without passwords holds: the mark of its place at every secret place, and at every
// string that no reader can use as it stands. Every other byte stays.
func TestRemove(t *testing.T) {
	key := testKey(t, 1)
	sealed := string(key.Seal([]byte(`"made-up"`)))
	for name, c := range map[string]struct {
		rules      Rules
		text, want string
	}{
		"a password":          {text: `{"pass":"made-up","ssid":"home"}`, want: `{"pass":"enc:lost","ssid":"home"}`},
		"a list of addresses": {text: `{"urls": ["made-up","b"]}`, want: `{"urls": ["enc:lost"]}`},
		"hidden addresses":    {text: `{"Secret_URLs":["made-up"]}`, want: `{"Secret_URLs":["enc:lost"]}`},
		"headers": {
			rules: RulesFor("notification_channels", "config"),
			text:  `{"headers":{"A":"made-up"},"url":"made-up"}`, want: `{"headers":{"enc:lost":"enc:lost"},"url":"enc:lost"}`,
		},
		"a number":     {text: `{"auth_pass":123}`, want: `{"auth_pass":"enc:lost"}`},
		"a whole text": {text: `made-up`, want: `"enc:lost"`},
		"a difference": {
			rules: RulesFor("config_histories", "changes"),
			text:  `[{"path":"wifi.password","expected":"made-up","actual":"other"}]`,
			want:  `[{"path":"wifi.password","expected":"enc:lost","actual":"enc:lost"}]`,
		},
		"an address with an @":          {text: `{"to":["made-up@example.test"]}`, want: `{"to":["enc:lost"]}`},
		"encrypted at a secret place":   {text: `{"pass":` + sealed + `}`, want: `{"pass":"enc:lost"}`},
		"encrypted at a plain place":    {text: `{"name":[` + sealed + `]}`, want: `{"name":["enc:lost"]}`},
		"encrypted addresses":           {text: `{"urls":` + sealed + `}`, want: `{"urls":["enc:lost"]}`},
		"nothing to take":               {text: `{"pass":"","key":"********","passive":true,"ssid":"home"}`, want: `{"pass":"","key":"********","passive":true,"ssid":"home"}`},
		"already lost":                  {text: `{"urls":["enc:lost"],"pass":"enc:lost","headers":{"enc:lost":"enc:lost"}}`, want: `{"urls":["enc:lost"],"pass":"enc:lost","headers":{"enc:lost":"enc:lost"}}`},
		"no password, every byte stays": {text: "{ \"a\" : 1 }\n", want: "{ \"a\" : 1 }\n"},
		"no text":                       {text: ``, want: ``},
	} {
		assert.Equal(t, c.want, string(Remove([]byte(c.text), c.rules)), name)
	}
}

// A mark of a lost list or of lost headers is no secret place, so no later write encrypts it.
func TestPlaces_LostMarks(t *testing.T) {
	for _, text := range []string{`{"urls":["enc:lost"]}`, `{"secret_urls":["enc:lost"]}`, `{"headers":{"enc:lost":"enc:lost"}}`} {
		assert.Empty(t, Places([]byte(text), Rules{}), text)
	}
	assert.NotEmpty(t, Places([]byte(`{"urls":["enc:lost","made-up"]}`), Rules{}))
}
