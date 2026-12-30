package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/provisioning"
)

// The agent's own port (ginsys/shelly-manager#1128): only the agent's requests are answered there and
// nobody is the administrator; the first port refuses those.

type agentPortSetup struct {
	admin  string // empty: security.admin_auth "none"
	strict bool
	limit  int // global rate limit; 0: high enough not to be met
}

type agentPortServers struct {
	main, agent *mux.Router
	h           *Handler
	db          *database.Manager
}

// agentPortRouters is the two routers of one server, set up as the server does.
func agentPortRouters(t *testing.T, s agentPortSetup) agentPortServers {
	t.Helper()
	h, logger := guardWalkHandler(t, s.admin, idAgentKey)
	h.SetAgentPort(8081)
	h.SetNoAdminAuth(s.admin == "")
	if s.strict {
		h.SetAgentEnrolment("strict")
	}
	t.Setenv(testModeEnv, "")
	sec := middleware.DefaultSecurityConfig()
	sec.NoAdminAuth = s.admin == ""
	sec.RateLimit, sec.RateLimitByPath = 100000, nil
	if s.limit > 0 {
		sec.RateLimit = s.limit
	}
	valid := middleware.DefaultValidationConfig()
	db, ok := h.DB.(*database.Manager)
	require.True(t, ok)
	return agentPortServers{
		main:  SetupRoutesWithSecurity(h, logger, sec, valid),
		agent: SetupAgentRoutes(h, logger, sec, valid),
		h:     h,
		db:    db,
	}
}

// apAgentRow writes an agent with the token "tok-<id>".
func apAgentRow(t *testing.T, db *database.Manager, id, state string) {
	t.Helper()
	now := time.Now()
	row := database.ProvisionerAgent{
		AgentID: id, TokenHash: database.HashAgentToken("tok-" + id), Hostname: "h-" + id, Status: "online",
		LastSeen: now, RegisteredAt: now, EnrolmentState: &state,
	}
	require.NoError(t, db.GetDB().Create(&row).Error)
}

func apTaskRow(t *testing.T, db *database.Manager, taskID, agentID string) {
	t.Helper()
	require.NoError(t, db.GetDB().Create(&database.ProvisioningTask{
		TaskID: taskID, Type: "discover_devices", Status: "assigned", AgentID: agentID, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}).Error)
}

type apRequest struct{ method, path, body string }

// apAgentRequests are the requests the agent makes, as agent a1. Keyed by the route's template.
var apAgentRequests = map[string]apRequest{
	"POST /api/v1/provisioner/agents/register":                 {"POST", "/api/v1/provisioner/agents/register", `{}`},
	"GET /api/v1/provisioner/agents/{id:(?s).+}/tasks":         {"GET", "/api/v1/provisioner/agents/a1/tasks", ""},
	"PUT /api/v1/provisioner/tasks/{id}/status":                {"PUT", "/api/v1/provisioner/tasks/t1/status", `{"status":"in_progress"}`},
	"POST /api/v1/provisioner/discovered-devices":              {"POST", "/api/v1/provisioner/discovered-devices", `{"agent_id":"a1","devices":[{"mac":"A4:CF:12:00:00:01","ssid":"shellyplug-000001"}]}`},
	"GET /api/v1/provisioner/health":                           {"GET", "/api/v1/provisioner/health", ""},
	"POST /api/v1/provisioner/agents/{id:(?s).+}/session-scan": {"POST", "/api/v1/provisioner/agents/a1/session-scan", `{}`},
}

