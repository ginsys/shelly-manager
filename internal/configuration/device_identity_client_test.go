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

// ginsys/shelly-manager#1046: the client of a scheduled drift check carries the stored login, so
// the device at the address must first show the stored MAC address in a read without one.
func TestCreateClientForDevice_SendsNoLoginToAnotherDevice(t *testing.T) {
	cases := map[string]struct {
		storedMAC string
		wantLogin bool
	}{
		"another device":       {"DC:AA:2E:00:00:00", false},
		"a record with no MAC": {"", false},
		"the stored device":    {"68:C6:3A:12:34:56", true},
	}
	for name, tc := range cases {
		for _, gen := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/gen%d", name, gen), func(t *testing.T) {
				var mu sync.Mutex
				logins := 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hasLogin := r.Header.Get("Authorization") != ""
					if hasLogin {
						mu.Lock()
						logins++
						mu.Unlock()
					}
					var call struct {
						Method string `json:"method"`
					}
					if r.URL.Path == "/rpc" {
						_ = json.NewDecoder(r.Body).Decode(&call)
					}
					w.Header().Set("Content-Type", "application/json")
					switch {
					case r.URL.Path == "/shelly":
						_, _ = fmt.Fprint(w, `{"type":"SHPLG-S","mac":"68C63A123456","auth":true}`)
					case call.Method == "Shelly.GetDeviceInfo":
						_, _ = fmt.Fprint(w, `{"id":1,"result":{"mac":"68C63A123456","gen":2}}`)
					case !hasLogin:
						w.Header().Set("WWW-Authenticate", `Digest qop="auth", realm="fake", nonce="1", algorithm=SHA-256`)
						w.WriteHeader(http.StatusUnauthorized)
					case r.URL.Path == "/rpc":
						_, _ = fmt.Fprint(w, `{"id":1,"result":{}}`)
					default:
						_, _ = fmt.Fprint(w, `{}`)
					}
				}))
				defer server.Close()

				service, db := setupTestService(t)
				device := &Device{
					ID: 1, Name: "plug", Type: "SHPLG-S", MAC: tc.storedMAC,
					IP:       strings.TrimPrefix(server.URL, "http://"),
					Settings: fmt.Sprintf(`{"gen":%d,"auth_user":"admin","auth_pass":"made-up"}`, gen),
				}
				require.NoError(t, db.Create(device).Error)

				client, err := NewScheduler(db, service, service.logger).clientFor(device.ID)
				if err == nil {
					_, err = client.GetStatus(context.Background())
				}

				mu.Lock()
				defer mu.Unlock()
				if tc.wantLogin {
					require.NoError(t, err)
					require.NotZero(t, logins, "the stored device received no login")
					return
				}
				require.ErrorIs(t, err, ErrDeviceIdentity)
				require.Zero(t, logins, "a device that was not shown to be the stored one received a login")
			})
		}
	}
}
