package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/configuration"
)

// driftCheckAnswer is the check of all devices. The time of cron_spec is the server's, in time_zone.
type driftCheckAnswer struct {
	Enabled  bool   `json:"enabled"`
	CronSpec string `json:"cron_spec"`
	// Allowed is false where drift.scheduler_enabled of the replica that answers is false: it runs
	// no check, whatever Enabled says.
	Allowed  bool       `json:"allowed"`
	LastRun  *time.Time `json:"last_run"`
	NextRun  *time.Time `json:"next_run"`
	TimeZone string     `json:"time_zone"`
}

// SetDriftSchedulerEnabled tells the handler whether this process runs the drift scheduler
// (drift.scheduler_enabled). A handler never told answers false.
func (h *Handler) SetDriftSchedulerEnabled(enabled bool) { h.driftSchedulerEnabled = enabled }

func (h *Handler) writeDriftCheck(w http.ResponseWriter, r *http.Request, check *configuration.DriftDetectionSchedule) {
	now := time.Now()
	zone, _ := now.Zone()
	answer := driftCheckAnswer{
		Enabled:  check.Enabled,
		CronSpec: check.CronSpec,
		Allowed:  h.driftSchedulerEnabled,
		LastRun:  check.LastRun,
		TimeZone: zone + ", UTC" + now.Format("-07:00"),
	}
	if answer.Allowed && answer.Enabled {
		answer.NextRun = check.NextRun
	}
	h.responseWriter().WriteSuccess(w, r, answer)
}

// GetDriftCheck handles GET /api/v1/config/drift-check.
func (h *Handler) GetDriftCheck(w http.ResponseWriter, r *http.Request) {
	check, err := h.Service.GetDriftCheck()
	if err != nil {
		h.writeDriftCheckError(w, r, "Failed to read the scheduled check", err)
		return
	}
	h.writeDriftCheck(w, r, check)
}

// driftCheckChange is the body of a change of the check; a field that is left out stays as it is.
type driftCheckChange struct {
	Enabled  *bool
	CronSpec *string
}

// readDriftCheckChange reads one JSON object. It goes over the object's names itself: decoding into a
// struct takes a null for a field left out, and "ENABLED" for enabled.
func readDriftCheckChange(body io.Reader) (driftCheckChange, error) {
	var in driftCheckChange
	var fields map[string]json.RawMessage
	decoder := json.NewDecoder(body)
	if err := decoder.Decode(&fields); err != nil {
		return in, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) { // one JSON value, nothing after it
		return in, errors.New("unexpected text after the JSON value")
	}
	if fields == nil {
		return in, errors.New("an object is needed")
	}
	for name, value := range fields {
		var into any
		switch name {
		case "enabled":
			into = &in.Enabled
		case "cron_spec":
			into = &in.CronSpec
		default:
			return in, fmt.Errorf("unknown field %q", name)
		}
		if string(value) == "null" {
			return in, fmt.Errorf("%s is null", name)
		}
		if err := json.Unmarshal(value, into); err != nil {
			return in, fmt.Errorf("%s: %w", name, err)
		}
	}
	return in, nil
}

// SetDriftCheck handles PUT /api/v1/config/drift-check: enabled, cron_spec or both. An unknown field
// is refused.
func (h *Handler) SetDriftCheck(w http.ResponseWriter, r *http.Request) {
	in, err := readDriftCheckChange(r.Body)
	if err != nil {
		h.responseWriter().WriteValidationError(w, r, "Invalid JSON request body: "+err.Error())
		return
	}
	if in.Enabled != nil && *in.Enabled && !h.driftSchedulerEnabled {
		h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict,
			"the configuration of this server sets drift.scheduler_enabled to false", nil)
		return
	}
	check, err := h.Service.SetDriftCheck(in.Enabled, in.CronSpec)
	if err != nil {
		h.writeDriftCheckError(w, r, "Failed to change the scheduled check", err)
		return
	}
	h.writeDriftCheck(w, r, check)
}

func (h *Handler) writeDriftCheckError(w http.ResponseWriter, r *http.Request, what string, err error) {
	if errors.Is(err, configuration.ErrInvalidDriftCheck) {
		h.responseWriter().WriteValidationError(w, r, err.Error())
		return
	}
	h.logger.WithFields(map[string]any{"error": err.Error()}).Error(what)
	h.responseWriter().WriteInternalError(w, r, err)
}

// Run list bounds: the scheduler keeps 100 runs, so a larger limit asks for nothing more.
const (
	driftRunsDefaultLimit = 20
	driftRunsMaxLimit     = 100
)

// GetDriftCheckRuns handles GET /api/v1/config/drift-check/runs?limit=N: the newest runs first,
// without their results.
func (h *Handler) GetDriftCheckRuns(w http.ResponseWriter, r *http.Request) {
	limit := driftRunsDefaultLimit
	if r.URL.Query().Has("limit") { // an empty value is a bad limit, not an absent one
		n, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil || n < 1 || n > driftRunsMaxLimit {
			h.responseWriter().WriteValidationError(w, r, fmt.Sprintf("limit must be a whole number from 1 to %d", driftRunsMaxLimit))
			return
		}
		limit = n
	}
	runs, err := h.Service.GetDriftCheckRuns(limit)
	if err != nil {
		h.writeDriftCheckError(w, r, "Failed to get the runs of the scheduled check", err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, runs)
}
