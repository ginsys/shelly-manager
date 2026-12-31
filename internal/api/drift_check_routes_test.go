package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/testutil"
)

// checkAPI is a handler over a real database with devices 1 and 2, on a server that lets the check
// run.
type checkAPI struct {
	t       *testing.T
	db      database.DatabaseInterface
	handler *Handler
}

func newCheckAPI(t *testing.T) *checkAPI {
	t.Helper()
	db, cleanup := testutil.TestDatabase(t)
	t.Cleanup(cleanup)
	logger := logging.GetDefault()
	configuration.NewService(db.GetDB(), logger)
	for i := 1; i <= 2; i++ { // devices 1 and 2
		n := strconv.Itoa(i)
		require.NoError(t, db.AddDevice(&database.Device{
			IP: "192.168.1." + n, MAC: "AA:BB:CC:DD:EE:0" + n, Type: "SHSW-1", Name: "device " + n, Status: "online",
		}))
	}
	handler := &Handler{DB: db, Service: testShellyService(t, db), logger: logger}
	handler.SetDriftSchedulerEnabled(true)
	return &checkAPI{t: t, db: db, handler: handler}
}

const checkURL = "/api/v1/config/drift-check"

// call sends a request through the server's routes.
func (a *checkAPI) call(method, target, body string) *httptest.ResponseRecorder {
	a.t.Helper()
	router := mux.NewRouter()
	registerAPIRoutes(router.PathPrefix("/api/v1").Subrouter(), a.handler)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
	return w
}

func decodeCheck(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp.Data
}

// theCheck is the id of the row of the check, which a new database already has.
func (a *checkAPI) theCheck() uint {
	a.t.Helper()
	var row configuration.DriftDetectionSchedule
	require.NoError(a.t, a.db.GetDB().Where("the_check = ?", true).First(&row).Error)
	return row.ID
}

func (a *checkAPI) seedRuns(scheduleID uint, n int) {
	a.t.Helper()
	first := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		run := configuration.DriftDetectionRun{
			ScheduleID: scheduleID, Status: "completed", StartedAt: first.Add(time.Duration(i) * time.Minute),
			Results: json.RawMessage(`{"total":1}`),
		}
		require.NoError(a.t, a.db.GetDB().Create(&run).Error)
	}
}

func (a *checkAPI) runs(query string) (*httptest.ResponseRecorder, []map[string]any) {
	a.t.Helper()
	w := a.call(http.MethodGet, checkURL+"/runs"+query, "")
	var resp struct {
		Data []map[string]any `json:"data"`
	}
	if w.Code == http.StatusOK {
		require.NoError(a.t, json.Unmarshal(w.Body.Bytes(), &resp))
	}
	return w, resp.Data
}

func TestDriftCheckRoute_ANewDatabaseHasTheCheckSwitchedOff(t *testing.T) {
	a := newCheckAPI(t)

	got := decodeCheck(t, a.call(http.MethodGet, checkURL, ""))

	assert.Equal(t, false, got["enabled"])
	assert.Equal(t, "0 3 * * *", got["cron_spec"])
	assert.Equal(t, true, got["allowed"])
	assert.Nil(t, got["last_run"])
	assert.Nil(t, got["next_run"])
	assert.Regexp(t, `^.+, UTC[+-]\d\d:\d\d$`, got["time_zone"])
}

func TestDriftCheckRoute_SetsTheSwitchAndTheTime(t *testing.T) {
	a := newCheckAPI(t)

	on := decodeCheck(t, a.call(http.MethodPut, checkURL, `{"enabled":true,"cron_spec":"0 */6 * * *"}`))
	assert.Equal(t, true, on["enabled"])
	assert.Equal(t, "0 */6 * * *", on["cron_spec"])
	assert.NotNil(t, on["next_run"])

	moved := decodeCheck(t, a.call(http.MethodPut, checkURL, `{"cron_spec":"0 * * * *"}`))
	assert.Equal(t, true, moved["enabled"])
	assert.Equal(t, "0 * * * *", moved["cron_spec"])

	off := decodeCheck(t, a.call(http.MethodPut, checkURL, `{"enabled":false}`))
	assert.Equal(t, false, off["enabled"])
	assert.Nil(t, off["next_run"])
	assert.Equal(t, off, decodeCheck(t, a.call(http.MethodGet, checkURL, "")))
}

