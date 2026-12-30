package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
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

// Whatever the settings hold, no complete "auth" pair is left, a second run changes nothing, the
// login in use stays the same, and an "auth" that is no pair stays (ginsys/shelly-manager#1210).
func TestNormalizeDeviceLogin(t *testing.T) {
	flats := []string{``, `"auth_user":"","auth_pass":"",`, `"auth_user":"root","auth_pass":"x",`,
		`"auth_user":"root",`, `"auth_pass":12345678,`, `"auth_enabled":false,`}
	auths := []string{``, `"auth":true,`, `"auth":false,`, `"auth":null,`, `"auth":"********",`, `"auth":{},`,
		`"auth":{"username":"admin"},`, `"auth":{"password":"pw"},`, `"auth":{"username":"admin","password":""},`,
		`"auth":{"username":"admin","password":7},`, `"auth":{"username":"admin","password":"pw"},`}
	for _, flat := range flats {
		for _, auth := range auths {
			text := `{` + flat + auth + `"gen":1}`
			var document map[string]any
			require.NoError(t, json.Unmarshal([]byte(text), &document))
			before := maps.Clone(document)
			user, pass, legacy := LegacyDeviceAuth(text)

			NormalizeDeviceLogin(document)

			pair, _ := document["auth"].(map[string]any)
			complete := pair["username"] != nil && pair["username"] != "" &&
				pair["password"] != nil && pair["password"] != "" && pair["password"] != float64(7)
			require.False(t, complete, "a pair is left of %s", text)
			if legacy {
				require.Equal(t, []any{true, user, pass},
					[]any{document["auth_enabled"], document["auth_user"], document["auth_pass"]}, text)
			} else {
				require.Equal(t, before["auth_user"], document["auth_user"], text)
				require.Equal(t, before["auth_pass"], document["auth_pass"], text)
			}
			if _, isPair := before["auth"].(map[string]any); !isPair {
				require.Equal(t, before["auth"], document["auth"], text)
			}
			once := maps.Clone(document)
			NormalizeDeviceLogin(document)
			require.Equal(t, once, document, text)

			stored, err := json.Marshal(document)
			require.NoError(t, err)
			require.JSONEq(t, string(stored), NormalizeDeviceLoginText(text), text)
		}
	}
	for _, text := range []string{``, `null`, `[]`, `{`} {
		require.Equal(t, text, NormalizeDeviceLoginText(text))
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
