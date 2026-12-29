package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
	"github.com/ginsys/shelly-manager/internal/database"
)

// keylessRouter is the production router of an installation with security.admin_auth "none".
func keylessRouter(t *testing.T, origins ...string) (*mux.Router, *Handler) {
	t.Helper()
	h, logger := guardWalkHandler(t, "", "agent-secret")
	h.SetNoAdminAuth(true)
	t.Setenv(testModeEnv, "")
	sec := middleware.DefaultSecurityConfig()
	sec.NoAdminAuth = true
	sec.CORSAllowedOrigins = origins
	return SetupRoutesWithSecurity(h, logger, sec, middleware.DefaultValidationConfig()), h
}

// Every route of the Wi-Fi agent answers 403 and gives no password, with the agent key too.
func TestNoAdminAuth_AgentRoutesAreClosed(t *testing.T) {
	r, _ := keylessRouter(t)
	seen := 0
	require.NoError(t, r.Walk(func(route *mux.Route, _ *mux.Router, _ []*mux.Route) error {
		path, err := route.GetPathTemplate()
		methods, methodsErr := route.GetMethods()
		if err != nil || methodsErr != nil ||
			!strings.HasPrefix(path, "/api/v1/provisioner/") && !strings.HasPrefix(path, "/api/v1/provisioning/") {
			return nil
		}
		path = strings.NewReplacer("{id:(?s).+}", "a1", "{id}", "a1").Replace(path)
		for _, method := range methods {
			seen++
			body := ""
			if method == "POST" || method == "PUT" {
				body = `{}`
			}
			w := call(r, method, path, body, keyHeader("agent-secret"))
			assert.Equal(t, http.StatusForbidden, w.Code, "%s %s: %s", method, path, w.Body.String())
			assert.Contains(t, w.Body.String(), "security.admin_auth", "%s %s", method, path)
			assert.NotContains(t, w.Body.String(), "password", "%s %s", method, path)
		}
		return nil
	}))
	assert.Equal(t, 27, seen, "agent routes")
}

func TestNoAdminAuth_AdminRoutesAnswerWithoutAKey(t *testing.T) {
	r, h := keylessRouter(t)

	w := call(r, "GET", "/api/v1/devices", "", nil)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = call(r, "GET", "/api/v1/version", "", nil)
	assert.Contains(t, w.Body.String(), `"admin_auth":"none"`)

	// Nobody sets a key over the network on a server that has none.
	w = call(r, "POST", "/api/v1/admin/rotate-admin-key", `{"new_key":"mine"}`, nil)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "security.admin_auth")
	assert.Empty(t, h.AdminAPIKey())
}

// A change asked for by another website is refused; the server's own page, a listed origin and a
// script are not.
func TestNoAdminAuth_CrossOrigin(t *testing.T) {
	const listed = "https://ui.example.org"
	r, _ := keylessRouter(t, listed)
	for name, c := range map[string]struct {
		header map[string]string
		want   bool
	}{
		"script":                           {want: true},
		"own page":                         {header: map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://example.com"}, want: true},
		"typed address":                    {header: map[string]string{"Sec-Fetch-Site": "none"}, want: true},
		"own page over plain http":         {header: map[string]string{"Origin": "http://example.com"}, want: true},
		"listed origin":                    {header: map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": listed}, want: true},
		"another website":                  {header: map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example.net"}},
		"a page of the same domain":        {header: map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "https://other.example.com"}},
		"another website over plain http":  {header: map[string]string{"Origin": "http://evil.example.net"}},
		"a proxy that replaced the Host":   {header: map[string]string{"Origin": "http://shelly.example.org"}},
		"cross-site without an Origin":     {header: map[string]string{"Sec-Fetch-Site": "cross-site"}},
		"a sandboxed page over plain http": {header: map[string]string{"Origin": "null"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := call(r, "DELETE", "/api/v1/devices/4711", "", c.header)
			if c.want {
				assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
				return
			}
			assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "security.cors.allowed_origins")
			assert.Contains(t, w.Body.String(), "Host")
		})
	}
}

// Some GET routes make a device act, so another website's GET under /api/v1 is refused too. The page's
// own addresses, /version and the metrics address stay reachable from a link.
func TestNoAdminAuth_CrossSiteGET(t *testing.T) {
	var hits atomic.Int32
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	t.Cleanup(device.Close)
	r, h := keylessRouter(t)
	db, ok := h.DB.(*database.Manager)
	require.True(t, ok)
	added := deviceAt(t, db, strings.TrimPrefix(device.URL, "http://"), "A4:CF:12:34:56:78")
	status := "/api/v1/devices/" + strconv.Itoa(int(added.ID)) + "/status"
	foreign := map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate"}

	w := call(r, "GET", status, "", foreign)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Zero(t, hits.Load(), "the device was contacted")
	call(r, "GET", status, "", map[string]string{"Sec-Fetch-Site": "same-origin"})
	assert.NotZero(t, hits.Load(), "the own page reaches the device")

	for _, path := range []string{"/", "/devices", "/version", "/healthz", "/api/v1/version", "/api/v1/metrics/prometheus"} {
		w = call(r, "GET", path, "", foreign)
		assert.NotEqual(t, http.StatusForbidden, w.Code, "%s: %s", path, w.Body.String())
	}
}

func TestNoAdminAuth_NoCORSForAnotherWebsite(t *testing.T) {
	const listed = "https://ui.example.org"
	for name, origins := range map[string][]string{"empty list": nil, "listed": {listed}} {
		t.Run(name, func(t *testing.T) {
			r, _ := keylessRouter(t, origins...)
			for _, path := range []string{"/api/v1/devices", "/api/v1/version", "/no/such/path"} {
				for _, method := range []string{"GET", "OPTIONS"} {
					w := call(r, method, path, "", map[string]string{"Origin": "https://evil.example.net"})
					assert.Empty(t, w.Header().Get("Access-Control-Allow-Origin"), "%s %s", method, path)
				}
			}
		})
	}
}

// A page of the same domain can hold the sign-in cookie of a proxy, so same-site is not enough.
func TestNoAdminAuth_LiveConnectionOrigin(t *testing.T) {
	r, h := keylessRouter(t)
	url := serveLive(t, r, h.MetricsHandler)
	for origin, want := range map[string]bool{url: true, "": true, "https://evil.example.net": false, "null": false} {
		header := http.Header{}
		if origin != "" {
			header.Set("Origin", origin)
		}
		conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(url, "http")+"/metrics/ws", header)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if conn != nil {
			_ = conn.Close()
		}
		assert.Equal(t, want, err == nil, "origin %q: %v", origin, err)
	}
}

// With a key, nothing of this changes.
func TestAdminAuthKey_AnswersAsBefore(t *testing.T) {
	r, _ := managedRouter(t, managedSetup{admin: "admin-secret"})
	foreign := map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example.net", "Authorization": "Bearer admin-secret"}

	w := call(r, "DELETE", "/api/v1/devices/4711", "", foreign)
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, "*", w.Header().Get("Access-Control-Allow-Origin"))
	w = call(r, "GET", "/api/v1/provisioning/agents", "", keyHeader("admin-secret"))
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = call(r, "GET", "/api/v1/version", "", nil)
	assert.Contains(t, w.Body.String(), `"admin_auth":"key"`)
}
