package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// Liveness asks no database: while the database does not answer, /livez says the server runs and
// /readyz says it is not ready.
func TestLivez_AnswersWhileTheDatabaseDoesNot(t *testing.T) {
	t.Setenv(testModeEnv, "") // make test sets it, and then SetupRoutesWithLogger gives the test router
	db, cleanup := testutil.TestDatabase(t)
	defer cleanup()
	handler := NewHandlerWithLogger(db, nil, nil, nil, logging.GetDefault())
	router := SetupRoutesWithLogger(handler, logging.GetDefault())

	sqlDB, err := db.GetDB().DB()
	if err != nil {
		t.Fatalf("database handle: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	get := func(h http.Handler, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	for name, h := range map[string]http.Handler{
		"router":           router,
		"test mode router": SetupTestModeRoutes(handler, logging.GetDefault()),
	} {
		if w := get(h, "/livez"); w.Code != http.StatusOK || w.Body.String() != "{\"status\":\"ok\"}\n" {
			t.Errorf("%s: /livez answered %d %q", name, w.Code, w.Body.String())
		}
	}
	if w := get(router, "/readyz"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("/readyz answered %d, want 503", w.Code)
	}
}
