package configuration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// sealedValue is a text as a reader gets it where no key opened it.
const sealedValue = "enc:v1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=="

// ginsys/shelly-manager#1220: one lost or still encrypted value among the settings, and none of
// them is sent.
func TestApplyDesiredConfig_RefusesALostSetting(t *testing.T) {
	const desired = `{"system":{"device":{"name":"tv-office"}},` +
		`"mqtt":{"enable":true,"server":"192.0.2.5:1883","user":"home","pass":"%s","id":"tv","keep_alive":60},` +
		`"wifi":{"enable":true,"ssid":"ExampleNet","password":"made-up-wifi"}}`
	for name, c := range map[string]struct{ desired, want string }{
		"a lost password": {strings.Replace(desired, "%s", seal.Lost, 1), "mqtt.pass: This password"},
		"a sealed one":    {strings.Replace(desired, "%s", sealedValue, 1), "mqtt.pass: This password"},
		"a lost address list": {`{"system":{"device":{"name":"tv-office"}},"actions":[{"name":"out_on_url",` +
			`"index":0,"secret_urls":["enc:lost"]}]}`, "actions.secret_urls: This address"},
		"a lost list as the mark alone": {`{"actions":[{"name":"out_on_url","secret_urls":"enc:lost"}]}`,
			"actions.secret_urls: This address"},
	} {
		t.Run(name, func(t *testing.T) {
			repo := newMockRepository()
			repo.devices[1] = &ServiceDevice{ID: 1, MAC: testDeviceMAC, DesiredConfig: c.desired}
			svc := NewConfigurationService(repo, nil, nil)
			dev := newFakeGen1Device()

			result, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")

			require.ErrorIs(t, err, seal.ErrGone)
			assert.Equal(t, c.want+" was lost with the old key. Type it again.", err.Error())
			assert.Nil(t, result)
			assert.Zero(t, dev.setCalls, "nothing of the send goes out")
			assert.Equal(t, c.desired, repo.devices[1].DesiredConfig, "the stored value stays")
		})
	}
}

// loginRecorder is a device that counts the requests that carry a login.
func loginRecorder(t *testing.T) (address string, logins *atomic.Int32) {
	t.Helper()
	logins = &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			logins.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"SHPLG-S","mac":"68C63A654321","auth":true,"fw":"1.14.0"}`))
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://"), logins
}

func TestCreateClientForDevice_RefusesALostLogin(t *testing.T) {
	for name, settings := range map[string]string{
		"lost password":   `{"gen":1,"auth_user":"admin","auth_pass":"enc:lost"}`,
		"sealed password": `{"gen":1,"auth_user":"admin","auth_pass":"` + sealedValue + `"}`,
		"lost user":       `{"gen":2,"auth_user":"enc:lost","auth_pass":"made-up"}`,
		"older form":      `{"gen":1,"auth":{"username":"admin","password":"enc:lost"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			address, logins := loginRecorder(t)
			service, db := setupTestService(t)
			device := &Device{ID: 1, Name: "plug", IP: address, MAC: "68:C6:3A:65:43:21", Settings: settings}
			require.NoError(t, db.Create(device).Error)

			client, err := service.createClientForDevice(device.ID)

			require.ErrorIs(t, err, seal.ErrGone)
			assert.Nil(t, client)
			assert.NotContains(t, err.Error(), "enc:")
			assert.Zero(t, logins.Load())
			// The scheduled check sends a person to the login of the device.
			assert.Equal(t, FailureStoredLoginRefused, failureReason(err, settings))
		})
	}
}

func TestBaseLogin_RefusesALostLogin(t *testing.T) {
	repo := newMockRepository()
	s := NewConfigurationService(repo, nil, nil)
	template := func(password string) json.RawMessage {
		return json.RawMessage(`{"auth":{"enable":true,"user":"admin","pass":"` + password + `"}}`)
	}
	stored := &ServiceConfigTemplate{Name: "made-up", Scope: ScopeGlobal, Config: template("made-up-password")}
	require.NoError(t, repo.CreateTemplate(stored))
	repo.baseTemplateID = stored.ID
	_, user, password, err := s.BaseLogin()
	require.NoError(t, err)
	require.Equal(t, "admin:made-up-password", user+":"+password)

	for _, gone := range []string{seal.Lost, sealedValue} {
		repo.templates[stored.ID].Config = template(gone)

		name, user, password, err := s.BaseLogin()

		require.ErrorIs(t, err, seal.ErrGone)
		assert.Equal(t, "base template login password: This password was lost with the old key. Type it again.", err.Error())
		assert.Empty(t, name+user+password)
	}
}
