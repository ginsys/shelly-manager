package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/gorilla/mux"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/redact"
)

// Template CRUD request/response types

// CreateTemplateRequest represents a request to create a new template
type CreateTemplateRequest struct {
	Name        string                             `json:"name"`
	Description string                             `json:"description,omitempty"`
	Scope       string                             `json:"scope"`
	DeviceType  string                             `json:"device_type,omitempty"`
	Config      *configuration.DeviceConfiguration `json:"config"`
}

// UpdateTemplateRequest represents a request to update a template
type UpdateTemplateRequest struct {
	Name        string                             `json:"name,omitempty"`
	Description string                             `json:"description,omitempty"`
	Config      *configuration.DeviceConfiguration `json:"config,omitempty"`
}

// TemplateResponse represents a template in API responses
type TemplateResponse struct {
	ID          uint                               `json:"id"`
	Name        string                             `json:"name"`
	Description string                             `json:"description,omitempty"`
	Scope       string                             `json:"scope"`
	DeviceType  string                             `json:"device_type,omitempty"`
	Config      *configuration.DeviceConfiguration `json:"config"`
	CreatedAt   string                             `json:"created_at"`
	UpdatedAt   string                             `json:"updated_at"`
	// Secrets redaction indicators
	HasWiFiPassword *bool `json:"has_wifi_password,omitempty"`
	HasMQTTPassword *bool `json:"has_mqtt_password,omitempty"`
	HasAuthPassword *bool `json:"has_auth_password,omitempty"`
	// StoredSecrets lists the JSON path of every secret the template holds, for example
	// "wifi.ap.pass". The flags above cannot tell the two Wi-Fi passwords apart.
	StoredSecrets []string `json:"stored_secrets"`
	// EveryDevice says whether every device takes all the settings. The list and the read of one
	// template carry it, for a template of no one model that holds a setting.
	EveryDevice *configuration.EveryDevice `json:"every_device,omitempty"`
	// IsBase marks the base template. BaseRefused says why a template cannot be it, and is left out
	// where it can. The list, the read of one template and the marking carry both.
	IsBase      bool     `json:"base_template,omitempty"`
	BaseRefused []string `json:"base_refused,omitempty"`
	// Only the list carries these. DeviceCount is the number of devices that use the template, left
	// out where it cannot be known. ModelName names the model of a template of one model.
	DeviceCount *int   `json:"device_count,omitempty"`
	NoSettings  bool   `json:"no_settings,omitempty"`
	ModelName   string `json:"model_name,omitempty"`
}

// applyConfig is the configuration service apply uses: only that one holds the login hooks, which
// the check of every device depends on.
func (h *Handler) applyConfig() *configuration.ConfigurationService {
	if h.Service == nil || h.Service.ConfigSvc == nil {
		return nil
	}
	return h.Service.ConfigSvc.ConfigurationSvc
}

// describeForSetup adds whether every device takes a stored template, and whether it is or can be
// the base template.
func (h *Handler) describeForSetup(resp *TemplateResponse, tmpl *configuration.ServiceConfigTemplate, baseID uint) {
	if svc := h.applyConfig(); svc != nil {
		resp.EveryDevice, resp.BaseRefused = svc.BaseCheck(tmpl)
		resp.IsBase = tmpl.ID == baseID
	}
}

// ListTemplatesResponse represents the response for listing templates
type ListTemplatesResponse struct {
	Templates []TemplateResponse `json:"templates"`
}

// GetNewConfigTemplates handles GET /api/v1/config/templates/new
// This endpoint uses the new ConfigurationService
func (h *Handler) GetNewConfigTemplates(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	// Get scope from query params
	scope := r.URL.Query().Get("scope")

	templates, err := h.ConfigService.ConfigurationSvc.ListTemplates(scope)
	if err != nil {
		h.logger.WithFields(map[string]any{
			"error":     err.Error(),
			"scope":     scope,
			"component": "api",
		}).Error("Failed to list templates")
		rw.WriteInternalError(w, r, err)
		return
	}

	baseID, err := h.ConfigService.ConfigurationSvc.BaseTemplateID()
	if err != nil {
		rw.WriteInternalError(w, r, err)
		return
	}

	// A count that fails leaves the list: it says of each template that the number is not known.
	counts, err := h.ConfigService.ConfigurationSvc.TemplateUseCounts()
	if err != nil {
		h.logger.WithFields(map[string]any{"error": err.Error(), "component": "api"}).
			Warn("Could not count the devices of the templates")
	}

	// Convert to response format with secret redaction
	responses := make([]TemplateResponse, 0, len(templates))
	for _, tmpl := range templates {
		resp := templateToResponse(&tmpl)
		h.describeForSetup(&resp, &tmpl, baseID)
		if counts != nil {
			count := counts[tmpl.ID]
			resp.DeviceCount = &count
		}
		if svc := h.applyConfig(); svc != nil {
			resp.NoSettings = svc.HoldsNoSetting(&tmpl)
		}
		if tmpl.Scope == configuration.ScopeDeviceType {
			resp.ModelName = configuration.DeviceTypeName(tmpl.DeviceType)
		}
		responses = append(responses, resp)
	}

	rw.WriteSuccess(w, r, ListTemplatesResponse{Templates: responses})
}

