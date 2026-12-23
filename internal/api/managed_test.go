package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/api/middleware"
)

type managedSetup struct {
	managed                  bool
	admin, agent, metricsKey string
	origins                  []string
	testRouter               bool
}

// managedRouter is the production router, or the test-mode one, set up as the server does.
func managedRouter(t *testing.T, s managedSetup) (*mux.Router, *Handler) {
	t.Helper()
	h, logger := guardWalkHandler(t, s.admin, s.agent)
	h.SetManagedDeployment(s.managed)
	h.SetMetricsAPIKey(s.metricsKey)
	if s.testRouter {
		return SetupTestModeRoutes(h, logger), h
	}
	// `make test` sets test mode, which would hand back the permissive router here.
	t.Setenv(testModeEnv, "")
	sec := middleware.DefaultSecurityConfig()
	sec.ManagedDeployment = s.managed
	sec.CORSAllowedOrigins = s.origins
	return SetupRoutesWithSecurity(h, logger, sec, middleware.DefaultValidationConfig()), h
}

// call sends one request as a browser does and returns the answer.
func call(r http.Handler, method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("User-Agent", "Mozilla/5.0")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func keyHeader(key string) map[string]string {
	if key == "" {
		return nil
	}
	return map[string]string{"Authorization": "Bearer " + key}
}

func TestManagedDeployment_RefusesRuntimeChanges(t *testing.T) {
	r, h := managedRouter(t, managedSetup{managed: true, admin: "admin-secret"})
	service := h.MetricsHandler
	require.NotNil(t, service)

	status := func() string {
		w := call(r, "GET", "/api/v1/metrics/status", "", keyHeader("admin-secret"))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		enabled, _, _ := strings.Cut(w.Body.String()[strings.Index(w.Body.String(), `"enabled"`):], ",")
		return enabled
	}
	// Each refusal is checked on its own, so that no later request can restore what an earlier one changed.
	refused := func(path, body, where string) {
		t.Helper()
		before := status()
		w := call(r, "POST", path, body, keyHeader("admin-secret"))
		assert.Equal(t, http.StatusForbidden, w.Code, "%s: %s", path, w.Body.String())
		assert.Contains(t, w.Body.String(), "MANAGED_DEPLOYMENT", path)
		assert.Contains(t, w.Body.String(), where, path)
		assert.Equal(t, before, status(), "%s changed metrics", path)
		assert.Equal(t, "admin-secret", h.AdminAPIKey(), "%s changed the admin key", path)

		// Without the right key the answer says nothing about the setting.
		w = call(r, "POST", path, body, keyHeader("wrong"))
		assert.Equal(t, http.StatusUnauthorized, w.Code, "%s: %s", path, w.Body.String())
		assert.NotContains(t, w.Body.String(), "MANAGED_DEPLOYMENT", path)
	}

	refused("/api/v1/admin/rotate-admin-key", `{"new_key":"other"}`, "SHELLY_SECURITY_ADMIN_API_KEY")
	// Metrics start enabled, so a disable that got through would show.
	refused("/api/v1/metrics/disable", "", "metrics.enabled")
}

// The other direction: metrics that are off stay off.
func TestManagedDeployment_RefusesToEnableMetrics(t *testing.T) {
	r, h := managedRouter(t, managedSetup{managed: true, admin: "admin-secret"})
	status := func() string {
		return call(r, "GET", "/api/v1/metrics/status", "", keyHeader("admin-secret")).Body.String()
	}
	off := httptest.NewRequest("POST", "/", nil)
	off.Header.Set("Authorization", "Bearer admin-secret")
	h.MetricsHandler.DisableMetrics(httptest.NewRecorder(), off)
	require.Contains(t, status(), `"enabled":false`)

	w := call(r, "POST", "/api/v1/metrics/enable", "", keyHeader("admin-secret"))
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "metrics.enabled")
	assert.Contains(t, status(), `"enabled":false`)
}

func TestRotateAdminKey_RefusesTheMetricsKey(t *testing.T) {
	r, h := managedRouter(t, managedSetup{admin: "admin-secret", metricsKey: "scrape"})

	w := call(r, "POST", "/api/v1/admin/rotate-admin-key", `{"new_key":"scrape"}`, keyHeader("admin-secret"))
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "security.metrics_api_key")
	assert.Equal(t, "admin-secret", h.AdminAPIKey())
}