func TestDriftCheckRoute_RefusesABadBodyAndKeepsTheCheck(t *testing.T) {
	a := newCheckAPI(t)
	before := decodeCheck(t, a.call(http.MethodGet, checkURL, ""))

	for name, body := range map[string]string{
		"not JSON":         `{`,
		"two values":       `{"enabled":true} {}`,
		"a device list":    `{"enabled":true,"device_ids":[1]}`,
		"a name":           `{"name":"nightly"}`,
		"a time of six":    `{"cron_spec":"0 */5 * * * *"}`,
		"a time that ends": `{"enabled":true,"cron_spec":"0 0 30 2 *"}`,
		// Decoding into the fields would take these: null for left out, a name of another case.
		"a null time":   `{"enabled":true,"cron_spec":null}`,
		"a null switch": `{"enabled":null,"cron_spec":"0 * * * *"}`,
		"another case":  `{"ENABLED":true}`,
		"null":          `null`,
		"a list":        `[]`,
		"a text switch": `{"enabled":"yes"}`,
		"a name twice":  `{"enabled":"yes","enabled":true}`,
		"twice, one ok": `{"enabled":false,"enabled":true}`,
		"not closed":    `{"enabled":true`,
	} {
		w := a.call(http.MethodPut, checkURL, body)
		assert.Equal(t, http.StatusBadRequest, w.Code, "%s: %s", name, w.Body.String())
	}

	assert.Equal(t, before, decodeCheck(t, a.call(http.MethodGet, checkURL, "")))
}

// A server whose configuration keeps the check off says so, and cannot be switched on from a page.
// The row is left as it is: another server on the database may run it.
func TestDriftCheckRoute_AServerThatKeepsTheCheckOff(t *testing.T) {
	a := newCheckAPI(t)
	decodeCheck(t, a.call(http.MethodPut, checkURL, `{"enabled":true}`))
	a.handler.SetDriftSchedulerEnabled(false)

	got := decodeCheck(t, a.call(http.MethodGet, checkURL, ""))
	assert.Equal(t, false, got["allowed"])
	assert.Equal(t, true, got["enabled"])
	assert.Nil(t, got["next_run"], "this server runs nothing")

	w := a.call(http.MethodPut, checkURL, `{"enabled":true}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "drift.scheduler_enabled")
	assert.Equal(t, false, decodeCheck(t, a.call(http.MethodPut, checkURL, `{"enabled":false}`))["enabled"])
}

func TestDriftCheckRunsRoute_ListsTheNewestRunsFirstWithoutTheirResults(t *testing.T) {
	a := newCheckAPI(t)
	a.seedRuns(a.theCheck(), 3)

	w, runs := a.runs("")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, runs, 3)
	assert.Equal(t, "2026-11-20T08:02:00Z", runs[0]["started_at"], "newest first")
	assert.Equal(t, "2026-11-20T08:00:00Z", runs[2]["started_at"])
	for _, run := range runs {
		assert.NotContains(t, run, "results", "the list leaves the result document out")
		assert.Equal(t, "completed", run["status"])
	}
}

func TestDriftCheckRunsRoute_LimitDefaultsToTwentyAndIsBounded(t *testing.T) {
	a := newCheckAPI(t)
	a.seedRuns(a.theCheck(), 25)

	_, byDefault := a.runs("")
	_, three := a.runs("?limit=3")
	_, all := a.runs("?limit=100")

	assert.Len(t, byDefault, 20)
	assert.Len(t, three, 3)
	assert.Len(t, all, 25)
	for _, query := range []string{"?limit=0", "?limit=-1", "?limit=101", "?limit=abc", "?limit=1.5", "?limit=", "?limit"} {
		w, _ := a.runs(query)
		assert.Equal(t, http.StatusBadRequest, w.Code, "query %q", query)
	}
}

func TestDriftCheckRunsRoute_NoRunIsAnEmptyList(t *testing.T) {
	a := newCheckAPI(t)

	w, runs := a.runs("")

	require.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, runs)
	assert.Contains(t, w.Body.String(), `"data":[]`)
}
