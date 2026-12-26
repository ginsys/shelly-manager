package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// Each route of the configuration area must refuse a request without the admin key when one is
// set. A route that never calls requireAdmin answers anyone, so the test goes through the router
// and not through the handler: a guard that sits in the route table is what it checks.
var adminGuardedConfigRoutes = []struct{ method, path string }{
	{"GET", "/api/v1/config/templates"},
	{"POST", "/api/v1/config/templates"},
	{"PUT", "/api/v1/config/templates/1"},
	{"DELETE", "/api/v1/config/templates/1"},
	{"GET", "/api/v1/config/templates/new"},
	{"POST", "/api/v1/config/templates/new"},
	{"GET", "/api/v1/config/templates/new/1"},
	{"PUT", "/api/v1/config/templates/new/1"},
	{"DELETE", "/api/v1/config/templates/new/1"},
	{"GET", "/api/v1/config/schema"},
	{"GET", "/api/v1/config/template-fit?template_id=1"},
	{"GET", "/api/v1/devices/1/templates/new"},
	{"PUT", "/api/v1/devices/1/templates/new"},
	{"POST", "/api/v1/devices/1/templates/new/1"},
	{"DELETE", "/api/v1/devices/1/templates/new/1"},

	// Device configuration, typed configuration, overrides and desired configuration.
	{"GET", "/api/v1/devices/1/config"},
	{"PUT", "/api/v1/devices/1/config"},
	{"GET", "/api/v1/devices/1/config/current"},
	{"GET", "/api/v1/devices/1/config/current/normalized"},
	{"GET", "/api/v1/devices/1/config/typed"},
	{"PUT", "/api/v1/devices/1/config/typed"},
	{"GET", "/api/v1/devices/1/config/typed/normalized"},
	{"POST", "/api/v1/devices/1/config/import"},
	{"GET", "/api/v1/devices/1/config/status"},
	{"GET", "/api/v1/devices/1/config/drift"},
	{"POST", "/api/v1/devices/1/config/apply-template"},
	{"GET", "/api/v1/devices/1/config/history"},
	{"PUT", "/api/v1/devices/1/config/auth"},
	{"GET", "/api/v1/devices/1/overrides/new"},
	{"PUT", "/api/v1/devices/1/overrides/new"},
	{"PATCH", "/api/v1/devices/1/overrides/new"},
	{"DELETE", "/api/v1/devices/1/overrides/new"},
	{"GET", "/api/v1/devices/1/desired-config"},
	{"POST", "/api/v1/devices/1/config/new/apply"},
	{"GET", "/api/v1/devices/1/config/new/status"},
	{"POST", "/api/v1/devices/1/config/new/verify"},
	{"POST", "/api/v1/devices/1/drift-report"},

	// Typed conversion, bulk operations, drift schedules and drift reports. The three bulk
	// routes check the key in their handlers already.
	{"POST", "/api/v1/config/validate-typed"},
	{"POST", "/api/v1/config/convert-to-typed"},
	{"POST", "/api/v1/config/convert-to-raw"},
	{"POST", "/api/v1/config/bulk-validate"},
	{"POST", "/api/v1/config/common-settings"},
	{"POST", "/api/v1/config/bulk-import"},
	{"POST", "/api/v1/config/bulk-drift-detect"},
	{"POST", "/api/v1/config/bulk-drift-detect-enhanced"},
	{"GET", "/api/v1/config/drift-schedules"},
	{"POST", "/api/v1/config/drift-schedules"},
	{"GET", "/api/v1/config/drift-schedules/1"},
	{"PUT", "/api/v1/config/drift-schedules/1"},
	{"DELETE", "/api/v1/config/drift-schedules/1"},
	{"POST", "/api/v1/config/drift-schedules/1/toggle"},
	{"GET", "/api/v1/config/drift-schedules/1/runs"},
	{"GET", "/api/v1/config/drift-scheduler"},
	{"GET", "/api/v1/config/drift-reports"},
	{"GET", "/api/v1/config/drift-trends"},
	{"POST", "/api/v1/config/drift-trends/1/resolve"},
}

// configRoutesRouter builds the production route table on a full handler, because the old
// template family reads the shelly service that the small test handler leaves out.
func configRoutesRouter(t *testing.T, adminKey string) *mux.Router {
	t.Helper()
	return configRoutesRouterKeys(t, adminKey, "")
}

// configRoutesRouterKeys is configRoutesRouter with the agent key set as well (empty leaves it unset).
func configRoutesRouterKeys(t *testing.T, adminKey, agentKey string) *mux.Router {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	return configRoutesRouterOn(t, db, adminKey, agentKey)
}

// configRoutesRouterOn builds the route table on a database the caller owns, so a test can put a second
// handler on it and call that a manager restart.
func configRoutesRouterOn(t *testing.T, db *database.Manager, adminKey, agentKey string) *mux.Router {
	router, _ := configRoutesHandlerOn(t, db, adminKey, agentKey)
	return router
}

// configRoutesHandlerOn is configRoutesRouterOn that also returns the handler, for a test that waits for
// its background work.
func configRoutesHandlerOn(t *testing.T, db *database.Manager, adminKey, agentKey string) (*mux.Router, *Handler) {
	t.Helper()
	handler := NewHandlerWithLogger(db, testShellyService(t, db), testNotificationHandler(t, db), nil, logging.GetDefault())
	t.Cleanup(handler.WaitBackground) // a request to POST /discover starts work; it ends before the database closes
	if adminKey != "" {
		handler.SetAdminAPIKey(adminKey)
	}
	if agentKey != "" {
		handler.SetAgentAPIKey(agentKey)
	}
	router := mux.NewRouter()
	registerAPIRoutes(router.PathPrefix("/api/v1").Subrouter(), handler)
	return router, handler
}

func TestConfigRoutes_RequireTheAdminKey(t *testing.T) {
	router := configRoutesRouter(t, "admin-secret")

	serve := func(method, path string, header http.Header) int {
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		for k, v := range header {
			req.Header[k] = v
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w.Code
	}

	for _, route := range adminGuardedConfigRoutes {
		name := route.method + " " + route.path
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, http.StatusUnauthorized, serve(route.method, route.path, nil), "no credentials")
			assert.Equal(t, http.StatusUnauthorized,
				serve(route.method, route.path, http.Header{"Authorization": {"Bearer wrong"}}), "wrong bearer key")
			assert.Equal(t, http.StatusUnauthorized,
				serve(route.method, route.path, http.Header{"X-Api-Key": {"wrong"}}), "wrong X-API-Key")
			assert.NotEqual(t, http.StatusUnauthorized,
				serve(route.method, route.path, http.Header{"Authorization": {"Bearer admin-secret"}}), "valid bearer key")
			assert.NotEqual(t, http.StatusUnauthorized,
				serve(route.method, route.path, http.Header{"X-Api-Key": {"admin-secret"}}), "valid X-API-Key")
		})
	}
}

// With no admin key set the routes stay open, as every other admin-guarded route does.
func TestConfigRoutes_AreOpenWithoutAnAdminKey(t *testing.T) {
	router := configRoutesRouter(t, "")

	for _, route := range adminGuardedConfigRoutes {
		req := httptest.NewRequest(route.method, route.path, strings.NewReader("{}"))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		assert.NotEqual(t, http.StatusUnauthorized, w.Code, "%s %s", route.method, route.path)
	}
}
