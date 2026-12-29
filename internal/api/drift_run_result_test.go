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

// seedRun stores a completed run of a new schedule with the given result document. Devices 1 and 2
// of the helper are older than the run; 3 and 4 of the captured result are not stored.
func seedRun(t *testing.T, a *scheduleAPI, results string) (schedule, run string) {
	t.Helper()
	sc := decodeSchedule(t, a.do(http.MethodPost, schedulesURL, a.handler.CreateDriftSchedule,
		`{"name":"nightly","cron_spec":"0 3 * * *"}`, "")).Data
	require.NoError(t, a.db.GetDB().Exec("UPDATE devices SET created_at = ?", runStart.Add(-24*time.Hour)).Error)
	row := configuration.DriftDetectionRun{
		ScheduleID: sc.ID, Status: "completed", StartedAt: runStart, Results: json.RawMessage(results),
	}
	require.NoError(t, a.db.GetDB().Create(&row).Error)
	return strconv.Itoa(int(sc.ID)), strconv.Itoa(int(row.ID))
}

// storedBeforeReasons is a result as the code before reason codes stored it, captured from that code.
func storedBeforeReasons(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../configuration/testdata/drift_run_without_reasons.json")
	require.NoError(t, err)
	return string(raw)
}

func runRequest(a *scheduleAPI, adminKey, sent, schedule, run string) *httptest.ResponseRecorder {
	a.handler.SetAdminAPIKey(adminKey)
	router := mux.NewRouter()
	registerAPIRoutes(router.PathPrefix("/api/v1").Subrouter(), a.handler)
	req := httptest.NewRequest(http.MethodGet, schedulesURL+"/"+schedule+"/runs/"+run, nil)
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

func TestDriftScheduleRunRoute_AResultStoredBeforeReasonCodesOpens(t *testing.T) {
	a := newScheduleAPI(t)
	schedule, run := seedRun(t, a, storedBeforeReasons(t))

	w := runRequest(a, "", "", schedule, run)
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

func TestDriftScheduleRunRoute_ARecordMadeAfterTheRunGetsNoLink(t *testing.T) {
	a := newScheduleAPI(t)
	schedule, run := seedRun(t, a, storedBeforeReasons(t))
	require.NoError(t, a.db.GetDB().Exec("UPDATE devices SET created_at = ? WHERE id = 2", runStart.Add(time.Hour)).Error)

	got := decodeRun(t, runRequest(a, "", "", schedule, run))

	require.Len(t, got.Devices, 1)
	assert.True(t, got.Devices[0].Gone, "the id now belongs to another record")
}

func TestDriftScheduleRunRoute_ALoginOfABrokerAddressIsInNoAnswer(t *testing.T) {
	a := newScheduleAPI(t)
	stored := strings.NewReplacer(
		`"path":"system.device.name"`, `"path":"mqtt.server"`,
		`"tv-office"`, `"someone:made-up@broker.lan"`,
		`"desk-old"`, `"other@broker.lan"`,
	).Replace(storedBeforeReasons(t))
	schedule, run := seedRun(t, a, stored)

	w := runRequest(a, "", "", schedule, run)

	require.Len(t, decodeRun(t, w).Devices, 1)
	assert.NotContains(t, w.Body.String(), "someone")
	assert.NotContains(t, w.Body.String(), "other@")
}

func TestDriftScheduleRunRoute_NeedsTheAdminKey(t *testing.T) {
	a := newScheduleAPI(t)
	schedule, run := seedRun(t, a, storedBeforeReasons(t))

	assert.Equal(t, http.StatusUnauthorized, runRequest(a, "admin-secret", "", schedule, run).Code)
	assert.Equal(t, http.StatusOK, runRequest(a, "admin-secret", "admin-secret", schedule, run).Code)
}

func TestDriftScheduleRunRoute_ARunOfAnotherScheduleIs404(t *testing.T) {
	a := newScheduleAPI(t)
	schedule, run := seedRun(t, a, storedBeforeReasons(t))
	other := decodeSchedule(t, a.do(http.MethodPost, schedulesURL, a.handler.CreateDriftSchedule,
		`{"name":"weekly","cron_spec":"0 3 * * 1"}`, "")).Data

	require.Equal(t, http.StatusOK, runRequest(a, "", "", schedule, run).Code)
	assert.Equal(t, http.StatusNotFound, runRequest(a, "", "", strconv.Itoa(int(other.ID)), run).Code)
	assert.Equal(t, http.StatusNotFound, runRequest(a, "", "", schedule, "999").Code)
}

func TestDriftScheduleRunsRoute_SaysWhatARunStoredBeforeFound(t *testing.T) {
	a := newScheduleAPI(t)
	schedule, _ := seedRun(t, a, storedBeforeReasons(t))

	_, runs := a.runs(schedule, "")

	require.Len(t, runs, 1)
	assert.Equal(t, map[string]any{
		"total": 4.0, "in_sync": 1.0, "drifted": 1.0, "errors": 1.0, "no_settings": 1.0, "left_out": 0.0,
	}, runs[0]["counts"])
}
