package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gorilla/mux"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/service"
)

// pageSettingsAnswer is the settings that a person can change on the Admin page.
type pageSettingsAnswer struct {
	Settings []service.PageSetting `json:"settings"`
	// SeveralServers says that more than one server can run on the database, as on any but SQLite.
	SeveralServers bool `json:"several_servers"`
}

// writePageSettings answers with what is stored now: of two people who save, the last one wins, and
// each answer shows it.
func (h *Handler) writePageSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := h.Service.PageSettings(r.Context())
	if err != nil {
		h.writePageSettingError(w, r, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, pageSettingsAnswer{
		Settings:       settings,
		SeveralServers: h.DB.GetDB().Name() != "sqlite",
	})
}

// ApplyLogLevel takes over a log level that was set on the Admin page of another server. The server
// calls it with each look for joined devices; while a backup is put back, the next look goes on.
func (h *Handler) ApplyLogLevel() {
	if h.Service == nil {
		return
	}
	leave, ok := h.gate.Enter()
	if !ok {
		return
	}
	defer leave()
	h.Service.ApplyLogLevel()
}

// GetPageSettings handles GET /api/v1/admin/settings.
func (h *Handler) GetPageSettings(w http.ResponseWriter, r *http.Request) { h.writePageSettings(w, r) }

// SetPageSetting handles PUT /api/v1/admin/settings/{name} with {"value": "..."}.
func (h *Handler) SetPageSetting(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Value *string `json:"value"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&in) != nil || in.Value == nil || !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF) {
		h.responseWriter().WriteValidationError(w, r, `Invalid JSON request body: {"value": "..."} is needed`)
		return
	}
	if err := h.Service.SetPageSetting(r.Context(), mux.Vars(r)["name"], *in.Value); err != nil {
		h.writePageSettingError(w, r, err)
		return
	}
	h.writePageSettings(w, r)
}

// ResetPageSetting handles DELETE /api/v1/admin/settings/{name}: the default counts again.
func (h *Handler) ResetPageSetting(w http.ResponseWriter, r *http.Request) {
	if err := h.Service.ResetPageSetting(r.Context(), mux.Vars(r)["name"]); err != nil {
		h.writePageSettingError(w, r, err)
		return
	}
	h.writePageSettings(w, r)
}

func (h *Handler) writePageSettingError(w http.ResponseWriter, r *http.Request, err error) {
	var fixed service.FixedSettingError
	var value service.SettingValueError
	switch {
	case errors.Is(err, service.ErrNoPageSetting):
		h.responseWriter().WriteError(w, r, http.StatusNotFound, apiresp.ErrCodeNotFound, err.Error(), nil)
	case errors.As(err, &fixed):
		h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict, err.Error(), nil)
	case errors.As(err, &value):
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeValidationFailed, err.Error(), nil)
	default:
		h.logger.WithFields(map[string]any{"error": err.Error()}).Error("Failed to use the settings of the Admin page")
		h.responseWriter().WriteInternalError(w, r, err)
	}
}
