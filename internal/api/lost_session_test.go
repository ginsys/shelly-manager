package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

// The template is read at each poll: a value that is lost while a session runs stops the next
// hand-out, and the session ends with the sentence.
func TestSession_AValueLostWhileItRuns(t *testing.T) {
	b := newSessionHarness(t, nil)
	headers := map[string]string{"Content-Type": "application/json", "User-Agent": "made-up-agent", "X-API-Key": "agent-secret"}
	agent := func(method, path, body string, want int) string {
		t.Helper()
		w := call(b.router, method, "/api/v1/provisioner/agents/"+path, body, headers)
		require.Equal(t, want, w.Code, w.Body.String())
		return w.Body.String()
	}
	out := agent(http.MethodPost, "register",
		`{"id":"agent-1","hostname":"h","capabilities":["report-device-first","provisioning-session"]}`, http.StatusCreated)
	var registered struct {
		Data struct {
			Token string `json:"agent_token"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &registered))
	headers["X-Agent-Token"] = registered.Data.Token
	id := b.adminTemplate("all", "global", wifiConfig)
	status, out := b.admin(http.MethodPost, sessionRoute, `{"templateId":`+id+`}`)
	require.Equal(t, http.StatusCreated, status, out)
	agent(http.MethodGet, "agent-1/tasks", "", http.StatusOK)
	agent(http.MethodPost, "agent-1/session-scan", `{"devices":[{"network":"shelly1-AABBCC"}],"wifi_seen":true}`, http.StatusOK)

	require.NoError(t, b.h.DB.GetDB().Exec("UPDATE config_templates SET config = ? WHERE id = ?",
		`{"wifi":{"ssid":"HomeNet","password":"enc:lost"}}`, id).Error)

	assert.Contains(t, agent(http.MethodGet, "agent-1/tasks", "", http.StatusOK), `"count":0`, "no task goes out")
	_, out = b.admin(http.MethodGet, sessionRoute, "")
	assert.Contains(t, out, `"endReason":"Wi-Fi password: This password was lost with the old key. Type it again."`)
}

// The read after the join tries the login of the base template, whatever template the session has. A
// lost one ends the start, before a device gets the Wi-Fi.
func TestSessionStart_ALostBaseLogin(t *testing.T) {
	b := newSessionHarness(t, nil)
	base := b.adminTemplate("base", "global", `{"auth":{"enable":true,"user":"admin","pass":"made-up-password"}}`)
	id := b.adminTemplate("all", "global", wifiConfig)
	baseID, err := strconv.ParseUint(base, 10, 32)
	require.NoError(t, err)
	require.NoError(t, b.h.DB.GetDB().Create(&configuration.BaseTemplateMark{ID: 1, TemplateID: uint(baseID)}).Error)
	require.NoError(t, b.h.DB.GetDB().Exec("UPDATE config_templates SET config = ? WHERE id = ?",
		`{"auth":{"enable":true,"user":"admin","pass":"enc:lost"}}`, base).Error)

	code, out := b.admin(http.MethodPost, sessionRoute, `{"templateId":`+id+`}`)

	assert.Equal(t, http.StatusBadRequest, code, out)
	assert.Contains(t, out, "base template login password: This password was lost with the old key. Type it again.")
}

// ginsys/shelly-manager#1220: no session starts with a lost value to give a device, and a typed one
// takes its place.
func TestSessionStart_ALostValue(t *testing.T) {
	for name, c := range map[string]struct {
		config, want string
		typed        database.SessionChoice
	}{
		"Wi-Fi password": {`{"wifi":{"ssid":"HomeNet","password":"enc:lost"}}`,
			"Wi-Fi password: This password was lost with the old key. Type it again.",
			database.SessionChoice{WiFiPassword: "made-up-password"}},
		"login password": {`{"wifi":{"ssid":"HomeNet","password":"made-up-password"},"auth":{"enable":true,"user":"admin","pass":"enc:lost"}}`,
			"login password: This password was lost with the old key. Type it again.",
			database.SessionChoice{LoginUser: "admin", LoginPassword: "made-up-password"}},
		// What a setup sends after the join counts too: else the device changes networks first.
		"broker password": {`{"wifi":{"ssid":"HomeNet","password":"made-up-password"},"mqtt":{"enable":true,"server":"broker.example","port":1883,"user":"made-up-user","pass":"enc:lost"}}`,
			"mqtt.pass: This password was lost with the old key. Type it again.",
			database.SessionChoice{}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newSessionHarness(t, nil)
			id := b.adminTemplate("all", "global", c.config)

			code, out := b.admin(http.MethodPost, sessionRoute, `{"templateId":`+id+`}`)

			assert.Equal(t, http.StatusBadRequest, code, out)
			assert.Contains(t, out, c.want)
			assert.NotContains(t, out, "enc:")

			if c.typed == (database.SessionChoice{}) {
				return
			}
			// What a person types for one device takes its place.
			templateID, err := strconv.ParseUint(id, 10, 32)
			require.NoError(t, err)
			template, err := b.h.sessionTemplate(uint(templateID), c.typed)
			require.NoError(t, err)
			assert.Empty(t, template.Refusal)
		})
	}
}