// GetDeviceTypes handles GET /api/v1/config/device-types: the models a device-type template can name.
func (h *Handler) GetDeviceTypes(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	h.responseWriter().WriteSuccess(w, r, map[string]any{
		"device_types": configuration.SupportedDeviceTypeInfos(),
	})
}

// writeUnknownDeviceType refuses a device-type template that names a model outside the supported
// list, in the same field-error shape the config checks use. It returns true when it refused.
// The check lives here and not in ValidateTemplateScope, which the startup migration and import
// also run: they must never refuse a template that was stored before this check existed.
func writeUnknownDeviceType(rw *apiresp.ResponseWriter, w http.ResponseWriter, r *http.Request, deviceType string) bool {
	if configuration.IsSupportedDeviceType(deviceType) {
		return false
	}
	rw.WriteValidationError(w, r, map[string]any{"fields": []configuration.FieldError{{
		Path:    "device_type",
		Message: "Unknown device type " + deviceType + ". Pick one from GET /api/v1/config/device-types",
	}}})
	return true
}

// CreateNewConfigTemplate handles POST /api/v1/config/templates/new
func (h *Handler) CreateNewConfigTemplate(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	raw, head, err := readTemplateBody(r)
	if err != nil {
		rw.WriteValidationError(w, r, "Invalid JSON request body")
		return
	}
	// An empty type keeps the service's own refusal (ErrDeviceTypeRequired).
	if head.Scope == configuration.ScopeDeviceType && head.DeviceType != "" &&
		writeUnknownDeviceType(rw, w, r, head.DeviceType) {
		return
	}
	if writeConfigFieldErrors(rw, w, r, schemaDeviceType(head.Scope, head.DeviceType), raw, head,
		reflect.TypeOf(CreateTemplateRequest{})) {
		return
	}
	var req CreateTemplateRequest
	if err = json.Unmarshal(raw, &req); err != nil {
		rw.WriteValidationError(w, r, "Invalid JSON request body")
		return
	}

	// Validate required fields
	if strings.TrimSpace(req.Name) == "" {
		rw.WriteValidationError(w, r, "name is required")
		return
	}
	if req.Scope == "" {
		rw.WriteValidationError(w, r, "scope is required (global, group, or device_type)")
		return
	}
	if req.Config == nil {
		rw.WriteValidationError(w, r, "config is required")
		return
	}

	// A new template has nothing stored, so a mask in the body is dropped, never saved.
	restoreMaskedSecrets(req.Config, nil)

	// Marshal config to JSON
	configJSON, err := json.Marshal(req.Config)
	if err != nil {
		rw.WriteInternalError(w, r, err)
		return
	}

	template := &configuration.ServiceConfigTemplate{
		Name:        req.Name,
		Description: req.Description,
		Scope:       req.Scope,
		DeviceType:  req.DeviceType,
		Config:      configJSON,
	}

	if err := h.ConfigService.ConfigurationSvc.CreateTemplate(template); err != nil {
		if errors.Is(err, configuration.ErrInvalidScope) {
			rw.WriteValidationError(w, r, err.Error())
			return
		}
		if errors.Is(err, configuration.ErrDeviceTypeRequired) {
			rw.WriteValidationError(w, r, err.Error())
			return
		}
		if h.writeTemplateNameConflict(w, r, err, req.Name, 0) {
			return
		}
		h.logger.WithFields(map[string]any{
			"error":     err.Error(),
			"name":      req.Name,
			"component": "api",
		}).Error("Failed to create template")
		rw.WriteInternalError(w, r, err)
		return
	}

	h.logger.WithFields(map[string]any{
		"template_id":   template.ID,
		"template_name": template.Name,
		"scope":         template.Scope,
		"component":     "api",
	}).Info("Template created via API")

	rw.WriteCreated(w, r, map[string]any{
		"template": templateToResponse(template),
	})
}

