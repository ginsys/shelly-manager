package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/database"
)

// ginsys/shelly-manager#1121: what keeps a session from starting.

const sessionRoute = "/api/v1/provisioning/session"

const wifiConfig = `{"wifi":{"ssid":"HomeNet","password":"made-up-password"}}`

// newSessionHarness is a server that can run a session, unless setup takes that away.
func newSessionHarness(t *testing.T, setup func(*Handler)) *baseHarness {
	t.Helper()
	handler, cleanup := setupTemplateScopeHandler(t)
	t.Cleanup(cleanup)
	handler.SetAdminAPIKey("admin-secret")
	handler.SetAgentAPIKey("agent-secret")
	if setup != nil {
		setup(handler)
	}
	return &baseHarness{t: t, h: handler, router: SetupRoutes(handler)}
}

// admin is b.call with the admin key.
func (b *baseHarness) admin(method, path, body string) (int, string) {
	header := map[string]string{"Content-Type": "application/json", "User-Agent": "made-up-client"}
	if key := b.h.AdminAPIKey(); key != "" {
		header["Authorization"] = "Bearer " + key
	}
	w := call(b.router, method, path, body, header)
	return w.Code, w.Body.String()
}

func (b *baseHarness) adminTemplate(name, scope, config string) string {
	b.t.Helper()
	extra := ""
	if scope == "device_type" {
		extra = `,"device_type":"SHSW-1"`
	}
	code, out := b.admin(http.MethodPost, templatesPath,
		`{"name":"`+name+`","scope":"`+scope+`"`+extra+`,"config":`+config+`}`)
	require.Equal(b.t, http.StatusCreated, code, out)
	var created struct {
		Data struct {
			Template struct {
				ID uint `json:"id"`
			} `json:"template"`
		} `json:"data"`
	}
	require.NoError(b.t, json.Unmarshal([]byte(out), &created))
	return strconv.Itoa(int(created.Data.Template.ID))
}

func TestSessionStart_Refusals(t *testing.T) {
	servers := map[string]struct {
		setup func(*Handler)
		want  string
	}{
		"no agent key": {func(h *Handler) { h.SetAgentAPIKey("") }, "This server has no agent key."},
		"admin_auth none without an agent port": {func(h *Handler) {
			h.SetAdminAPIKey("")
			h.SetNoAdminAuth(true)
		}, "No agent can reach this server: set server.agent_port."},
		"no admin key set": {func(h *Handler) { h.SetAdminAPIKey("") }, "This server has no admin key."},
	}
	for name, c := range servers {
		t.Run(name, func(t *testing.T) {
			b := newSessionHarness(t, c.setup)
			code, out := b.admin(http.MethodPost, sessionRoute, "")
			assert.Equal(t, http.StatusBadRequest, code, out)
			assert.Contains(t, out, c.want)
		})
	}

	t.Run("admin_auth none with an agent port starts", func(t *testing.T) {
		b := newSessionHarness(t, func(h *Handler) {
			h.SetAdminAPIKey("")
			h.SetNoAdminAuth(true)
			h.SetAgentPort(8081)
		})
		code, out := b.admin(http.MethodPost, sessionRoute,
			`{"templateId":`+b.adminTemplate("all", "global", wifiConfig)+`}`)
		assert.Equal(t, http.StatusCreated, code, out)
	})

	t.Run("the template", func(t *testing.T) {
		b := newSessionHarness(t, nil)
		refused := func(body, want string) {
			t.Helper()
			code, out := b.admin(http.MethodPost, sessionRoute, body)
			assert.Equal(t, http.StatusBadRequest, code, out)
			assert.Contains(t, out, want)
		}
		refused("", "No base template is marked: choose a template.")
		refused(`{"templateId":4711}`, "There is no such template.")
		refused(`{"templateId":`+b.adminTemplate("one", "device_type", wifiConfig)+`}`, "It is made for one model.")
		refused(`{"templateId":`+b.adminTemplate("quiet", "global", `{"cloud":{"enable":false}}`)+`}`,
			"The template has no Wi-Fi name and password.")
		refused(`{"templateId":`+b.adminTemplate("short", "global", `{"wifi":{"ssid":"HomeNet","password":"short"}}`)+`}`,
			"The Wi-Fi password of the template must be 8 to 63 characters long.")
		// A template counts the characters of a name, and a network counts its bytes.
		refused(`{"templateId":`+b.adminTemplate("long", "global",
			`{"wifi":{"ssid":"`+strings.Repeat("é", 17)+`","password":"made-up-password"}}`)+`}`,
			"The Wi-Fi network name of the template must be 1 to 32 bytes long.")

		base := b.adminTemplate("all", "global", wifiConfig)
		code, out := b.admin(http.MethodPut, templatesPath+"/"+base+"/base", "")
		require.Equal(t, http.StatusOK, code, out)
		code, out = b.admin(http.MethodPost, sessionRoute, "")
		require.Equal(t, http.StatusCreated, code, out)
		assert.Contains(t, out, `"templateName":"all"`)
		// This server searches for nothing by itself, and says so while a session runs (ginsys/shelly-manager#1122).
		assert.Contains(t, out, `"warnings":["No approved agent is online.","This server does not search by itself`)
		assert.NotContains(t, out, "made-up-password")

		code, out = b.admin(http.MethodPost, sessionRoute, "")
		assert.Equal(t, http.StatusConflict, code, out)
		assert.Contains(t, out, "A session is running already.")
		code, out = b.admin(http.MethodPost, sessionRoute+"/devices/1/set-up-again", "")
		assert.Equal(t, http.StatusConflict, code, out)
		code, out = b.admin(http.MethodPost, sessionRoute+"/stop", "")
		require.Equal(t, http.StatusOK, code, out)
		assert.Contains(t, out, `"endReason":"Stopped"`)
		code, out = b.admin(http.MethodPost, sessionRoute+"/stop", "")
		assert.Equal(t, http.StatusConflict, code, out)
		assert.Contains(t, out, "No session is running.")
	})
}

