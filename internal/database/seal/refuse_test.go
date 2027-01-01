package seal

import (
	"errors"
	"strings"
	"testing"
)

func TestGoneSaysWhatIsLostOrStillEncrypted(t *testing.T) {
	key, err := NewKey([]byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatal(err)
	}
	sealed := strings.Trim(string(key.Seal([]byte("x"))), `"`)
	for text, want := range map[string]bool{
		Lost:                   true,
		sealed:                 true,
		"":                     false,
		"secret":               false,
		"enc:v1:abc":           false, // too short to hold a nonce and a tag
		"enc:v1:":              false,
		"enc:lost ":            false,
		"a " + sealed:          false,
		sealed[:len(sealed)-1]: false,
	} {
		if got := Gone(text); got != want {
			t.Errorf("Gone(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestCheckNamesThePlaceAndNeverTheValue(t *testing.T) {
	const tail = " is not saved here. Type it again."
	for _, c := range []struct{ text, want string }{
		{`{"wifi":{"ssid":"net","password":"enc:lost"}}`, "wifi.password: This password" + tail},
		{`{"mqtt":{"server":"enc:lost"}}`, "mqtt.server: This address" + tail},
		{`{"mqtt":{"user":"enc:lost"}}`, "mqtt.user: This text" + tail},
		{`{"actions":[{"secret_urls":["enc:lost"]}]}`, "actions.secret_urls: This address" + tail},
		{`{"actions":[{"secret_urls":"enc:lost"}]}`, "actions.secret_urls: This address" + tail},
		{`{"recipients":["a@example.org","enc:lost"]}`, "recipients: This address" + tail},
		{`{"headers":"enc:lost"}`, "headers: This password" + tail},
		// A lost list or map holds the mark as its name too.
		{`{"headers":{"enc:lost":"enc:lost"}}`, "headers: This password" + tail},
		{`{"enc:lost":"enc:lost"}`, "settings: This text" + tail},
		{`"enc:lost"`, "settings: This text" + tail},
		{`enc:lost`, "settings: This text" + tail},
		{`{"b":"enc:lost","a":"enc:lost"}`, "a: This text" + tail},
		// A reader can take the first of two members of one name, so each counts.
		{`{"secret":"enc:lost","secret":null}`, "settings: This text" + tail},
		{`{"wifi":{"password":"secret"}}`, ""},
		{`not JSON`, ""},
		{``, ""},
	} {
		err := CheckJSON("settings", []byte(c.text))
		if c.want == "" {
			if err != nil {
				t.Errorf("CheckJSON(%s) = %v, want nil", c.text, err)
			}
			continue
		}
		if err == nil || err.Error() != c.want || !errors.Is(err, ErrGone) {
			t.Errorf("CheckJSON(%s) = %v, want %q", c.text, err, c.want)
		}
	}
	if err := Check("login password", Lost); err == nil || err.Error() != "login password: This password"+tail {
		t.Errorf("Check = %v", err)
	}
	if err := Check("login user", "admin"); err != nil {
		t.Errorf("Check of a readable value = %v", err)
	}
}
