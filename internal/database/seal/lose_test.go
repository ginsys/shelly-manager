package seal

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// What a lost key leaves: a mark of the shape that is read at its place, every other byte as it was,
// and nothing that a later write encrypts.
func TestLoseText(t *testing.T) {
	old, key := testKey(t, 1), testKey(t, 2)
	gone := func(value string) string { return string(old.Seal([]byte(value))) }
	kept := string(key.Seal([]byte(`"of the new key"`)))
	for name, c := range map[string]struct{ text, want string }{
		"a password":          {`{"pass":` + gone(`"w"`) + `,"ssid":"home"}`, `{"pass":"enc:lost","ssid":"home"}`},
		"a list of addresses": {`{"urls":` + gone(`["a","b"]`) + `}`, `{"urls":["enc:lost"]}`},
		"hidden addresses":    {`{"Secret_URLs":` + gone(`["a"]`) + `}`, `{"Secret_URLs":["enc:lost"]}`},
		"headers":             {`{"headers": ` + gone(`{"A":"b"}`) + `}`, `{"headers": {"enc:lost":"enc:lost"}}`},
		"a number":            {`{"auth_pass":` + gone(`123`) + `}`, `{"auth_pass":"enc:lost"}`},
		"a whole text":        {gone(`not JSON`), `"enc:lost"`},
		"at a plain place":    {`{"name":[` + gone(`"w"`) + `]}`, `{"name":["enc:lost"]}`},
		"of the new key":      {`{"pass":` + kept + `}`, `{"pass":` + kept + `}`},
		"too short":           {`{"pass":"enc:v1:abc"}`, `{"pass":"enc:v1:abc"}`},
		"no base64":           {`{"pass":"enc:v1:` + strings.Repeat("!", 60) + `"}`, `{"pass":"enc:v1:` + strings.Repeat("!", 60) + `"}`},
		"already lost":        {`{"urls":["enc:lost"],"pass":"enc:lost"}`, `{"urls":["enc:lost"],"pass":"enc:lost"}`},
		"no JSON":             {`made up`, `made up`},
		"a bare sealed value": {strings.Trim(gone(`"w"`), `"`), `"enc:lost"`},
	} {
		assert.Equal(t, c.want, string(key.LoseText([]byte(c.text), Rules{})), name)
	}
	// In a map of texts, a name that takes a list elsewhere takes a text.
	assert.Equal(t, `{"urls":"enc:lost","headers":"enc:lost"}`, string(key.LoseText(
		[]byte(`{"urls":`+gone(`"office"`)+`,"headers":`+gone(`"desk"`)+`}`), RulesFor("provisioner_agents", "metadata"))))

	for _, text := range []string{`{"urls":["enc:lost"]}`, `{"secret_urls":["enc:lost"]}`, `{"headers":{"enc:lost":"enc:lost"}}`} {
		assert.Equal(t, text, string(key.SealText([]byte(text), RulesFor("notification_channels", "config"))), "a mark is left as it is")
	}
	assert.NotContains(t, string(key.SealText([]byte(`{"urls":["enc:lost","made-up"]}`), Rules{})), "made-up")
}