// apPageRequests are the other requests of the provisioning routes: the web page's and the administrator's.
var apPageRequests = map[string]apRequest{
	"GET /api/v1/provisioning/session":       {"GET", "/api/v1/provisioning/session", ""},
	"POST /api/v1/provisioning/session":      {"POST", "/api/v1/provisioning/session", `{}`},
	"POST /api/v1/provisioning/session/stop": {"POST", "/api/v1/provisioning/session/stop", `{}`},
	"POST /api/v1/provisioning/session/ask":  {"POST", "/api/v1/provisioning/session/ask", `{}`},
	"POST /api/v1/provisioning/session/devices/{id}/set-up": {"POST",
		"/api/v1/provisioning/session/devices/1/set-up", `{}`},
	"POST /api/v1/provisioning/session/devices/{id}/set-up-with": {"POST",
		"/api/v1/provisioning/session/devices/1/set-up-with", `{}`},
	"POST /api/v1/provisioning/session/devices/{id}/skip": {"POST",
		"/api/v1/provisioning/session/devices/1/skip", `{}`},
	"POST /api/v1/provisioning/session/devices/{id}/set-up-again": {"POST",
		"/api/v1/provisioning/session/devices/1/set-up-again", `{}`},
	"POST /api/v1/provisioning/session/devices/{id}/look-again": {"POST",
		"/api/v1/provisioning/session/devices/1/look-again", `{}`},
	"GET /api/v1/provisioning/status":                     {"GET", "/api/v1/provisioning/status", ""},
	"POST /api/v1/provisioning/provision":                 {"POST", "/api/v1/provisioning/provision", `{}`},
	"GET /api/v1/provisioning/tasks":                      {"GET", "/api/v1/provisioning/tasks", ""},
	"POST /api/v1/provisioning/tasks":                     {"POST", "/api/v1/provisioning/tasks", `{}`},
	"GET /api/v1/provisioning/tasks/{id}":                 {"GET", "/api/v1/provisioning/tasks/zz", ""},
	"POST /api/v1/provisioning/tasks/{id}/cancel":         {"POST", "/api/v1/provisioning/tasks/zz/cancel", `{}`},
	"GET /api/v1/provisioning/agents":                     {"GET", "/api/v1/provisioning/agents", ""},
	"GET /api/v1/provisioning/agents/{id:(?s).+}/status":  {"GET", "/api/v1/provisioning/agents/zz/status", ""},
	"GET /api/v1/provisioner/agents":                      {"GET", "/api/v1/provisioner/agents", ""},
	"DELETE /api/v1/provisioner/agents/{id:(?s).+}":       {"DELETE", "/api/v1/provisioner/agents/zz", ""},
	"POST /api/v1/provisioner/agents/{id:(?s).+}/approve": {"POST", "/api/v1/provisioner/agents/zz/approve", `{}`},
	"POST /api/v1/provisioner/agents/{id:(?s).+}/reject":  {"POST", "/api/v1/provisioner/agents/zz/reject", `{}`},
	"POST /api/v1/provisioner/enrolments":                 {"POST", "/api/v1/provisioner/enrolments", `{}`},
	"POST /api/v1/provisioner/tasks":                      {"POST", "/api/v1/provisioner/tasks", `{}`},
	"GET /api/v1/provisioner/tasks":                       {"GET", "/api/v1/provisioner/tasks", ""},
	"GET /api/v1/provisioner/discovered-devices":          {"GET", "/api/v1/provisioner/discovered-devices", ""},
}

// apProvisioningRoutes are the provisioning requests of a router's table.
func apProvisioningRoutes(t *testing.T, router *mux.Router) []string {
	t.Helper()
	var keys []string
	for _, r := range walkGuardRoutes(t, router) {
		if strings.HasPrefix(r.template, "/api/v1/provisioner/") || strings.HasPrefix(r.template, "/api/v1/provisioning/") {
			keys = append(keys, r.key())
		}
	}
	return keys
}

// apCredentials are what a caller can present.
func apCredentials(admin string) map[string]map[string]string {
	creds := map[string]map[string]string{
		"no key":                  nil,
		"a wrong key":             keyHeader("wrong-secret"),
		"the agent key":           idAgentHdr(""),
		"the agent's token":       idAgentHdr("tok-a1"),
		"another agent's token":   idAgentHdr("tok-b1"),
		"a token without the key": {agentTokenHeader: "tok-a1"},
	}
	if admin != "" {
		creds["the admin key"] = keyHeader(admin)
	}
	return creds
}