// GetNewConfigTemplate handles GET /api/v1/config/templates/new/{id}
func (h *Handler) GetNewConfigTemplate(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid template ID", nil)
		return
	}

	template, err := h.ConfigService.ConfigurationSvc.GetTemplate(uint(id))
	if err != nil {
		if errors.Is(err, configuration.ErrTemplateNotFound) {
			rw.WriteNotFoundError(w, r, "Template")
			return
		}
		h.logger.WithFields(map[string]any{
			"error":       err.Error(),
			"template_id": id,
			"component":   "api",
		}).Error("Failed to get template")
		rw.WriteInternalError(w, r, err)
		return
	}

	baseID, err := h.ConfigService.ConfigurationSvc.BaseTemplateID()
	if err != nil {
		rw.WriteInternalError(w, r, err)
		return
	}
	resp := templateToResponse(template)
	h.describeForSetup(&resp, template, baseID)
	rw.WriteSuccess(w, r, map[string]any{
		"template": resp,
	})
}

// UpdateNewConfigTemplate handles PUT /api/v1/config/templates/new/{id}
func (h *Handler) UpdateNewConfigTemplate(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid template ID", nil)
		return
	}

	// Get existing template
	existing, err := h.ConfigService.ConfigurationSvc.GetTemplate(uint(id))
	if err != nil {
		if errors.Is(err, configuration.ErrTemplateNotFound) {
			rw.WriteNotFoundError(w, r, "Template")
			return
		}
		rw.WriteInternalError(w, r, err)
		return
	}

	raw, head, err := readTemplateBody(r)
	if err != nil {
		rw.WriteValidationError(w, r, "Invalid JSON request body")
		return
	}
	// Only a type that differs from the stored one is checked, so a template stored with a type
	// outside the list stays editable. The update keeps the stored type either way.
	if existing.Scope == configuration.ScopeDeviceType && head.DeviceType != "" &&
		head.DeviceType != existing.DeviceType && writeUnknownDeviceType(rw, w, r, head.DeviceType) {
		return
	}
	if writeConfigFieldErrors(rw, w, r, schemaDeviceType(existing.Scope, existing.DeviceType), raw, head,
		reflect.TypeOf(UpdateTemplateRequest{})) {
		return
	}
	var req UpdateTemplateRequest
	if err = json.Unmarshal(raw, &req); err != nil {
		rw.WriteValidationError(w, r, "Invalid JSON request body")
		return
	}

	// Apply updates
	if req.Name != "" {
		existing.Name = req.Name
	}
	if req.Description != "" {
		existing.Description = req.Description
	}
	if req.Config != nil {
		// The client read the template without its secrets: a mask or an omitted secret keeps the
		// stored value, and only an explicit "" or null clears it.
		var stored configuration.DeviceConfiguration
		if len(existing.Config) > 0 {
			if err := json.Unmarshal(existing.Config, &stored); err != nil {
				rw.WriteInternalError(w, r, err)
				return
			}
		}
		removed, nullErr := wrappedNullSecretPaths(raw, "config")
		if nullErr != nil {
			rw.WriteValidationError(w, r, "Invalid JSON request body: "+nullErr.Error())
			return
		}
		if refusal := lostActionAddresses(req.Config, &stored, removed, "template"); refusal != "" {
			// The sentence is the message itself: a page does not show a detail that is only text.
			rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeValidationFailed, refusal, nil)
			return
		}
		restoreMaskedSecrets(req.Config, &stored)
		keepOmittedSecrets(req.Config, &stored, removed)
		for path := range removed {
			configuration.DropEmptied(req.Config, strings.Split(path, "."))
		}

		configJSON, err := json.Marshal(req.Config)
		if err != nil {
			rw.WriteInternalError(w, r, err)
			return
		}
		existing.Config = configJSON
	}

	if err := h.ConfigService.ConfigurationSvc.UpdateTemplate(existing); err != nil {
		if errors.Is(err, configuration.ErrTemplateNotFound) {
			rw.WriteNotFoundError(w, r, "Template")
			return
		}
		if h.writeTemplateNameConflict(w, r, err, existing.Name, existing.ID) {
			return
		}
		h.logger.WithFields(map[string]any{
			"error":       err.Error(),
			"template_id": id,
			"component":   "api",
		}).Error("Failed to update template")
		rw.WriteInternalError(w, r, err)
		return
	}

	// Get count of affected devices
	affected, _ := h.ConfigService.ConfigurationSvc.GetAffectedDevices(uint(id))

	h.logger.WithFields(map[string]any{
		"template_id":      id,
		"template_name":    existing.Name,
		"affected_devices": len(affected),
		"component":        "api",
	}).Info("Template updated via API")

	rw.WriteSuccess(w, r, map[string]any{
		"template":         templateToResponse(existing),
		"affected_devices": len(affected),
	})
}

