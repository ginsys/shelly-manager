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
	"github.com/ginsys/shelly-manager/internal/sync"
)

// CheckDevicesFile answers what an import of a devices file would do, and writes nothing.
func (eh *SyncHandlers) CheckDevicesFile(w http.ResponseWriter, r *http.Request) {
	eh.importDevicesFile(w, r, true)
}

// ImportDevicesFile writes a devices file, all of it or nothing, and sends nothing to a device.
func (eh *SyncHandlers) ImportDevicesFile(w http.ResponseWriter, r *http.Request) {
	eh.importDevicesFile(w, r, false)
}

func (eh *SyncHandlers) importDevicesFile(w http.ResponseWriter, r *http.Request, checkOnly bool) {
	var request struct {
		File string `json:"file"`
		sync.DevicesImportChoice
	}
	body := json.NewDecoder(r.Body)
	body.DisallowUnknownFields()
	if body.Decode(&request) != nil || !errors.Is(body.Decode(new(json.RawMessage)), io.EOF) {
		apiresp.NewResponseWriter(eh.logger).WriteValidationError(w, r, "Invalid request body")
		return
	}
	report, err := eh.syncEngine.ImportDevicesFile(r.Context(), []byte(request.File), request.DevicesImportChoice, checkOnly)
	if errors.Is(err, sync.ErrDevicesFileMistake) {
		// The message names the place and holds no value of the file.
		apiresp.NewResponseWriter(eh.logger).WriteError(
			w, r, http.StatusBadRequest, apiresp.ErrCodeValidationFailed, err.Error(), nil,
		)
		return
	}
	if err != nil {
		apiresp.NewResponseWriter(eh.logger).WriteInternalError(w, r, err)
		return
	}
	apiresp.NewResponseWriter(eh.logger).WriteSuccess(w, r, report)
}

// DownloadDevicesFile answers with the devices and the templates as one JSON or YAML file. The
// server keeps no copy of it.
func (eh *SyncHandlers) DownloadDevicesFile(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Format           string `json:"format"`
		IncludePasswords bool   `json:"include_passwords"`
	}
	body := json.NewDecoder(r.Body)
	if body.Decode(&request) != nil || !errors.Is(body.Decode(new(json.RawMessage)), io.EOF) {
		apiresp.NewResponseWriter(eh.logger).WriteValidationError(w, r, "Invalid request body")
		return
	}
	if request.Format != "json" && request.Format != "yaml" {
		apiresp.NewResponseWriter(eh.logger).WriteValidationError(w, r, `The format is "json" or "yaml"`)
		return
	}
	file, err := eh.syncEngine.DevicesFile(r.Context(), request.IncludePasswords)
	var content []byte
	if err == nil {
		content, err = file.Encode(request.Format)
	}
	if errors.Is(err, sync.ErrDevicesFileUnreadable) {
		// The error names the record and holds no value of it.
		apiresp.NewResponseWriter(eh.logger).WriteError(
			w, r, http.StatusInternalServerError, apiresp.ErrCodeInternalServer, err.Error(), nil,
		)
		return
	}
	if err != nil {
		apiresp.NewResponseWriter(eh.logger).WriteInternalError(w, r, err)
		return
	}
	name := fmt.Sprintf("devices-%s.%s", time.Now().Format("20060102-150405"), request.Format)
	w.Header().Set("Content-Type", "application/"+request.Format)
	w.Header().Set("Content-Disposition", "attachment; filename="+strconv.Quote(name))
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write(content); err != nil {
		eh.logger.Warn("Devices file was not sent in full", "error", err)
	}
}