// apAgentWant is the status of an agent request on the agent's port. In strict mode a keyless register is 403
// for a caller with the key; register with a public key is what the real client test does.
func apAgentWant(route, credential string) int {
	switch credential {
	case "no key", "a wrong key", "the admin key", "a token without the key":
		return http.StatusUnauthorized
	}
	switch {
	case strings.HasSuffix(route, "/register"):
		return http.StatusBadRequest // past the guard: the empty body is refused
	case strings.HasSuffix(route, "/health"):
		return http.StatusOK
	case credential == "the agent key":
		return http.StatusUnauthorized // no token
	case credential == "another agent's token":
		return http.StatusForbidden
	default:
		return http.StatusOK
	}
}

func TestAgentPort_EveryProvisioningRequestOnBothPorts(t *testing.T) {
	for mode, admin := range map[string]string{"with an admin key": idAdminKey, "with admin_auth none": ""} {
		t.Run(mode, func(t *testing.T) {
			s := agentPortRouters(t, agentPortSetup{admin: admin, strict: true})
			apAgentRow(t, s.db, "a1", database.EnrolmentApproved)
			apAgentRow(t, s.db, "b1", database.EnrolmentApproved)
			apTaskRow(t, s.db, "t1", "a1")

			var agents []string
			for key := range apAgentRequests {
				agents = append(agents, key)
			}
			assert.ElementsMatch(t, agents, apProvisioningRoutes(t, s.agent), "the agent's port has these routes and no other")
			all := apProvisioningRoutes(t, s.main)
			assert.Len(t, all, len(apAgentRequests)+len(apPageRequests))

			for _, route := range all {
				req, agents := apAgentRequests[route]
				if !agents {
					var listed bool
					req, listed = apPageRequests[route]
					require.True(t, listed, "%s is a new provisioning request: say here on which port it is answered", route)
				}
				for credential, header := range apCredentials(admin) {
					onAgent := call(s.agent, req.method, req.path, req.body, header)
					onMain := call(s.main, req.method, req.path, req.body, header)
					if !agents {
						assert.Equal(t, http.StatusNotFound, onAgent.Code, "agent port: %s with %s", route, credential)
						switch {
						case admin != "" && credential != "the admin key":
							assert.Equal(t, http.StatusUnauthorized, onMain.Code, "first port: %s with %s", route, credential)
						default: // the administrator: reached
							assert.NotContains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, onMain.Code, "first port: %s with %s: %s", route, credential, onMain.Body.String())
						}
						continue
					}
					assert.Equal(t, apAgentWant(route, credential), onAgent.Code, "agent port: %s with %s: %s", route, credential, onAgent.Body.String())
					// A change with no credential at all keeps the answer every route gives.
					if admin != "" && isMutatingMethod(req.method) && header["Authorization"] == "" {
						assert.Equal(t, http.StatusUnauthorized, onMain.Code, "first port: %s with %s", route, credential)
						continue
					}
					assert.Equal(t, http.StatusForbidden, onMain.Code, "first port: %s with %s", route, credential)
					assert.Contains(t, onMain.Body.String(), "server.agent_port", "first port: %s with %s", route, credential)
				}
			}
		})
	}
}

// The admin key beside the agent key passes the port's door, so here each handler's own decision is what answers:
// one that takes the admin key for the administrator acts without the agent's token.
func TestAgentPort_NoHandlerTakesTheAdminKey(t *testing.T) {
	s := agentPortRouters(t, agentPortSetup{admin: idAdminKey})
	apAgentRow(t, s.db, "a1", database.EnrolmentLegacy)
	apAgentRow(t, s.db, "b1", database.EnrolmentLegacy)
	apTaskRow(t, s.db, "t1", "a1")

	both := map[string]string{"Authorization": "Bearer " + idAdminKey, "X-API-Key": idAgentKey}
	for _, c := range []struct {
		route string
		body  string
		want  int
	}{
		// a1 is online: only the holder of its token, or the administrator, may register its id again.
		{"POST /api/v1/provisioner/agents/register", `{"id":"a1","hostname":"other"}`, http.StatusConflict},
		{"GET /api/v1/provisioner/agents/{id:(?s).+}/tasks", "", http.StatusUnauthorized},
		{"PUT /api/v1/provisioner/tasks/{id}/status", apAgentRequests["PUT /api/v1/provisioner/tasks/{id}/status"].body, http.StatusUnauthorized},
		{"POST /api/v1/provisioner/discovered-devices", apAgentRequests["POST /api/v1/provisioner/discovered-devices"].body, http.StatusUnauthorized},
	} {
		req := apAgentRequests[c.route]
		w := call(s.agent, req.method, req.path, c.body, both)
		assert.Equal(t, c.want, w.Code, "%s: %s", c.route, w.Body.String())
	}
	// The fifth, health, acts for nobody: its door is all it has.
	w := call(s.agent, "GET", "/api/v1/provisioner/health", "", keyHeader(idAdminKey))
	assert.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
}