// MarkBaseTemplate handles PUT /api/v1/config/templates/new/{id}/base
func (h *Handler) MarkBaseTemplate(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	id, err := strconv.ParseUint(mux.Vars(r)["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid template ID", nil)
		return
	}
	svc := h.applyConfig()
	if svc == nil {
		rw.WriteInternalError(w, r, errors.New("no configuration service"))
		return
	}

	template, err := svc.GetTemplate(uint(id))
	var previous string
	if err == nil {
		previous, err = svc.MarkBaseTemplate(template)
	}
	var notBase *configuration.NotBaseError
	switch {
	case errors.Is(err, configuration.ErrTemplateNotFound):
		rw.WriteNotFoundError(w, r, "Template")
		return
	case errors.As(err, &notBase):
		rw.WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict,
			"This template cannot be the base template", map[string]any{"reasons": notBase.Reasons})
		return
	case err != nil:
		rw.WriteInternalError(w, r, err)
		return
	}

	resp := templateToResponse(template)
	h.describeForSetup(&resp, template, template.ID)
	body := map[string]any{"template": resp}
	if previous != "" {
		body["previous"] = previous
	}
	rw.WriteSuccess(w, r, body)
}

// UnmarkBaseTemplate handles DELETE /api/v1/config/templates/new/{id}/base
func (h *Handler) UnmarkBaseTemplate(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	id, err := strconv.ParseUint(mux.Vars(r)["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid template ID", nil)
		return
	}
	if err := h.ConfigService.ConfigurationSvc.UnmarkBaseTemplate(uint(id)); err != nil {
		rw.WriteInternalError(w, r, err)
		return
	}
	rw.WriteNoContent(w, r)
}

// DeleteNewConfigTemplate handles DELETE /api/v1/config/templates/new/{id}
func (h *Handler) DeleteNewConfigTemplate(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid template ID", nil)
		return
	}

	if err := h.ConfigService.ConfigurationSvc.DeleteTemplate(uint(id)); err != nil {
		if errors.Is(err, configuration.ErrTemplateNotFound) {
			rw.WriteNotFoundError(w, r, "Template")
			return
		}
		if errors.Is(err, configuration.ErrTemplateAssigned) {
			// Get the affected devices for the error details
			affected, _ := h.ConfigService.ConfigurationSvc.GetAffectedDevices(uint(id))
			rw.WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict,
				"Cannot delete template: assigned to devices",
				map[string]any{"device_count": len(affected)})
			return
		}
		h.logger.WithFields(map[string]any{
			"error":       err.Error(),
			"template_id": id,
			"component":   "api",
		}).Error("Failed to delete template")
		rw.WriteInternalError(w, r, err)
		return
	}

	h.logger.WithFields(map[string]any{
		"template_id": id,
		"component":   "api",
	}).Info("Template deleted via API")

	rw.WriteNoContent(w, r)
}

// maxTemplateBodyBytes bounds a template create or update request body.
const maxTemplateBodyBytes = 1 << 20

// templateHead holds the fields of a template request that schema validation needs. Config is
// the raw body, before DeviceConfiguration decoding drops keys or refuses a wrong type.
type templateHead struct {
	Scope      string                 `json:"scope"`
	DeviceType string                 `json:"device_type"`
	Config     map[string]interface{} `json:"config"`
	// RawConfig is the config value as sent, for the key check.
	RawConfig json.RawMessage `json:"-"`
}

// readTemplateBody reads a template request body. It returns the raw bytes, for the typed
// request, and its head, for schema validation.
func readTemplateBody(r *http.Request) ([]byte, templateHead, error) {
	var head templateHead
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxTemplateBodyBytes+1))
	if err != nil {
		return nil, head, err
	}
	if len(raw) > maxTemplateBodyBytes {
		return nil, head, errors.New("request body too large")
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, head, err
	}
	var rawConfig struct {
		Config json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(raw, &rawConfig); err != nil {
		return nil, head, err
	}
	head.RawConfig = rawConfig.Config
	return raw, head, nil
}

// schemaDeviceType names the device schema a template body is checked against: the template's
// model for a device_type template, every section for a global or group template.
func schemaDeviceType(scope, deviceType string) string {
	if scope == configuration.ScopeDeviceType {
		return deviceType
	}
	return ""
}

// writeConfigFieldErrors checks a template request body. It refuses a repeated or miscased
// request key, then the keys of the config against the stored configuration, which is the body
// that CreateTemplateRequest and UpdateTemplateRequest decode and store, then the values of
// config against the device schema of deviceType. If anything fails, it writes a validation
// error whose details list each field, and returns true.
func writeConfigFieldErrors(rw *apiresp.ResponseWriter, w http.ResponseWriter, r *http.Request,
	deviceType string, raw []byte, head templateHead, request reflect.Type) bool {
	fieldErrs := configuration.CheckRequestKeys(raw, request)
	fieldErrs = append(fieldErrs, configuration.CheckConfigKeys(head.RawConfig)...)
	fieldErrs = append(fieldErrs, configuration.ValidateConfigBody(deviceType, head.Config)...)
	if len(fieldErrs) == 0 {
		return false
	}
	sort.SliceStable(fieldErrs, func(i, j int) bool { return fieldErrs[i].Path < fieldErrs[j].Path })
	rw.WriteValidationError(w, r, map[string]any{"fields": fieldErrs})
	return true
}

