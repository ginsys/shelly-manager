package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
)

var runStart = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

// seedRun stores a completed run of the check with the given result document. Devices 1 and 2 of the
// helper are older than the run; 3 and 4 of the captured result are not stored.
func seedRun(t *testing.T, a *checkAPI, results string) (run string) {
	t.Helper()
	require.NoError(t, a.db.GetDB().Exec("UPDATE devices SET created_at = ?", runStart.Add(-24*time.Hour)).Error)
	row := configuration.DriftDetectionRun{
		ScheduleID: a.theCheck(), Status: "completed", StartedAt: runStart, Results: json.RawMessage(results),
	}
	require.NoError(t, a.db.GetDB().Create(&row).Error)
	return strconv.Itoa(int(row.ID))
}

// storedBeforeReasons is a result as the code before reason codes stored it, captured from that code.
func storedBeforeReasons(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../configuration/testdata/drift_run_without_reasons.json")
	require.NoError(t, err)
	return string(raw)
}

func runRequest(a *checkAPI, adminKey, sent, run string) *httptest.ResponseRecorder {
	a.handler.SetAdminAPIKey(adminKey)
	router := mux.NewRouter()
	registerAPIRoutes(router.PathPrefix("/api/v1").Subrouter(), a.handler)
	req := httptest.NewRequest(http.MethodGet, checkURL+"/runs/"+run, nil)
	if sent != "" {
		req.Header.Set("Authorization", "Bearer "+sent)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

type runAnswer struct {
	Counts  map[string]int `json:"counts"`
	Devices []struct {
		ID     uint   `json:"id"`
		Name   string `json:"name"`
		Kind   string `json:"kind"`
		ReadAt string `json:"read_at"`
		Gone   bool   `json:"gone"`
		Schema string `json:"schema"`
		Lines  []struct {
			Path   string `json:"path"`
			State  string `json:"state"`
			Set    any    `json:"set"`
			Device any    `json:"device"`
			Item   *int   `json:"item"`
		} `json:"lines"`
	} `json:"devices"`
	Unchecked []struct {
		ID     uint   `json:"id"`
		Name   string `json:"name"`
		Reason string `json:"reason"`
		Gone   bool   `json:"gone"`
	} `json:"unchecked"`
	Schemas map[string]any `json:"schemas"`
}

func decodeRun(t *testing.T, w *httptest.ResponseRecorder) runAnswer {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp struct {
		Data runAnswer `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp.Data
}

func TestDriftCheckRunRoute_AResultStoredBeforeReasonCodesOpens(t *testing.T) {
	a := newCheckAPI(t)
	run := seedRun(t, a, storedBeforeReasons(t))

	w := runRequest(a, "", "", run)
	got := decodeRun(t, w)

	assert.Equal(t, map[string]int{"total": 4, "in_sync": 1, "drifted": 1, "errors": 1, "no_settings": 1, "left_out": 0}, got.Counts)
	require.Len(t, got.Devices, 1)
	d := got.Devices[0]
	assert.Equal(t, "Desk plug", d.Name, "the name at the time of the run")
	assert.Equal(t, "run", d.Kind)
	assert.Contains(t, d.ReadAt, "2026-12-29T05:29:11", "when this device was compared, not when the run started")
	assert.False(t, d.Gone)
	assert.Contains(t, got.Schemas, d.Schema)
	require.Len(t, d.Lines, 1)
	assert.Equal(t, "system.device.name", d.Lines[0].Path)
	assert.Equal(t, "differs", d.Lines[0].State)
	assert.Equal(t, "tv-office", d.Lines[0].Set)
	assert.Equal(t, "desk-old", d.Lines[0].Device)

	require.Len(t, got.Unchecked, 1)
	assert.Equal(t, "Shed relay", got.Unchecked[0].Name)
	assert.Equal(t, "read_failed", got.Unchecked[0].Reason, "nothing is guessed from the stored text")
	assert.True(t, got.Unchecked[0].Gone, "device 3 is not stored")
	for _, stored := range []string{"context deadline", "identity", "192.168.1.100"} {
		assert.NotContains(t, w.Body.String(), stored)
	}
}

func TestDriftCheckRunRoute_ARecordMadeAfterTheRunGetsNoLink(t *testing.T) {
	a := newCheckAPI(t)
	run := seedRun(t, a, storedBeforeReasons(t))
	require.NoError(t, a.db.GetDB().Exec("UPDATE devices SET created_at = ? WHERE id = 2", runStart.Add(time.Hour)).Error)

	got := decodeRun(t, runRequest(a, "", "", run))

	require.Len(t, got.Devices, 1)
	assert.True(t, got.Devices[0].Gone, "the id now belongs to another record")
}

func TestDriftCheckRunRoute_ALoginOfABrokerAddressIsInNoAnswer(t *testing.T) {
	a := newCheckAPI(t)
	stored := strings.NewReplacer(
		`"path":"system.device.name"`, `"path":"mqtt.server"`,
		`"tv-office"`, `"someone:made-up@broker.lan"`,
		`"desk-old"`, `"other@broker.lan"`,
	).Replace(storedBeforeReasons(t))
	run := seedRun(t, a, stored)

	w := runRequest(a, "", "", run)

	require.Len(t, decodeRun(t, w).Devices, 1)
	assert.NotContains(t, w.Body.String(), "someone")
	assert.NotContains(t, w.Body.String(), "other@")
}

func TestDriftCheckRunRoute_NeedsTheAdminKey(t *testing.T) {
	a := newCheckAPI(t)
	run := seedRun(t, a, storedBeforeReasons(t))

	assert.Equal(t, http.StatusUnauthorized, runRequest(a, "admin-secret", "", run).Code)
	assert.Equal(t, http.StatusOK, runRequest(a, "admin-secret", "admin-secret", run).Code)
}

// Only a run of the check is served: not one of another stored schedule.
func TestDriftCheckRunRoute_ARunOfAnotherScheduleIs404(t *testing.T) {
	a := newCheckAPI(t)
	run := seedRun(t, a, storedBeforeReasons(t))
	other := configuration.DriftDetectionSchedule{Name: "weekly", CronSpec: "0 3 * * 1"}
	require.NoError(t, a.db.GetDB().Create(&other).Error)
	theirs := configuration.DriftDetectionRun{ScheduleID: other.ID, Status: "completed", StartedAt: runStart}
	require.NoError(t, a.db.GetDB().Create(&theirs).Error)

	require.Equal(t, http.StatusOK, runRequest(a, "", "", run).Code)
	assert.Equal(t, http.StatusNotFound, runRequest(a, "", "", strconv.Itoa(int(theirs.ID))).Code)
	assert.Equal(t, http.StatusNotFound, runRequest(a, "", "", "999").Code)
	assert.Equal(t, http.StatusBadRequest, runRequest(a, "", "", "abc").Code)
}

func TestDriftCheckRunsRoute_SaysWhatARunStoredBeforeFound(t *testing.T) {
	a := newCheckAPI(t)
	seedRun(t, a, storedBeforeReasons(t))

	_, runs := a.runs("")

	require.Len(t, runs, 1)
	assert.Equal(t, map[string]any{
		"total": 4.0, "in_sync": 1.0, "drifted": 1.0, "errors": 1.0, "no_settings": 1.0, "left_out": 0.0,
	}, runs[0]["counts"])
}
