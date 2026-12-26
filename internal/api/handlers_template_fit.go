package api

import (
	"errors"
	"net/http"
	"strconv"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/service"
)

// TemplateFitDevice is one device's row of GET /api/v1/config/template-fit.
type TemplateFitDevice struct {
	ID    uint   `json:"id"`
	Name  string `json:"name"`
	Model string `json:"model"`
	configuration.TemplateFit
}

// GetTemplateFit handles GET /api/v1/config/template-fit?template_id=N: for every known device,
// whether it uses the template and what apply would refuse with it. It contacts no device and
// answers with setting paths and names, never a configured value.
func (h *Handler) GetTemplateFit(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	id, err := strconv.ParseUint(r.URL.Query().Get("template_id"), 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid template ID", nil)
		return
	}

	// The service apply uses: only that one holds the login hooks, and the check depends on them.
	svc := h.Service.ConfigSvc.ConfigurationSvc
	template, err := svc.GetTemplate(uint(id))
	if errors.Is(err, configuration.ErrTemplateNotFound) {
		rw.WriteNotFoundError(w, r, "Template")
		return
	}
	if err != nil {
		h.logger.WithFields(map[string]any{"error": err.Error(), "template_id": id, "component": "api"}).
			Error("Failed to get template")
		rw.WriteInternalError(w, r, err)
		return
	}

	devices, err := h.DB.GetDevices()
	if err != nil {
		h.logger.WithFields(map[string]any{"error": err.Error(), "component": "api"}).Error("Failed to list devices")
		rw.WriteInternalError(w, r, err)
		return
	}

	rows := make([]TemplateFitDevice, 0, len(devices))
	for i := range devices {
		device := &devices[i]
		generation, settingsErr := service.ClientGeneration(device)
		model := service.DeviceModel(device)
		fit, err := svc.FitTemplate(template, configuration.FitDevice{
			ID: device.ID, Model: model, Generation: generation, SettingsUnreadable: settingsErr != nil,
		})
		// A device deleted since the list was read has no row.
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			continue
		}
		if err != nil {
			h.logger.WithFields(map[string]any{"error": err.Error(), "device_id": device.ID, "component": "api"}).
				Error("Failed to check a template against a device")
			rw.WriteInternalError(w, r, err)
			return
		}
		rows = append(rows, TemplateFitDevice{ID: device.ID, Name: device.Name, Model: model, TemplateFit: fit})
	}

	rw.WriteSuccess(w, r, map[string]any{"devices": rows})
}