// templateToResponse converts a ServiceConfigTemplate to TemplateResponse
// This function handles secret redaction
func templateToResponse(tmpl *configuration.ServiceConfigTemplate) TemplateResponse {
	resp := TemplateResponse{
		ID:            tmpl.ID,
		Name:          tmpl.Name,
		Description:   tmpl.Description,
		Scope:         tmpl.Scope,
		DeviceType:    tmpl.DeviceType,
		CreatedAt:     tmpl.CreatedAt.Format("2006-01-02T15:04:05Z"),
		UpdatedAt:     tmpl.UpdatedAt.Format("2006-01-02T15:04:05Z"),
		StoredSecrets: []string{},
	}

	// Parse config and redact secrets
	if len(tmpl.Config) > 0 {
		var config configuration.DeviceConfiguration
		if err := json.Unmarshal(tmpl.Config, &config); err == nil {
			// Check for secrets and set indicators
			hasWiFiPass := hasWiFiPassword(&config)
			hasMQTTPass := hasMQTTPassword(&config)
			hasAuthPass := hasAuthPassword(&config)

			if hasWiFiPass {
				resp.HasWiFiPassword = &hasWiFiPass
			}
			if hasMQTTPass {
				resp.HasMQTTPassword = &hasMQTTPass
			}
			if hasAuthPass {
				resp.HasAuthPassword = &hasAuthPass
			}

			resp.StoredSecrets = storedSecretPaths(&config)

			// Redact secrets before returning. An empty password holds no secret: where apply writes the
			// field on no model, it stays so that the form can offer to remove it. A live one does not, or
			// a body sent back would clear a password saved meanwhile.
			var dead []secretSlot
			for path, slot := range secretSlots(&config) {
				if !strings.HasPrefix(path, "actions.") && !configuration.ApplyWrites(path) &&
					slot.present() && slot.get() == "" {
					dead = append(dead, slot)
				}
			}
			redactSecrets(&config)
			for _, slot := range dead {
				slot.put("")
			}
			resp.Config = &config
		}
	}

	return resp
}

func hasWiFiPassword(config *configuration.DeviceConfiguration) bool {
	if config.WiFi == nil {
		return false
	}
	return savedPassword(config.WiFi.Password) ||
		config.WiFi.AccessPoint != nil && savedPassword(config.WiFi.AccessPoint.Password)
}

// savedPassword reports whether there is a password to use: a lost one is none.
func savedPassword(password *string) bool {
	return password != nil && *password != "" && !seal.Gone(*password)
}

// hasMQTTPassword checks if config has MQTT password set
func hasMQTTPassword(config *configuration.DeviceConfiguration) bool {
	if config.MQTT == nil {
		return false
	}
	return savedPassword(config.MQTT.Password)
}

// hasAuthPassword checks if config has auth password set
func hasAuthPassword(config *configuration.DeviceConfiguration) bool {
	if config.Auth == nil {
		return false
	}
	return savedPassword(config.Auth.Password)
}

// secretMask stands in for a secret that is set. It lets a client tell "has a password" from "has
// none" (a form that requires one) without ever receiving the value.
const secretMask = redact.Placeholder

// secretSlot reads and writes one secret of a configuration. Setting "" clears it.
type secretSlot struct {
	get func() string
	set func(string)
	// present is true when the body names the secret at all: an omitted secret is nil, an empty
	// one is not.
	present func() bool
	// put stores v even when it is "", where set("") removes a pointer secret. An empty override
	// secret is a value: it keeps beating the secret of a template.
	put func(string)
	// list and setList are set on a URL list slot only. They hand the list over as it is, where the
	// string of get cannot tell the list [""] from the empty list.
	list    func() *[]string
	setList func(*[]string)
}

// carryStored gives slot the value of the stored slot old. A URL list is copied as it is, so a
// stored list that apply refuses (an empty URL) is not turned into a clear on its way.
func carryStored(slot, old secretSlot) {
	if slot.setList != nil && old.list != nil && old.list() != nil {
		kept := slices.Clone(*old.list())
		slot.setList(&kept)
		return
	}
	slot.put(old.get())
}

func ptrSlot(p **string) secretSlot {
	return secretSlot{
		present: func() bool { return *p != nil },
		put:     func(v string) { *p = &v },
		get: func() string {
			if *p == nil {
				return ""
			}
			return **p
		},
		set: func(v string) {
			if v == "" {
				*p = nil
				return
			}
			*p = &v
		},
	}
}