func TestAgentPort_AnswersNothingElse(t *testing.T) {
	for mode, admin := range map[string]string{"with an admin key": idAdminKey, "with admin_auth none": ""} {
		t.Run(mode, func(t *testing.T) {
			s := agentPortRouters(t, agentPortSetup{admin: admin, strict: true})
			apAgentRow(t, s.db, "p1", database.EnrolmentPending)
			header := keyHeader(idAdminKey)
			for _, req := range []apRequest{
				{method: "GET", path: "/"}, {method: "GET", path: "/version"}, {method: "GET", path: "/healthz"},
				{method: "GET", path: "/livez"}, {method: "GET", path: "/readyz"}, {method: "GET", path: "/metrics/ws"},
				{method: "GET", path: "/app-config.js"}, {method: "GET", path: "/api/v1/version"},
				{method: "GET", path: "/api/v1/devices"}, {method: "GET", path: "/api/v1/metrics/prometheus"},
				{"POST", "/api/v1/admin/rotate-admin-key", `{"new_key":"mine"}`},
				{"POST", "/api/v1/provisioner/agents/p1/approve", `{}`},
				{method: "GET", path: "/api/v1/provisioner/discovered-devices"},
				{method: "DELETE", path: "/api/v1/provisioner/agents/register"},
				{method: "OPTIONS", path: "/api/v1/provisioner/health"},
				// Not redirected to the tidy form either.
				{method: "GET", path: "/unused//path"}, {method: "GET", path: "/api/v1//provisioner/health"},
			} {
				w := call(s.agent, req.method, req.path, req.body, header)
				assert.Equal(t, http.StatusNotFound, w.Code, "%s %s: %s", req.method, req.path, w.Body.String())
			}
			var row database.ProvisionerAgent
			require.NoError(t, s.db.GetDB().Where("agent_id = ?", "p1").First(&row).Error)
			assert.Equal(t, database.EnrolmentPending, row.State(), "nothing approves on the agent's port")
		})
	}
}

// Without an admin key the provisioning pages open on the first port, behind the check against other websites.
func TestAgentPort_NoAdminAuth_OtherWebsitesStayRefused(t *testing.T) {
	s := agentPortRouters(t, agentPortSetup{strict: true})
	body := `{"fingerprint":"0000-0000"}`
	for _, path := range []string{"/api/v1/provisioner/enrolments", "/api/v1/provisioning/tasks"} {
		w := call(s.main, "POST", path, body, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example.net"})
		assert.Equal(t, http.StatusForbidden, w.Code, "%s: %s", path, w.Body.String())
		assert.Contains(t, w.Body.String(), "security.cors.allowed_origins", path)
		w = call(s.main, "POST", path, body, map[string]string{"Sec-Fetch-Site": "same-origin"})
		assert.Equal(t, http.StatusBadRequest, w.Code, "%s: %s", path, w.Body.String())
	}
	// The key rotation stays closed.
	w := call(s.main, "POST", "/api/v1/admin/rotate-admin-key", `{"new_key":"mine"}`, nil)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

func TestAgentPort_VersionSaysWhetherProvisioningIsOpen(t *testing.T) {
	for name, c := range map[string]struct {
		admin string
		port  int
		want  string
	}{
		"key":             {admin: idAdminKey, want: `"provisioning_open":true`},
		"none":            {want: `"provisioning_open":false`},
		"none and a port": {port: 8081, want: `"provisioning_open":true`},
	} {
		s := agentPortRouters(t, agentPortSetup{admin: c.admin})
		s.h.SetAgentPort(c.port)
		w := call(s.main, "GET", "/api/v1/version", "", nil)
		assert.Contains(t, w.Body.String(), c.want, name)
	}
}

// The start refuses an agent key equal to the admin key; a rotation may not make them equal afterwards.
func TestAgentPort_RotationRefusesTheAgentKey(t *testing.T) {
	s := agentPortRouters(t, agentPortSetup{admin: idAdminKey})
	w := call(s.main, "POST", "/api/v1/admin/rotate-admin-key", `{"new_key":"`+idAgentKey+`"}`, idAdminHdr())
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "security.agent_api_key")
	assert.NotContains(t, w.Body.String(), idAgentKey)
	assert.Equal(t, idAdminKey, s.h.AdminAPIKey())
}

func TestAgentPort_KeepsTheProtectionsOfTheFirstPort(t *testing.T) {
	s := agentPortRouters(t, agentPortSetup{limit: 2, strict: true})
	w := call(s.agent, "POST", "/api/v1/provisioner/agents/register", `{"id":"`+strings.Repeat("x", 11<<20)+`"}`, idAgentHdr(""))
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code, "body limit")
	w = call(s.agent, "GET", "/api/v1/provisioner/health", "", idAgentHdr(""))
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"), "security headers")
	assert.Empty(t, w.Header().Get("Access-Control-Allow-Origin"), "no other website")
	w = call(s.agent, "GET", "/api/v1/provisioner/health", "", idAgentHdr(""))
	assert.Equal(t, http.StatusTooManyRequests, w.Code, "rate limit")
}

