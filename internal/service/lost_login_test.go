package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// sealedValue is a text as a reader gets it where no key opened it.
const sealedValue = "enc:v1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=="

// lostFixture is a device with these settings and the pairs that reached it. The server has a login
// of its own in the configuration, which must never take the place of a lost one.
func lostFixture(t *testing.T, settings string, asks ...func(*gatedDevice)) (*ShellyService, *database.Device, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var sent []string
	gate := &gatedDevice{accept: map[string]bool{}}
	for _, ask := range asks {
		ask(gate)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, pass, ok := r.BasicAuth(); ok {
			mu.Lock()
			sent = append(sent, user+":"+pass)
			mu.Unlock()
		}
		gate.handler(w, r)
	}))
	t.Cleanup(server.Close)

	db := createTestDB(t)
	cfg := createTestConfig()
	cfg.Provisioning.AuthEnabled, cfg.Provisioning.AuthUser, cfg.Provisioning.AuthPassword = true, "admin", "configured"
	svc := NewService(db, cfg)
	device := createTestDevice(t, db, server.URL[len("http://"):])
	device.Settings = settings
	require.NoError(t, saveDevice(db, device))
	return svc, device, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), sent...)
	}
}

// ginsys/shelly-manager#1220: a lost or still encrypted login is not sent, not replaced by the
// configured one and not removed from the record.
func TestLostStoredLogin_IsNeverSent(t *testing.T) {
	for name, settings := range map[string]string{
		"lost password":   `{"gen":1,"auth_enabled":true,"auth_user":"old","auth_pass":"enc:lost"}`,
		"sealed password": `{"gen":1,"auth_enabled":true,"auth_user":"old","auth_pass":"` + sealedValue + `"}`,
		"lost user":       `{"gen":1,"auth_enabled":true,"auth_user":"enc:lost","auth_pass":"made-up"}`,
		"older form":      `{"gen":1,"auth":{"username":"old","password":"enc:lost"}}`,
		// Half a login is no reason to send another one.
		"lost password and no user": `{"gen":1,"auth_enabled":true,"auth_user":"","auth_pass":"enc:lost"}`,
		"lost user and no password": `{"gen":1,"auth_enabled":true,"auth_user":"enc:lost","auth_pass":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			// The device asks for a login and takes the typed one, so a search would try it.
			svc, device, sent := lostFixture(t, settings, func(g *gatedDevice) {
				g.gateGET, g.accept["admin"] = true, true
			})

			_, err := svc.getClientWithRetry(device, true)
			require.ErrorIs(t, err, seal.ErrGone)
			assert.NotContains(t, err.Error(), "enc:")

			_, reason, err := svc.readDeviceSettings(device.ID, []deviceLogin{{"admin", "typed"}})
			require.ErrorIs(t, err, seal.ErrGone)
			assert.Equal(t, database.ProblemStoredLoginRefused, reason)

			assert.Empty(t, sent(), "no request carries a login")
			stored, err := svc.DB.GetDevice(device.ID)
			require.NoError(t, err)
			assert.Equal(t, settings, stored.Settings, "the record stays as it is")
		})
	}
}

// A login that is switched off is not sent, so what it still holds stops nothing.
func TestLostStoredLogin_OfALoginThatIsOff(t *testing.T) {
	svc, device, sent := lostFixture(t, `{"gen":1,"auth_enabled":false,"auth_user":"old","auth_pass":"enc:lost"}`)

	_, err := svc.getClientWithRetry(device, true)

	require.NoError(t, err)
	assert.Empty(t, sent())
}

// A login that is off was not sent, so a device that refuses a request says nothing about it.
func TestLostStoredLogin_ARefusalLeavesIt(t *testing.T) {
	const settings = `{"gen":1,"auth_enabled":false,"auth_user":"old","auth_pass":"enc:lost"}`
	for name, ask := range map[string]func(*gatedDevice){
		"a refused command": func(g *gatedDevice) { g.gatePOST = true },
		"a refused read":    func(g *gatedDevice) { g.gateGET = true },
	} {
		t.Run(name, func(t *testing.T) {
			svc, device, _ := lostFixture(t, settings, ask)

			// The command fails only where the device refuses the command itself.
			_ = svc.ControlDevice(device.ID, "on", nil)

			stored, err := svc.DB.GetDevice(device.ID)
			require.NoError(t, err)
			assert.Equal(t, settings, stored.Settings)
		})
	}
}

// A settings column that is lost whole is refused with the sentence, not as a text that does not parse.
func TestLostSettings_AreRefused(t *testing.T) {
	for _, settings := range []string{"enc:lost", `"enc:lost"`, sealedValue, `"` + sealedValue + `"`} {
		svc, device, sent := lostFixture(t, settings)

		_, err := svc.getClientWithRetry(device, true)
		require.ErrorIs(t, err, seal.ErrGone, settings)
		_, _, err = svc.readDeviceSettings(device.ID, []deviceLogin{{"admin", "typed"}})
		require.ErrorIs(t, err, seal.ErrGone, settings)

		assert.Empty(t, sent())
	}
}

func TestLostStoredLogin_TheWayOut(t *testing.T) {
	for name, c := range map[string]struct {
		user, pass string
		want       []string
	}{
		"a new password": {"old", "typed-again", []string{"old:typed-again"}},
		"login off":      {"", "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			svc, device, sent := lostFixture(t, `{"gen":1,"auth_enabled":true,"auth_user":"old","auth_pass":"enc:lost"}`)

			require.NoError(t, svc.UpdateDeviceAuth(device.ID, c.user, c.pass))
			client, err := svc.getClientWithRetry(device, true)
			require.NoError(t, err)
			_, err = client.GetStatus(t.Context())
			require.NoError(t, err)

			if c.want == nil {
				assert.Empty(t, sent())
				return
			}
			assert.Subset(t, c.want, sent())
			assert.NotEmpty(t, sent())
		})
	}
}

// Discovery fills in a settings text that it cannot read. A lost one stays, or the device would
// count as one without a saved login.
func TestLostSettings_DiscoveryKeepsThem(t *testing.T) {
	// A column that is lost whole holds the mark as a JSON string.
	for _, settings := range []string{"enc:lost", `"enc:lost"`, sealedValue, `"` + sealedValue + `"`} {
		svc, device, _ := lostFixture(t, settings)

		require.NoError(t, svc.backfillDiscoverySettings(device, "SHSW-1", 1, true))

		stored, err := svc.DB.GetDevice(device.ID)
		require.NoError(t, err)
		assert.Equal(t, settings, stored.Settings)
	}
}

// A lost login of the base template is not "the base template has none": the configured login does
// not take its place, and no device is asked. Half a lost login counts too.
func TestLostBaseLogin_NoLoginIsTried(t *testing.T) {
	for _, user := range []string{"admin", ""} {
		lostBaseLogin(t, user)
	}
}

func lostBaseLogin(t *testing.T, user string) {
	t.Helper()
	svc, _, _ := lostFixture(t, `{"gen":1}`)
	templates := svc.ConfigSvc.ConfigurationSvc
	template := &configuration.ServiceConfigTemplate{
		Name: "made-up", Scope: configuration.ScopeGlobal,
		Config: json.RawMessage(`{"auth":{"enable":true,"user":"admin","pass":"made-up-password"}}`),
	}
	require.NoError(t, templates.CreateTemplate(template))
	require.NoError(t, svc.DB.GetDB().Create(&configuration.BaseTemplateMark{ID: 1, TemplateID: template.ID}).Error)
	require.NoError(t, svc.DB.GetDB().Exec("UPDATE config_templates SET config = ? WHERE id = ?",
		`{"auth":{"enable":true,"user":"`+user+`","pass":"enc:lost"}}`, template.ID).Error)

	logins, err := svc.loginsToTry("admin", "typed")

	require.ErrorIs(t, err, seal.ErrGone)
	assert.Empty(t, logins)
}