// secretSlots lists every secret of a configuration by its JSON path. A section that is absent has
// no slot. Redacting, masking and restoring all walk this one list, so a new secret field is added
// in one place, and secret_invariant_test.go fails for a field named like a secret that is not here.
func secretSlots(config *configuration.DeviceConfiguration) map[string]secretSlot {
	slots := map[string]secretSlot{}
	if config == nil {
		return slots
	}
	if config.WiFi != nil {
		slots["wifi.password"] = ptrSlot(&config.WiFi.Password)
		if ap := config.WiFi.AccessPoint; ap != nil {
			slots["wifi.ap.pass"] = ptrSlot(&ap.Password)
			slots["wifi.ap.key"] = ptrSlot(&ap.Key)
		}
	}
	if config.MQTT != nil {
		slots["mqtt.pass"] = ptrSlot(&config.MQTT.Password)
	}
	if config.Auth != nil {
		slots["auth.pass"] = ptrSlot(&config.Auth.Password)
	}
	if config.Network != nil && config.Network.WiFi != nil {
		if sta := config.Network.WiFi.STA; sta != nil {
			slots["network.wifi.sta.pass"] = ptrSlot(&sta.Password)
		}
		if ap := config.Network.WiFi.AP; ap != nil {
			slots["network.wifi.ap.pass"] = ptrSlot(&ap.Password)
		}
	}
	addActionSlots(slots, config)
	return slots
}

// urlListSlot is the slot of an action's URL list. The list reads as one string so that the slot
// walks (mask, redact, restore) work on it unchanged: no list is "", one URL is that URL, several
// are joined by a newline (a URL holds none, apply refuses one that does). The mask is a one-element
// list, however long the list it stands for. set("") removes the list, which stays unset; put("")
// stores an empty list, the explicit clear a device must keep.
func urlListSlot(p **[]string) secretSlot {
	store := func(v string) {
		urls := strings.Split(v, "\n")
		*p = &urls
	}
	return secretSlot{
		present: func() bool { return *p != nil },
		list:    func() *[]string { return *p },
		setList: func(v *[]string) { *p = v },
		get: func() string {
			if *p == nil {
				return ""
			}
			return strings.Join(**p, "\n")
		},
		set: func(v string) {
			if v == "" {
				*p = nil
				return
			}
			store(v)
		},
		put: func(v string) {
			if v == "" {
				empty := []string{}
				*p = &empty
				return
			}
			store(v)
		},
	}
}

// addActionSlots adds one slot per action entry, so every entry is masked whatever its identity. The
// key is the identity where it is unique in the config. Where two entries share one (stored data can:
// only apply refuses it), each gets the key with its list position, and a key like that is never
// restored, because no stored entry can be told apart from its twin.
func addActionSlots(slots map[string]secretSlot, config *configuration.DeviceConfiguration) {
	if config.Actions == nil {
		return
	}
	entries := *config.Actions
	for i, key := range configuration.ActionSlotKeys(entries) {
		slots[key] = urlListSlot(&entries[i].SecretURLs)
	}
}

// actionNullMark names the list of the action at a position of the body, as matchSecretNulls finds it
// there. The slot key of an action holds its identity, which only the decoded body can tell.
func actionNullMark(position int) string { return "actions#" + strconv.Itoa(position) }

// restorableSlot reports whether the stored slot at path may hand its value to an incoming one. An
// action whose identity is shared by two entries on either side has no counterpart to restore from.
func restorableSlot(path string) bool {
	return !strings.Contains(path, configuration.DuplicateActionSlotMark)
}

// lostActionAddresses says why a save would drop stored action addresses without naming them, or ""
// when it would not. An action listed twice, stored or sent, cannot be paired by name and number, so
// where its stored entries hold an address, each entry sent for it must send its list or null. It
// reads the body as sent: run it before restoreMaskedSecrets. where names what is stored.
func lostActionAddresses(incoming, stored *configuration.DeviceConfiguration, removed map[string]bool, where string) string {
	if incoming == nil || incoming.Actions == nil || stored == nil || stored.Actions == nil {
		return ""
	}
	type action struct {
		name  string
		index int
	}
	held, storedCount, sentCount := map[action]bool{}, map[action]int{}, map[action]int{}
	for _, entry := range *stored.Actions {
		id := action{entry.Name, entry.Index}
		storedCount[id]++
		held[id] = held[id] || (entry.SecretURLs != nil &&
			slices.ContainsFunc(*entry.SecretURLs, func(url string) bool { return url != "" }))
	}
	for _, entry := range *incoming.Actions {
		sentCount[action{entry.Name, entry.Index}]++
	}
	for i, entry := range *incoming.Actions {
		id := action{entry.Name, entry.Index}
		list := urlListSlot(&entry.SecretURLs)
		named := removed[actionNullMark(i)] ||
			(list.present() && !slices.Contains(strings.Split(list.get(), "\n"), secretMask))
		if held[id] && !named && (storedCount[id] > 1 || sentCount[id] > 1) {
			return fmt.Sprintf("The stored addresses of the action %s (number %d) cannot be kept, because it "+
				"is listed more than once, in the stored %s or in this save. List it once and type its "+
				"addresses again in \"secret_urls\", or set \"secret_urls\": null to save it without them. "+
				"Nothing was saved.", id.name, id.index, where)
		}
	}
	return ""
}