// A request with no credential is refused before its body is read, so a body that is no JSON changes nothing.
func TestAgentPort_RefusesAKeylessRequestBeforeItsBody(t *testing.T) {
	for mode, admin := range map[string]string{"with an admin key": idAdminKey, "with admin_auth none": ""} {
		s := agentPortRouters(t, agentPortSetup{admin: admin, strict: true})
		w := call(s.agent, "POST", "/api/v1/provisioner/agents/register", `{not json`, nil)
		assert.Equal(t, http.StatusUnauthorized, w.Code, "%s: %s", mode, w.Body.String())
		// Every request there needs a key, a GET too.
		w = call(s.agent, "GET", "/api/v1/provisioner/health", `{not json`, nil)
		assert.Equal(t, http.StatusUnauthorized, w.Code, "%s: %s", mode, w.Body.String())
	}
}

// The shipped client needs only another address.
func TestAgentPort_TheRealAgentWorksThere(t *testing.T) {
	s := agentPortRouters(t, agentPortSetup{strict: true})
	mainSrv, agentSrv := httptest.NewServer(s.main), httptest.NewServer(s.agent)
	t.Cleanup(mainSrv.Close)
	t.Cleanup(agentSrv.Close)

	client, key := keyedAgentClient(t, agentSrv.URL, true)
	require.NoError(t, client.TestConnectivity())
	var notEnrolled *provisioning.NotEnrolledError
	require.ErrorAs(t, client.RegisterAgent("host-1", nil, nil), &notEnrolled)
	code, _, body := admCall(t, mainSrv, "POST", "/api/v1/provisioner/agents/"+key.ID()+"/approve", "", nil)
	require.Equal(t, http.StatusOK, code, body)
	require.NoError(t, client.RegisterAgent("host-1", nil, nil))

	code, body = idCall(t, mainSrv, "POST", "/api/v1/provisioner/tasks", `{"type":"discover_devices","agent_id":"`+key.ID()+`"}`, nil)
	require.Equal(t, http.StatusCreated, code, body)
	tasks, err := client.PollTasks()
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	require.NoError(t, client.UpdateTaskStatus(tasks[0].ID, "in_progress", nil, ""))
	require.NoError(t, client.ReportDiscoveredDevices(tasks[0].ID, []*provisioning.DiscoveredDevice{
		{MAC: "A4:CF:12:00:00:01", SSID: "shellyplug-000001", Discovered: time.Now()},
	}))

	// The old address says where to go.
	old, _ := keyedAgentClient(t, mainSrv.URL, true)
	err = old.RegisterAgent("host-1", nil, nil)
	var httpErr *provisioning.HTTPError
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, http.StatusForbidden, httpErr.StatusCode)
}
