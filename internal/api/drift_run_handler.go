package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gorilla/mux"
	"gorm.io/gorm"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

// uncheckedDevice is a device that a run could not check.
type uncheckedDevice struct {
	ID     uint   `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
	Gone   bool   `json:"gone,omitempty"`
}

// driftRunAnswer is one run with what it found, in the shape of the settings that differ.
type driftRunAnswer struct {
	configuration.DriftRunSummary
	Devices   []differingDevice                 `json:"devices"`
	Unchecked []uncheckedDevice                 `json:"unchecked"`
	Schemas   map[string]map[string]interface{} `json:"schemas"`
}

// runKind is the kind of a drifted device of a run, where the differences page has its two.
const runKind = "run"

// GetDriftScheduleRun handles GET /api/v1/config/drift-schedules/{id}/runs/{runId}: what one run
// found, from its stored result. It contacts no device.
func (h *Handler) GetDriftScheduleRun(w http.ResponseWriter, r *http.Request) {
	id, ok := h.scheduleID(w, r)
	if !ok {
		return
	}
	runID, err := strconv.ParseUint(mux.Vars(r)["runId"], 10, 32)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid run ID", nil)
		return
	}
	run, err := h.Service.GetDriftScheduleRun(id, uint(runID))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		h.responseWriter().WriteNotFoundError(w, r, "Run")
		return
	}
	if err != nil {
		h.writeScheduleError(w, r, "Failed to get the drift schedule run", id, err)
		return
	}
	devices, err := h.DB.GetDevices()
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	byID := make(map[uint]*database.Device, len(devices))
	for i := range devices {
		byID[devices[i].ID] = &devices[i]
	}
	// A database can give the id of a deleted device to a new one, so a record made after the run
	// began is not the one the run means.
	gone := func(id uint) bool {
		device := byID[id]
		return device == nil || device.CreatedAt.After(run.Run.StartedAt)
	}

	answer := driftRunAnswer{
		DriftRunSummary: run.Run,
		Devices:         []differingDevice{},
		Unchecked:       []uncheckedDevice{},
		Schemas:         map[string]map[string]interface{}{},
	}
	for _, d := range run.Drifted {
		model, generation := "", 0
		if !gone(d.ID) {
			model, generation = schemaModel(byID[d.ID])
		}
		key := fmt.Sprintf("%s/%d", model, generation)
		if _, ok := answer.Schemas[key]; !ok {
			answer.Schemas[key] = configuration.GetDeviceConfigurationSchemaFor(model, generation)
		}
		started := run.Run.StartedAt
		answer.Devices = append(answer.Devices, differingDevice{
			ID: d.ID, Name: d.Name, Kind: runKind, ReadAt: &started, Differs: d.Differs, Lines: d.Lines,
			Schema: key, Gone: gone(d.ID),
		})
	}
	for _, d := range run.Unchecked {
		answer.Unchecked = append(answer.Unchecked, uncheckedDevice{ID: d.ID, Name: d.Name, Reason: d.Reason, Gone: gone(d.ID)})
	}
	h.responseWriter().WriteSuccess(w, r, answer)
}