// maskSecrets replaces each secret that is set with secretMask. A secret that is absent or empty
// stays as it is.
func maskSecrets(config *configuration.DeviceConfiguration) {
	for _, slot := range secretSlots(config) {
		if slot.get() != "" {
			slot.set(secretMask)
		}
	}
}

// redactSecrets removes every secret.
func redactSecrets(config *configuration.DeviceConfiguration) {
	for path, slot := range secretSlots(config) {
		// An empty URL list is the explicit clear. It holds no secret, and removing it would turn
		// "no URLs" into "leave alone".
		if strings.HasPrefix(path, "actions.") && slot.present() && slot.get() == "" {
			continue
		}
		slot.set("")
	}
}

// restoreMaskedSecrets answers a client that sends back what maskSecrets gave it. A secret that
// arrives as the mask becomes the stored value, or nothing when none is stored: the mask itself is
// never stored. Any other value is a new secret and stays as sent.
func restoreMaskedSecrets(incoming, stored *configuration.DeviceConfiguration) {
	storedSlots := secretSlots(stored)
	for path, slot := range secretSlots(incoming) {
		if slot.get() != secretMask {
			// A URL list that mixes the mask with other lines cannot be stored: the mask stands for a
			// list the client no longer holds. The list is dropped as not sent, so the stored one stays.
			if strings.HasPrefix(path, "actions.") && slices.Contains(strings.Split(slot.get(), "\n"), secretMask) {
				slot.set("")
			}
			continue
		}
		kept := ""
		if old, ok := storedSlots[path]; ok && restorableSlot(path) {
			if slot.setList != nil && old.list != nil && old.list() != nil {
				// A stored URL list comes back as the list it is, not through its string form, which
				// would split a URL that holds a newline into two.
				carryStored(slot, old)
				continue
			}
			kept = old.get()
		}
		slot.set(kept)
	}
}

