package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// The configuration builder must reach a device with credentials stored in the legacy shape.
func TestCreateClientForDevice_UsesLegacyDeviceCredentials(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ := r.BasicAuth()
		mu.Lock()
		seen = append(seen, user+":"+pass)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"68C63A654321","auth":true,"fw":"1.14.0"}`)
	}))
	defer server.Close()

	service, db := setupTestService(t)
	device := &Device{
		ID:       1,
		Name:     "plug",
		Type:     "SHPLG-S",
		IP:       strings.TrimPrefix(server.URL, "http://"),
		MAC:      "68:C6:3A:65:43:21",
		Settings: `{"gen":1,"auth":{"username":"legacy","password":"legacypw"}}`,
	}
	require.NoError(t, db.Create(device).Error)

	client, err := service.createClientForDevice(device.ID)
	require.NoError(t, err)
	_, _ = client.GetInfo(context.Background())

	mu.Lock()
	defer mu.Unlock()
	require.Greater(t, len(seen), 1, "the client sent no request to the device")
	// The first request reads who answers and carries no login (ginsys/shelly-manager#1046).
	require.Equal(t, ":", seen[0])
	for _, got := range seen[1:] {
		require.Equal(t, "legacy:legacypw", got)
	}
}

// Whatever the settings hold, no user name or password stays in "auth" beside a complete flat
// login, nothing else is moved or removed, and a second run changes nothing
// (ginsys/shelly-manager#1210).
func TestDropOlderLogin(t *testing.T) {
	flats := []string{``, `"auth_user":"","auth_pass":"",`, `"auth_user":"root","auth_pass":"x",`,
		`"auth_user":"root",`, `"auth_pass":12345678,`, `"AUTH_USER":"root","AUTH_PASS":"x",`}
	auths := []string{``, `"auth":true,`, `"auth":false,`, `"auth":null,`, `"auth":"********",`, `"auth":{},`,
		`"auth":{"username":"admin"},`, `"auth":{"username":"admin","password":"pw"},`,
		`"auth":{"Username":"admin","PaſſWord":"pw"},`, `"auth":{"username":"admin","password":"pw","realm":"r"},`,
		`"auth":{"realm":"r"},`}
	for _, flat := range flats {
		for _, auth := range auths {
			text := `{` + flat + auth + `"gen":1}`
			var document, want map[string]any
			require.NoError(t, json.Unmarshal([]byte(text), &document))
			require.NoError(t, json.Unmarshal([]byte(text), &want))
			if pair, ok := want["auth"].(map[string]any); ok && want["auth_user"] == "root" && want["auth_pass"] == "x" {
				for _, name := range []string{"username", "password", "Username", "PaſſWord"} {
					delete(pair, name)
				}
				if len(pair) == 0 {
					delete(want, "auth")
				}
			}

			DropOlderLogin(document)
			require.Equal(t, want, document, text)
			require.False(t, DropOlderLogin(document), text)
			require.Equal(t, want, document, text)
		}
	}
}

func TestLegacyDeviceAuth(t *testing.T) {
	cases := []struct {
		name, settings, user, pass string
		ok                         bool
	}{
		{"legacy pair", `{"gen":1,"auth":{"username":"admin","password":"pw"}}`, "admin", "pw", true},
		{"legacy pair beside empty flat keys", `{"auth_user":"","auth_pass":"","auth":{"username":"admin","password":"pw"}}`, "admin", "pw", true},
		{"flat keys win", `{"auth_user":"root","auth_pass":"x","auth":{"username":"admin","password":"pw"}}`, "", "", false},
		{"discovery boolean", `{"auth":false}`, "", "", false},
		{"incomplete legacy pair", `{"auth":{"username":"admin"}}`, "", "", false},
		{"no auth", `{"gen":2}`, "", "", false},
		{"empty", ``, "", "", false},
		{"invalid json", `{`, "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user, pass, ok := LegacyDeviceAuth(tc.settings)
			if user != tc.user || pass != tc.pass || ok != tc.ok {
				t.Errorf("got (%q, %q, %v), want (%q, %q, %v)", user, pass, ok, tc.user, tc.pass, tc.ok)
			}
		})
	}
}