func TestPrometheusAddress(t *testing.T) {
	keys := map[string]string{"none": "", "metrics": "scrape-secret", "admin": "admin-secret", "agent": "agent-secret"}
	for name, c := range map[string]struct {
		managed    bool
		metricsKey string
		want       map[string]int
		code       string
	}{
		"no key, not managed": {want: map[string]int{"none": 200, "metrics": 200, "admin": 200, "agent": 200}},
		"no key, managed": {managed: true, code: "MANAGED_DEPLOYMENT",
			want: map[string]int{"none": 403, "metrics": 403, "admin": 403, "agent": 403}},
		"key, not managed": {metricsKey: "scrape-secret", code: "METRICS_KEY_REQUIRED",
			want: map[string]int{"none": 401, "metrics": 200, "admin": 401, "agent": 401}},
		"key, managed": {managed: true, metricsKey: "scrape-secret", code: "METRICS_KEY_REQUIRED",
			want: map[string]int{"none": 401, "metrics": 200, "admin": 401, "agent": 401}},
	} {
		for _, testRouter := range []bool{false, true} {
			router := "production"
			if testRouter {
				router = "test mode"
			}
			t.Run(name+", "+router, func(t *testing.T) {
				r, _ := managedRouter(t, managedSetup{managed: c.managed, admin: "admin-secret", agent: "agent-secret",
					metricsKey: c.metricsKey, testRouter: testRouter})
				for sent, want := range c.want {
					headers := []map[string]string{keyHeader(keys[sent])}
					if keys[sent] != "" {
						headers = append(headers, map[string]string{"X-API-Key": keys[sent]})
					}
					for _, header := range headers {
						w := call(r, "GET", "/api/v1/metrics/prometheus", "", header)
						assert.Equal(t, want, w.Code, "%s key: %s", sent, w.Body.String())
						if want != http.StatusOK {
							assert.Contains(t, w.Body.String(), c.code)
							assert.NotContains(t, w.Body.String(), "scrape-secret")
						}
					}
				}
			})
		}
	}
}

func TestManagedDeployment_EmptyOriginListAllowsNoForeignOrigin(t *testing.T) {
	const foreign, listed = "https://evil.example.org", "https://ui.example.org"
	for name, c := range map[string]struct {
		setup managedSetup
		allow map[string]string // Origin sent -> Access-Control-Allow-Origin answered
	}{
		"not managed, empty list": {managedSetup{}, map[string]string{foreign: "*", "": "*"}},
		"managed, empty list":     {managedSetup{managed: true}, map[string]string{foreign: "", "": ""}},
		"managed, listed": {managedSetup{managed: true, origins: []string{listed}},
			map[string]string{listed: listed, foreign: ""}},
	} {
		t.Run(name, func(t *testing.T) {
			c.setup.admin = "admin-secret"
			r, _ := managedRouter(t, c.setup)
			for origin, want := range c.allow {
				header := map[string]string{}
				if origin != "" {
					header["Origin"] = origin
				}
				for _, req := range [][3]string{
					{"GET", "/api/v1/version", ""},
					{"OPTIONS", "/api/v1/devices", ""},
					{"GET", "/no/such/path", ""},
					{"POST", "/api/v1/devices", `{}`}, // refused before the body is read
				} {
					w := call(r, req[0], req[1], req[2], header)
					assert.Equal(t, want, w.Header().Get("Access-Control-Allow-Origin"), "%s %s from %q", req[0], req[1], origin)
				}
			}
		})
	}
}

func TestManagedDeployment_LiveConnectionOrigin(t *testing.T) {
	const listed = "https://ui.example.org"
	for name, c := range map[string]struct {
		managed bool
		origins []string
		want    map[string]bool // Origin sent ("own": the server's own) -> connects
	}{
		"not managed, empty list": {want: map[string]bool{"https://evil.example.org": true, "own": true, "": true}},
		"managed, empty list": {managed: true,
			want: map[string]bool{"https://evil.example.org": false, "null": false, "own": true, "": true}},
		"managed, listed": {managed: true, origins: []string{listed},
			want: map[string]bool{listed: true, "https://evil.example.org": false, "own": false, "": false}},
	} {
		t.Run(name, func(t *testing.T) {
			r, h := managedRouter(t, managedSetup{managed: c.managed, origins: c.origins, admin: "admin-secret"})
			hub := h.MetricsHandler.GetWebSocketHub()
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			go hub.Run(ctx)
			srv := httptest.NewServer(r)
			t.Cleanup(srv.Close)

			for origin, want := range c.want {
				header := http.Header{}
				switch origin {
				case "own":
					header.Set("Origin", srv.URL)
				case "":
				default:
					header.Set("Origin", origin)
				}
				conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/metrics/ws?token=admin-secret", header)
				if resp != nil {
					_ = resp.Body.Close()
				}
				if conn != nil {
					_ = conn.Close()
				}
				assert.Equal(t, want, err == nil, "origin %q: %v", origin, err)
			}
			// The hub stops when the test ends. A connection it has not yet let go of would block for good.
			require.Eventually(t, func() bool {
				stacks := make([]byte, 1<<20)
				return !bytes.Contains(stacks[:runtime.Stack(stacks, true)], []byte("(*WebSocketHub).HandleWebSocket"))
			}, 5*time.Second, 10*time.Millisecond, "a live connection is still being served")
		})
	}
}