// storedSecretPaths lists the path of every secret that is set, sorted.
func storedSecretPaths(config *configuration.DeviceConfiguration) []string {
	paths := []string{}
	for path, slot := range secretSlots(config) {
		if v := slot.get(); v != "" && !seal.Gone(v) {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	return paths
}

// allSecretPaths lists every secret path that secretSlots can return, sorted.
func allSecretPaths() []string {
	all := &configuration.DeviceConfiguration{}
	for _, section := range []string{"wifi.ap.", "mqtt.", "auth.", "network.wifi.sta.", "network.wifi.ap."} {
		ensureSecretSection(all, section)
	}
	paths := make([]string, 0, len(secretSlots(all)))
	for path := range secretSlots(all) {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

// nullSecretPaths names the secrets that a raw configuration body sets to JSON null. A decoded
// struct cannot tell null from omitted, so the raw text is read. Null means "remove this secret":
// an override stops pinning it and inherits the template secret again (RFC 7396, the merge patch
// convention). It also clears a plain-string password, which "" cannot.
//
// A key that appears twice in one object, in any casing, is an error: the decoder and this reading
// could not agree on which member counts, so the caller answers 400 and saves nothing.
func nullSecretPaths(raw []byte) (map[string]bool, error) {
	if strings.TrimSpace(string(raw)) == "" {
		return nil, nil
	}
	found, err := configuration.NullPaths(raw)
	if err != nil {
		return nil, err
	}
	return matchSecretNulls(found), nil
}

// wrappedNullSecretPaths does the same for a body that holds the configuration under one member,
// such as {"config": {...}}. It reads the whole body, so a wrapper member that appears twice is
// refused too: the decoder merges both copies, and reading only one would miss a null in the other.
func wrappedNullSecretPaths(raw []byte, member string) (map[string]bool, error) {
	if strings.TrimSpace(string(raw)) == "" {
		return nil, nil
	}
	found, err := configuration.NullPaths(raw)
	if err != nil {
		return nil, err
	}
	inner := make([][]string, 0, len(found))
	for _, path := range found {
		if len(path) > 1 && strings.EqualFold(path[0], member) {
			inner = append(inner, path[1:])
		}
	}
	return matchSecretNulls(inner), nil
}

// matchSecretNulls turns the null paths of a body into the secret slots they reset.
func matchSecretNulls(found [][]string) map[string]bool {
	// The decoder matches keys by case folding, so "PASS" fills the same field as "pass". Match
	// the same way, or a null under another casing would be missed and the secret kept.
	nulls := map[string]bool{}
	for _, secret := range allSecretPaths() {
		want := strings.Split(secret, ".")
		for _, path := range found {
			if len(path) != len(want) {
				continue
			}
			same := true
			for i := range want {
				if !strings.EqualFold(path[i], want[i]) {
					same = false
					break
				}
			}
			if same {
				nulls[secret] = true
			}
		}
	}
	// The actions are a list, so the null of an entry's URL list is found by its position.
	for _, path := range found {
		if len(path) != 3 || !strings.EqualFold(path[0], "actions") || !strings.EqualFold(path[2], "secret_urls") {
			continue
		}
		if position, err := strconv.Atoi(path[1]); err == nil {
			nulls[actionNullMark(position)] = true
		}
	}
	return nulls
}

// keepOmittedSecrets answers a client that read a body without its secrets and sends it back
// edited. A secret the incoming body leaves out keeps its stored value, whether or not the section
// around it is there. An explicit empty string is a value and clears the secret, and a stored
// empty secret is kept as empty, so it still beats the secret of a template. A path in removed was
// sent as null: it is not kept. Run it after restoreMaskedSecrets, so a mask has already become the
// stored value.
func keepOmittedSecrets(incoming, stored *configuration.DeviceConfiguration, removed map[string]bool) {
	if incoming == nil {
		return
	}
	removed = actionRemovals(incoming, removed)
	storedSlots := secretSlots(stored)
	for path, old := range storedSlots {
		if old.present() && !removed[path] {
			ensureSecretSection(incoming, path)
		}
	}
	for path, slot := range secretSlots(incoming) {
		if old, ok := storedSlots[path]; ok && restorableSlot(path) && old.present() && !slot.present() && !removed[path] {
			carryStored(slot, old)
		}
	}
}

// actionRemovals adds to removed the slot key of each action whose URL list was sent as null. A null
// is found by the position of the entry in the body, and the key of an entry holds its identity,
// which only the decoded body can tell.
func actionRemovals(incoming *configuration.DeviceConfiguration, removed map[string]bool) map[string]bool {
	if incoming.Actions == nil {
		return removed
	}
	gone := map[string]bool{}
	for path := range removed {
		gone[path] = removed[path]
	}
	for i, key := range configuration.ActionSlotKeys(*incoming.Actions) {
		if removed[actionNullMark(i)] {
			gone[key] = true
		}
	}
	return gone
}

// keepOmittedActionURLs is keepOmittedSecrets for the action lists alone, for a patch: the other
// sections of a patch are merged by the service and stay as they are sent. An action that the patch
// sends without its URL list keeps the stored list, the same as a full body does, unless the list
// was sent as null.
func keepOmittedActionURLs(incoming, stored *configuration.DeviceConfiguration, removed map[string]bool) {
	if incoming == nil || stored == nil || incoming.Actions == nil || stored.Actions == nil {
		return
	}
	removed = actionRemovals(incoming, removed)
	storedSlots := secretSlots(stored)
	for path, slot := range secretSlots(incoming) {
		if !strings.HasPrefix(path, "actions.") || !restorableSlot(path) || slot.present() || removed[path] {
			continue
		}
		if old, ok := storedSlots[path]; ok && old.present() {
			carryStored(slot, old)
		}
	}
}

// ensureSecretSection creates the sections on the way to the secret at path, so that its slot
// exists in config. An action's list needs no section: its entry is the client's own, and an entry
// the client dropped stays dropped, so no case creates one.
func ensureSecretSection(config *configuration.DeviceConfiguration, path string) {
	switch {
	case strings.HasPrefix(path, "wifi."):
		if config.WiFi == nil {
			config.WiFi = &configuration.WiFiConfiguration{}
		}
		if strings.HasPrefix(path, "wifi.ap.") && config.WiFi.AccessPoint == nil {
			config.WiFi.AccessPoint = &configuration.AccessPointConfig{}
		}
	case strings.HasPrefix(path, "mqtt."):
		if config.MQTT == nil {
			config.MQTT = &configuration.MQTTConfiguration{}
		}
	case strings.HasPrefix(path, "auth."):
		if config.Auth == nil {
			config.Auth = &configuration.AuthConfiguration{}
		}
	case strings.HasPrefix(path, "network.wifi."):
		if config.Network == nil {
			config.Network = &configuration.NetworkConfiguration{}
		}
		if config.Network.WiFi == nil {
			config.Network.WiFi = &configuration.TypedWiFiConfig{}
		}
		if strings.HasPrefix(path, "network.wifi.sta.") && config.Network.WiFi.STA == nil {
			config.Network.WiFi.STA = &configuration.WiFiSTAConfig{}
		}
		if strings.HasPrefix(path, "network.wifi.ap.") && config.Network.WiFi.AP == nil {
			config.Network.WiFi.AP = &configuration.WiFiAPConfig{}
		}
	}
}