// The agent does not report a name with a space at an end, so its scans say nothing about one.
func TestSessionWarnings_AWiFiNameWithASpaceAtAnEnd(t *testing.T) {
	b := newSessionHarness(t, nil)
	session := &database.ProvisioningSession{WiFiName: "HomeNet", WiFiMissed: wifiMissesToWarn}
	const missed = "The agent does not see the Wi-Fi of the template. A hidden network is not seen either."
	assert.Contains(t, b.h.sessionWarnings(context.Background(), session, time.Now()), missed)
	session.WiFiName = "HomeNet "
	assert.NotContains(t, b.h.sessionWarnings(context.Background(), session, time.Now()), missed)
}

// A server on the same database that has no agent key asks no token of a poll, so its poll gets no session work.
func TestSession_AServerThatCannotRunItHandsOutNoWork(t *testing.T) {
	b := newSessionHarness(t, nil)
	w := call(b.router, http.MethodPost, "/api/v1/provisioner/agents/register",
		`{"id":"agent-1","hostname":"h","capabilities":["report-device-first","provisioning-session"]}`,
		map[string]string{"Content-Type": "application/json", "User-Agent": "made-up-agent", "X-API-Key": "agent-secret"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var registered struct {
		Data struct {
			Token string `json:"agent_token"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &registered))
	status, out := b.admin(http.MethodPost, sessionRoute,
		`{"templateId":`+b.adminTemplate("all", "global", wifiConfig)+`}`)
	require.Equal(t, http.StatusCreated, status, out)

	poll := func(key string) string {
		t.Helper()
		w := call(b.router, http.MethodGet, "/api/v1/provisioner/agents/agent-1/tasks", "",
			map[string]string{"User-Agent": "made-up-agent", "X-API-Key": key, "X-Agent-Token": registered.Data.Token})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w.Body.String()
	}
	assert.Contains(t, poll("agent-secret"), `"scan":true`, "control")
	b.h.SetAgentAPIKey("")
	assert.NotContains(t, poll("admin-secret"), `"session"`)
}

func TestSession_ItsTaskIsNotSetBackToPending(t *testing.T) {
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
	status, out := b.admin(http.MethodPost, sessionRoute, `{"templateId":`+b.adminTemplate("all", "global", wifiConfig)+`}`)
	require.Equal(t, http.StatusCreated, status, out)
	agent(http.MethodGet, "agent-1/tasks", "", http.StatusOK)
	agent(http.MethodPost, "agent-1/session-scan", `{"devices":[{"network":"shelly1-AABBCC"}],"wifi_seen":true}`, http.StatusOK)
	var polled struct {
		Data struct {
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(agent(http.MethodGet, "agent-1/tasks", "", http.StatusOK)), &polled))
	require.Len(t, polled.Data.Tasks, 1)

	status, out = b.admin(http.MethodPut, "/api/v1/provisioner/tasks/"+polled.Data.Tasks[0].ID+"/status",
		`{"status":"pending"}`)

	assert.Equal(t, http.StatusConflict, status, out)
	assert.Contains(t, out, "set the device up again from the session")
}

// The page asks before it offers a start: what keeps every session away, and what is wrong with the agents.
func TestSession_SaysWhatKeepsItFromStarting(t *testing.T) {
	read := func(b *baseHarness) string {
		t.Helper()
		code, out := b.admin(http.MethodGet, sessionRoute, "")
		require.Equal(t, http.StatusOK, code, out)
		return out
	}
	register := func(b *baseHarness, id, capabilities string) {
		t.Helper()
		w := call(b.router, http.MethodPost, "/api/v1/provisioner/agents/register",
			`{"id":"`+id+`","hostname":"h","capabilities":[`+capabilities+`]}`,
			map[string]string{"Content-Type": "application/json", "User-Agent": "made-up-agent", "X-API-Key": "agent-secret"})
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	}

	out := read(newSessionHarness(t, func(h *Handler) { h.SetAgentAPIKey("") }))
	assert.Contains(t, out, `"cannotStart":"This server has no agent key."`)
	assert.Contains(t, out, `"session":null`)

	b := newSessionHarness(t, nil)
	out = read(b)
	assert.Contains(t, out, `"agentWarning":"No approved agent is online."`)
	assert.NotContains(t, out, "cannotStart")

	register(b, "agent-1", `"report-device-first"`)
	assert.Contains(t, read(b), `"agentWarning":"The agent needs an update before it can run a session."`)
	register(b, "agent-2", `"report-device-first","provisioning-session"`)
	assert.NotContains(t, read(b), "agentWarning")

	b = newSessionHarness(t, nil)
	code, out := b.admin(http.MethodPost, sessionRoute, `{"templateId":`+b.adminTemplate("all", "global", wifiConfig)+`}`)
	require.Equal(t, http.StatusCreated, code, out)
	assert.NotContains(t, out, "agentWarning", "a running session carries it in its warnings")
}

// A base template that holds a login is the normal case: a session starts with it and keeps running. The server
// here has the real service and its login part, as a started server has. No login is sent to the device yet.
func TestSession_ATemplateWithALoginRuns(t *testing.T) {
	b := newSessionHarness(t, nil)
	base := b.adminTemplate("all", "global",
		`{"wifi":{"ssid":"HomeNet","password":"made-up-password"},"auth":{"enable":true,"user":"admin","pass":"made-up-login"}}`)
	code, out := b.admin(http.MethodPut, templatesPath+"/"+base+"/base", "")
	require.Equal(t, http.StatusOK, code, out)

	code, out = b.admin(http.MethodPost, sessionRoute, "")
	require.Equal(t, http.StatusCreated, code, out)
	assert.Contains(t, out, `"loginSet":true`)

	headers := map[string]string{"Content-Type": "application/json", "User-Agent": "made-up-agent", "X-API-Key": "agent-secret"}
	agent := func(method, path, body string, want int) string {
		t.Helper()
		w := call(b.router, method, "/api/v1/provisioner/agents/"+path, body, headers)
		require.Equal(t, want, w.Code, w.Body.String())
		return w.Body.String()
	}
	out = agent(http.MethodPost, "register",
		`{"id":"agent-1","hostname":"h","capabilities":["report-device-first","provisioning-session"]}`, http.StatusCreated)
	var registered struct {
		Data struct {
			Token string `json:"agent_token"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &registered))
	headers["X-Agent-Token"] = registered.Data.Token

	assert.Contains(t, agent(http.MethodGet, "agent-1/tasks", "", http.StatusOK), `"scan":true`)
	agent(http.MethodPost, "agent-1/session-scan", `{"devices":[{"network":"shelly1-AABBCC"}],"wifi_seen":true}`,
		http.StatusOK)
	out = agent(http.MethodGet, "agent-1/tasks", "", http.StatusOK)
	assert.Contains(t, out, `"device_ssid":"shelly1-AABBCC"`)
	assert.Contains(t, out, "made-up-password")
	assert.NotContains(t, out, "made-up-login")

	code, out = b.admin(http.MethodGet, sessionRoute, "")
	require.Equal(t, http.StatusOK, code, out)
	assert.Contains(t, out, `"running":true`)
}

// A scan report without the agent's own current token says so, also with the admin key.
func TestSession_AScanReportNeedsTheAgentsOwnToken(t *testing.T) {
	b := newSessionHarness(t, nil)
	w := call(b.router, http.MethodPost, "/api/v1/provisioner/agents/register",
		`{"id":"agent-1","hostname":"h","capabilities":["report-device-first","provisioning-session"]}`,
		map[string]string{"Content-Type": "application/json", "User-Agent": "made-up-agent", "X-API-Key": "agent-secret"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	w = call(b.router, http.MethodPost, "/api/v1/provisioner/agents/agent-1/session-scan", `{"devices":[]}`,
		map[string]string{"Content-Type": "application/json", "User-Agent": "made-up-agent",
			"Authorization": "Bearer admin-secret", "X-Agent-Token": "a-token-from-before"})

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "This report needs the agent's own current token.")
}

// The page reads the session again and again, so its routes have a limit of their own and a press still works.
func TestSession_TheLimitsLetThePageRead(t *testing.T) {
	t.Setenv(testModeEnv, "")
	b := newSessionHarness(t, nil)
	code, out := b.admin(http.MethodPost, sessionRoute,
		`{"templateId":`+b.adminTemplate("all", "global", wifiConfig)+`}`)
	require.Equal(t, http.StatusCreated, code, out)

	// The start counts as one of the 600.
	for read := 1; read < 600; read++ {
		code, out = b.admin(http.MethodGet, sessionRoute, "")
		require.Equal(t, http.StatusOK, code, "read %d: %s", read, out)
	}
	code, out = b.admin(http.MethodGet, sessionRoute, "")
	require.Equal(t, http.StatusTooManyRequests, code, out)

	// Stop has its own count: two open pages use up the reads, and the session can still be stopped.
	code, out = b.admin(http.MethodPost, sessionRoute+"/stop", "")
	assert.Equal(t, http.StatusOK, code, out)
}

func TestSession_NeedsTheAdminKey(t *testing.T) {
	b := newSessionHarness(t, nil)
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, sessionRoute},
		{http.MethodPost, sessionRoute},
		{http.MethodPost, sessionRoute + "/stop"},
		{http.MethodPost, sessionRoute + "/devices/1/set-up-again"},
		{http.MethodPost, sessionRoute + "/devices/1/look-again"},
		{http.MethodPost, sessionRoute + "/devices/1/set-up"},
		{http.MethodPost, sessionRoute + "/devices/1/set-up-with"},
		{http.MethodPost, sessionRoute + "/devices/1/skip"},
		{http.MethodPost, sessionRoute + "/ask"},
	} {
		w := call(b.router, route.method, route.path, "", keyHeader("agent-secret"))
		assert.Equal(t, http.StatusUnauthorized, w.Code, "%s %s: %s", route.method, route.path, w.Body.String())
	}
}
