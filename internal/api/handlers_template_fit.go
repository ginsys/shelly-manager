package api

import (
	"errors"
	"net/http"
	"strconv"

	"gorm.io/gorm"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/service"
)

// TemplateFitDevice is one device's row of GET /api/v1/config/template-fit.
type TemplateFitDevice struct {
	ID    uint   `json:"id"`
	Name  string `json:"name"`
	Model string `json:"model"`
	configuration.TemplateFit
}

// TemplateFitTemplate is one template's row of GET /api/v1/config/template-fit?device_id=N.
type TemplateFitTemplate struct {
	ID         uint   `json:"id"`
	Name       string `json:"name"`
	DeviceType string `json:"device_type,omitempty"`
	configuration.TemplateFit
}

// fitDevice is what the check reads of a device: its generation and model as apply reads them.
func fitDevice(device *database.Device) configuration.FitDevice {
	generation, settingsErr := service.ClientGeneration(device)
	return configuration.FitDevice{
		ID: device.ID, Model: service.DeviceModel(device), Generation: generation, SettingsUnreadable: settingsErr != nil,
	}
}

// withReadings gives each device its stored reading, which shows what its firmware has. All are read
// in one go.
func (h *Handler) withReadings(devices []configuration.FitDevice) error {
	ids := make([]uint, len(devices))
	for i := range devices {
		ids[i] = devices[i].ID
	}
	readings, err := h.ConfigService.StoredReadings(ids)
	if err != nil {
		return err
	}
	for i := range devices {
		devices[i].Reading = readings[devices[i].ID]
	}
	return nil
}

// GetTemplateFit handles GET /api/v1/config/template-fit. With template_id it answers, for every
// known device, whether it uses that template and what apply would refuse with it. With device_id it
// answers the same for every template on that one device. It contacts no device and answers with
// setting paths and names, never a configured value.
func (h *Handler) GetTemplateFit(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	query := r.URL.Query()
	if query.Has("template_id") == query.Has("device_id") {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Give either template_id or device_id", nil)
		return
	}
	if query.Has("device_id") {
		h.writeDeviceFit(w, r, query.Get("device_id"))
		return
	}

	id, err := strconv.ParseUint(query.Get("template_id"), 10, 32)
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

	asRead := make([]configuration.FitDevice, len(devices))
	for i := range devices {
		asRead[i] = fitDevice(&devices[i])
	}
	if err := h.withReadings(asRead); err != nil {
		h.logger.WithFields(map[string]any{"error": err.Error(), "component": "api"}).Error("Failed to get the stored readings")
		rw.WriteInternalError(w, r, err)
		return
	}

	rows := make([]TemplateFitDevice, 0, len(devices))
	for i := range devices {
		device := &devices[i]
		fit, err := svc.FitTemplate(template, asRead[i])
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
		rows = append(rows, TemplateFitDevice{ID: device.ID, Name: device.Name, Model: asRead[i].Model, TemplateFit: fit})
	}

	rw.WriteSuccess(w, r, map[string]any{"devices": rows})
}

// writeDeviceFit answers with one row for each template: the check of the template page, seen from
// the device.
func (h *Handler) writeDeviceFit(w http.ResponseWriter, r *http.Request, deviceID string) {
	rw := h.responseWriter()

	id, err := strconv.ParseUint(deviceID, 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}
	device, err := h.DB.GetDevice(uint(id))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		rw.WriteNotFoundError(w, r, "Device")
		return
	}
	if err != nil {
		h.logger.WithFields(map[string]any{"error": err.Error(), "device_id": id, "component": "api"}).
			Error("Failed to get device")
		rw.WriteInternalError(w, r, err)
		return
	}

	svc := h.Service.ConfigSvc.ConfigurationSvc
	templates, err := svc.ListTemplates("")
	if err != nil {
		h.logger.WithFields(map[string]any{"error": err.Error(), "component": "api"}).Error("Failed to list templates")
		rw.WriteInternalError(w, r, err)
		return
	}

	asRead := []configuration.FitDevice{fitDevice(device)}
	if err := h.withReadings(asRead); err != nil {
		h.logger.WithFields(map[string]any{"error": err.Error(), "device_id": id, "component": "api"}).
			Error("Failed to get the stored reading")
		rw.WriteInternalError(w, r, err)
		return
	}
	rows := make([]TemplateFitTemplate, 0, len(templates))
	for i := range templates {
		template := &templates[i]
		fit, err := svc.FitTemplate(template, asRead[0])
		// A device deleted since it was read has no rows.
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			rw.WriteNotFoundError(w, r, "Device")
			return
		}
		if err != nil {
			h.logger.WithFields(map[string]any{"error": err.Error(), "device_id": id, "template_id": template.ID, "component": "api"}).
				Error("Failed to check a template against a device")
			rw.WriteInternalError(w, r, err)
			return
		}
		row := TemplateFitTemplate{ID: template.ID, Name: template.Name, TemplateFit: fit}
		// A template of all models can hold a model name; it is not made for that one.
		if template.Scope == configuration.ScopeDeviceType {
			row.DeviceType = template.DeviceType
		}
		rows = append(rows, row)
	}

	rw.WriteSuccess(w, r, map[string]any{"templates": rows})
}
