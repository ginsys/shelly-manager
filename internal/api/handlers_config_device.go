package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"syscall"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/service"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

var (
	_ = json.Marshal
)

type SetDeviceTemplatesRequest struct {
	TemplateIDs []uint `json:"template_ids"`
}

type DeviceTemplatesResponse struct {
	Templates   []TemplateResponse `json:"templates"`
	TemplateIDs []uint             `json:"template_ids"`
}

type DeviceOverridesRequest struct {
	Overrides *configuration.DeviceConfiguration `json:"overrides"`
}

type DesiredConfigResponse struct {
	Config  *configuration.DeviceConfiguration `json:"config"`
	Sources map[string]string                  `json:"sources"`
	// Inherited is what the device falls back to without its overrides: the template layers
	// alone, with the template each value comes from. A field that a template and an override
	// both set shows only the override in Config. Secrets that are set show as a mask.
	Inherited        *configuration.DeviceConfiguration `json:"inherited"`
	InheritedSources map[string]string                  `json:"inherited_sources"`
	// Comparison is Config against the last stored reading of the device, line by line. It holds
	// no secret.
	Comparison *configuration.KeptComparison `json:"comparison"`
}

type ConfigApplyResponse struct {
	Success        bool `json:"success"`
	AppliedCount   int  `json:"applied_count"`
	FailedCount    int  `json:"failed_count"`
	RequiresReboot bool `json:"requires_reboot"`
	// Unconfirmed: a Wi-Fi write changed the station network and the device stopped answering, so
	// it may be on another network. Neither a success nor a failure; the device stays pending.
	Unconfirmed bool     `json:"unconfirmed"`
	Failures    []string `json:"failures,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
	// NotSent names the settings a Gen1 device does not report, which were not written.
	NotSent *configuration.NotSent `json:"not_sent,omitempty"`
}

type ConfigStatusResponse struct {
	DeviceID       uint `json:"device_id"`
	ConfigApplied  bool `json:"config_applied"`
	HasOverrides   bool `json:"has_overrides"`
	TemplateCount  int  `json:"template_count"`
	PendingChanges bool `json:"pending_changes"`
}

type ConfigVerifyResponse struct {
	Match       bool                  `json:"match"`
	Differences []ConfigDifferenceDTO `json:"differences,omitempty"`
}

type ConfigDifferenceDTO struct {
	Path     string `json:"path"`
	Expected any    `json:"expected"`
	Actual   any    `json:"actual"`
}

func (h *Handler) GetDeviceNewTemplates(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	templates, err := h.ConfigService.ConfigurationSvc.GetDeviceTemplates(uint(id))
	if err != nil {
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			rw.WriteNotFoundError(w, r, "Device")
			return
		}
		h.logger.WithFields(map[string]any{
			"error":     err.Error(),
			"device_id": id,
			"component": "api",
		}).Error("Failed to get device templates")
		rw.WriteInternalError(w, r, err)
		return
	}

	templateIDs := make([]uint, len(templates))
	responses := make([]TemplateResponse, len(templates))
	for i, tmpl := range templates {
		templateIDs[i] = tmpl.ID
		responses[i] = templateToResponse(&tmpl)
	}

	rw.WriteSuccess(w, r, DeviceTemplatesResponse{
		Templates:   responses,
		TemplateIDs: templateIDs,
	})
}

func (h *Handler) SetDeviceNewTemplates(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	var req SetDeviceTemplatesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		rw.WriteValidationError(w, r, "Invalid JSON request body")
		return
	}

	if err := h.ConfigService.ConfigurationSvc.SetDeviceTemplates(uint(id), req.TemplateIDs); err != nil {
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			rw.WriteNotFoundError(w, r, "Device")
			return
		}
		if errors.Is(err, configuration.ErrTemplateIDsNotFound) {
			rw.WriteValidationError(w, r, err.Error())
			return
		}
		h.logger.WithFields(map[string]any{
			"error":     err.Error(),
			"device_id": id,
			"component": "api",
		}).Error("Failed to set device templates")
		rw.WriteInternalError(w, r, err)
		return
	}

	templates, _ := h.ConfigService.ConfigurationSvc.GetDeviceTemplates(uint(id))
	desiredConfig, sources, _ := h.ConfigService.ConfigurationSvc.GetDesiredConfig(uint(id))
	inherited, inheritedSources, _ := h.ConfigService.ConfigurationSvc.GetInheritedConfig(uint(id))
	// Both configurations are secret-bearing: the desired one is redacted, the inherited one shows
	// a set secret as the mask. Both helpers accept nil.
	redactSecrets(desiredConfig)
	maskSecrets(inherited)

	templateIDs := make([]uint, len(templates))
	responses := make([]TemplateResponse, len(templates))
	for i, tmpl := range templates {
		templateIDs[i] = tmpl.ID
		responses[i] = templateToResponse(&tmpl)
	}

	rw.WriteSuccess(w, r, map[string]any{
		"templates":         responses,
		"template_ids":      templateIDs,
		"desired_config":    desiredConfig,
		"sources":           sources,
		"inherited":         inherited,
		"inherited_sources": inheritedSources,
	})
}

func (h *Handler) AddDeviceNewTemplate(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	deviceID, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	templateID, err := strconv.ParseUint(vars["templateId"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid template ID", nil)
		return
	}

	position := -1
	if posStr := r.URL.Query().Get("position"); posStr != "" {
		if pos, parseErr := strconv.Atoi(posStr); parseErr == nil {
			position = pos
		}
	}

	if err := h.ConfigService.ConfigurationSvc.AddTemplateToDevice(uint(deviceID), uint(templateID), position); err != nil {
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			rw.WriteNotFoundError(w, r, "Device")
			return
		}
		if errors.Is(err, configuration.ErrTemplateNotFound) {
			rw.WriteNotFoundError(w, r, "Template")
			return
		}
		rw.WriteInternalError(w, r, err)
		return
	}

	templates, _ := h.ConfigService.ConfigurationSvc.GetDeviceTemplates(uint(deviceID))
	responses := make([]TemplateResponse, len(templates))
	for i, tmpl := range templates {
		responses[i] = templateToResponse(&tmpl)
	}

	rw.WriteSuccess(w, r, map[string]any{"templates": responses})
}

func (h *Handler) RemoveDeviceNewTemplate(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	deviceID, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	templateID, err := strconv.ParseUint(vars["templateId"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid template ID", nil)
		return
	}

	if err := h.ConfigService.ConfigurationSvc.RemoveTemplateFromDevice(uint(deviceID), uint(templateID)); err != nil {
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			rw.WriteNotFoundError(w, r, "Device")
			return
		}
		rw.WriteInternalError(w, r, err)
		return
	}

	templates, _ := h.ConfigService.ConfigurationSvc.GetDeviceTemplates(uint(deviceID))
	responses := make([]TemplateResponse, len(templates))
	for i, tmpl := range templates {
		responses[i] = templateToResponse(&tmpl)
	}

	rw.WriteSuccess(w, r, map[string]any{"templates": responses})
}

func (h *Handler) GetDeviceNewOverrides(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	overrides, revision, err := h.ConfigService.ConfigurationSvc.GetDeviceOverridesVersioned(uint(id))
	if err != nil {
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			rw.WriteNotFoundError(w, r, "Device")
			return
		}
		rw.WriteInternalError(w, r, err)
		return
	}

	// A saved secret shows as the mask: the client sees that it is set, never its value, and a
	// write that sends the mask back keeps the stored value.
	maskSecrets(overrides)

	rw.WriteSuccess(w, r, map[string]any{"overrides": overrides, "revision": revision})
}

func parseOverridesRevision(raw []byte) (*int, error) {
	var meta struct {
		Revision *int `json:"revision"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, err
	}
	return meta.Revision, nil
}

func (h *Handler) writeOverridesConflict(w http.ResponseWriter, r *http.Request, id uint) {
	rw := h.responseWriter()
	current, rev, err := h.ConfigService.ConfigurationSvc.GetDeviceOverridesVersioned(id)
	if err != nil {
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			rw.WriteNotFoundError(w, r, "Device")
			return
		}
		rw.WriteInternalError(w, r, err)
		return
	}
	maskSecrets(current)
	rw.WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict,
		"The device settings changed after you read them. Reload them and try again.",
		map[string]any{"overrides": current, "revision": rev})
}

// writeOverrideFieldErrors checks the values of a device override body against the device schema
// of the device's model, as the template routes do (writeConfigFieldErrors), and answers 400
// VALIDATION_FAILED with the field list in error.details.fields. It reads the decoded body, not
// the request bytes, so a key in another case, which the decoder matches, is checked as the field
// it stores. A field sent as null is absent from the decoded body, and a section left empty is
// not checked, so removing a stored bad value stays possible. A device that is not found is left to the service, which answers 404. It returns
// true when it wrote a response.
func (h *Handler) writeOverrideFieldErrors(rw *apiresp.ResponseWriter, w http.ResponseWriter, r *http.Request,
	id uint, body *configuration.DeviceConfiguration) bool {
	device, err := h.DB.GetDevice(id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false
		}
		rw.WriteInternalError(w, r, err)
		return true
	}
	fieldErrs, err := validateOverrideBody(service.DeviceModel(device), body)
	if err != nil {
		rw.WriteInternalError(w, r, err)
		return true
	}
	if len(fieldErrs) == 0 {
		return false
	}
	rw.WriteValidationError(w, r, map[string]any{"fields": fieldErrs})
	return true
}

// validateOverrideBody is the check of writeOverrideFieldErrors without the response: the decoded
// body against the schema of model. An empty model gets the unsupported-model schema, as
// GetConfigurationSchema does. The bulk apply route runs it too, so the two cannot disagree.
func validateOverrideBody(model string, body *configuration.DeviceConfiguration) ([]configuration.FieldError, error) {
	if model == "" {
		model = "unknown"
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	var fields map[string]interface{}
	if err = json.Unmarshal(encoded, &fields); err != nil {
		return nil, err
	}
	// A section left empty holds no value to check. A PATCH that only nulls the values of a section
	// the model lacks decodes to one, and removing them must stay possible.
	for name, section := range fields {
		if obj, ok := section.(map[string]interface{}); ok && len(obj) == 0 {
			delete(fields, name)
		}
	}
	return configuration.ValidateConfigBody(model, fields), nil
}

func (h *Handler) SetDeviceNewOverrides(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	raw, readBodyErr := io.ReadAll(r.Body)
	var overrides configuration.DeviceConfiguration
	if readBodyErr != nil || json.Unmarshal(raw, &overrides) != nil {
		rw.WriteValidationError(w, r, "Invalid JSON request body")
		return
	}
	expectedRev, revErr := parseOverridesRevision(raw)
	if revErr != nil {
		rw.WriteValidationError(w, r, "Invalid JSON request body")
		return
	}

	removed, nullErr := nullSecretPaths(raw)
	if nullErr != nil {
		rw.WriteValidationError(w, r, "Invalid JSON request body: "+nullErr.Error())
		return
	}
	if h.writeOverrideFieldErrors(rw, w, r, uint(id), &overrides) {
		return
	}

	// The body replaces the stored overrides, so a secret sent back as the mask or left out is the
	// stored one. An explicit "" clears it, and null removes the override so the device inherits the
	// template secret again. Check, secret restore and write run on the locked device row.
	savedOverrides, newRev, err := h.ConfigService.ConfigurationSvc.SetDeviceOverridesVersioned(uint(id), expectedRev,
		func(stored *configuration.DeviceConfiguration, readErr error) (*configuration.DeviceConfiguration, error) {
			var candidate configuration.DeviceConfiguration
			if err := json.Unmarshal(raw, &candidate); err != nil {
				return nil, err
			}
			// The other secrets are kept field by field and a record that cannot be read can still
			// be replaced. An action list is replaced whole, so a body that carries actions is
			// refused and nothing is stored when the record cannot be read, as PATCH does.
			if readErr != nil && candidate.Actions != nil {
				return nil, readErr
			}
			restoreMaskedSecrets(&candidate, stored)
			keepOmittedSecrets(&candidate, stored, removed)
			return &candidate, nil
		})
	if err != nil {
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			rw.WriteNotFoundError(w, r, "Device")
			return
		}
		if errors.Is(err, configuration.ErrOverridesChanged) {
			h.writeOverridesConflict(w, r, uint(id))
			return
		}
		rw.WriteInternalError(w, r, err)
		return
	}

	desiredConfig, _, _ := h.ConfigService.ConfigurationSvc.GetDesiredConfig(uint(id))

	maskSecrets(savedOverrides)
	if desiredConfig != nil {
		redactSecrets(desiredConfig)
	}

	rw.WriteSuccess(w, r, map[string]any{
		"overrides":      savedOverrides,
		"desired_config": desiredConfig,
		"revision":       newRev,
	})
}

func (h *Handler) PatchDeviceNewOverrides(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	// Only the first JSON value is read, as before: what follows it is never read.
	var raw json.RawMessage
	var patch configuration.DeviceConfiguration
	if json.NewDecoder(r.Body).Decode(&raw) != nil || json.Unmarshal(raw, &patch) != nil {
		rw.WriteValidationError(w, r, "Invalid JSON request body")
		return
	}
	expectedRev, revErr := parseOverridesRevision(raw)
	if revErr != nil {
		rw.WriteValidationError(w, r, "Invalid JSON request body")
		return
	}

	// A field sent as null is removed, so the device inherits it again. A decoded struct cannot
	// tell null from a field that is left out, so the raw body is read.
	removed, nullErr := configuration.NullPaths(raw)
	if nullErr != nil {
		rw.WriteValidationError(w, r, "Invalid JSON request body: "+nullErr.Error())
		return
	}

	if h.writeOverrideFieldErrors(rw, w, r, uint(id), &patch) {
		return
	}

	// Check, secret restore, merge and write run atomically on the locked device row.
	secretNulls := matchSecretNulls(removed)
	overrides, newRev, err := h.ConfigService.ConfigurationSvc.PatchDeviceOverridesVersioned(uint(id), expectedRev,
		func(stored *configuration.DeviceConfiguration) (*configuration.DeviceConfiguration, [][]string, error) {
			var candidate configuration.DeviceConfiguration
			if err := json.Unmarshal(raw, &candidate); err != nil {
				return nil, nil, err
			}
			restoreMaskedSecrets(&candidate, stored)
			keepOmittedActionURLs(&candidate, stored, secretNulls)
			return &candidate, removed, nil
		})
	if err != nil {
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			rw.WriteNotFoundError(w, r, "Device")
			return
		}
		if errors.Is(err, configuration.ErrOverridesChanged) {
			h.writeOverridesConflict(w, r, uint(id))
			return
		}
		rw.WriteInternalError(w, r, err)
		return
	}

	maskSecrets(overrides)

	rw.WriteSuccess(w, r, map[string]any{"overrides": overrides, "revision": newRev})
}

func (h *Handler) DeleteDeviceNewOverrides(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	var expectedRev *int
	if revStr := r.URL.Query().Get("revision"); revStr != "" {
		rev, parseErr := strconv.Atoi(revStr)
		if parseErr != nil {
			rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid revision", nil)
			return
		}
		expectedRev = &rev
	}

	if _, err := h.ConfigService.ConfigurationSvc.ClearDeviceOverridesVersioned(uint(id), expectedRev); err != nil {
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			rw.WriteNotFoundError(w, r, "Device")
			return
		}
		if errors.Is(err, configuration.ErrOverridesChanged) {
			h.writeOverridesConflict(w, r, uint(id))
			return
		}
		rw.WriteInternalError(w, r, err)
		return
	}

	rw.WriteNoContent(w, r)
}

func (h *Handler) GetDeviceDesiredConfig(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	config, sources, err := h.ConfigService.ConfigurationSvc.GetDesiredConfig(uint(id))
	if err != nil {
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			rw.WriteNotFoundError(w, r, "Device")
			return
		}
		rw.WriteInternalError(w, r, err)
		return
	}
	// A comparison that fails never fails an answer that works without it.
	comparison, err := h.ConfigService.CompareKeptReading(uint(id))
	if err != nil {
		h.logger.WithFields(map[string]any{"device_id": id, "error": err.Error()}).
			Warn("Failed to compare the desired configuration with the stored reading")
		comparison = &configuration.KeptComparison{
			Reason: "The comparison failed. The server log says why.",
			Lines:  []configuration.ComparisonLine{},
		}
	}

	inherited, inheritedSources, err := h.ConfigService.ConfigurationSvc.GetInheritedConfig(uint(id))
	if err != nil {
		rw.WriteInternalError(w, r, err)
		return
	}

	if config != nil {
		redactSecrets(config)
	}
	maskSecrets(inherited)

	rw.WriteSuccess(w, r, DesiredConfigResponse{
		Config:           config,
		Sources:          sources,
		Inherited:        inherited,
		InheritedSources: inheritedSources,
		Comparison:       comparison,
	})
}

func (h *Handler) GetDeviceNewConfigStatus(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	status, err := h.ConfigService.ConfigurationSvc.GetConfigStatus(uint(id))
	if err != nil {
		if errors.Is(err, configuration.ErrDeviceNotFound) {
			rw.WriteNotFoundError(w, r, "Device")
			return
		}
		rw.WriteInternalError(w, r, err)
		return
	}

	rw.WriteSuccess(w, r, ConfigStatusResponse{
		DeviceID:       status.DeviceID,
		ConfigApplied:  status.ConfigApplied,
		HasOverrides:   status.HasOverrides,
		TemplateCount:  status.TemplateCount,
		PendingChanges: !status.ConfigApplied,
	})
}

// A send to one device outlasts the 30 s of the other protected routes: the writes, a restart of up
// to 60 s and the read-back (ginsys/shelly-manager#1092). The deadline is the route's share of the
// request middleware (routeDeadline). The send ends after the budget, so its answer is written
// before the deadline. Both are proposals, not measurements. Variables so a test can shorten them.
var (
	configApplyDeadline = 2 * time.Minute
	configApplyBudget   = configApplyDeadline - 10*time.Second
)

func (h *Handler) ApplyDeviceNewConfig(w http.ResponseWriter, r *http.Request) {
	// Apply writes to the physical device (for example the MQTT broker), so it needs the admin key.
	if !h.requireAdmin(w, r) {
		return
	}
	rw := h.responseWriter()

	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	_, err = h.DB.GetDevice(uint(id))
	if err != nil {
		rw.WriteNotFoundError(w, r, "Device")
		return
	}

	// Not ended with the request: a client that leaves must not cut a device in the middle of a write.
	// It does end at the request's deadline, so no write goes on after the middleware answered.
	end := time.Now().Add(configApplyBudget)
	if dl, ok := r.Context().Deadline(); ok && dl.Before(end) {
		end = dl
	}
	runCtx, cancel := context.WithDeadline(context.WithoutCancel(r.Context()), end)
	defer cancel()
	result, err := h.Service.ApplyDesiredConfig(runCtx, uint(id))
	if runCtx.Err() != nil && applyOutcomeOpen(result, err) {
		fields := map[string]any{"device_id": id}
		if err != nil {
			fields["error"] = err.Error()
		}
		h.logger.WithFields(fields).Warn("The time limit ended the send to the device before its outcome was known")
		rw.WriteError(w, r, http.StatusGatewayTimeout, apiresp.ErrCodeTimeout, applyUnknownMessage, nil)
		return
	}
	if err != nil {
		if noAnswerBeforeWrite(err) {
			h.logger.WithFields(map[string]any{"device_id": id, "error": err.Error()}).
				Warn("The device did not answer, so nothing was sent to it")
			rw.WriteError(w, r, http.StatusGatewayTimeout, apiresp.ErrCodeDeviceUnreachable,
				"The device did not answer. Nothing was sent to it.", database.ProblemNoAnswer)
			return
		}
		h.writeConfigDeviceError(w, r, err)
		return
	}

	rw.WriteSuccess(w, r, configApplyResponse(result))
}

// noAnswerBeforeWrite reports whether a send failed because nothing at the address answered, before
// the first write. Only a failed HTTP call counts (url.Error): a wait for the apply lock and the
// database can time out too, without the device being asked. A refused login keeps its own answer.
func noAnswerBeforeWrite(err error) bool {
	var begun *configuration.WritesBegunError
	var call *url.Error
	return errors.As(err, &call) && !errors.As(err, &begun) && !shelly.IsAuthError(err) &&
		(shelly.IsNoAnswer(err) || errors.Is(err, syscall.ECONNREFUSED))
}

const applyUnknownMessage = "The device did not finish in time, so it is not known whether it took " +
	"the settings. It stays pending. Read it again."

// applyOutcomeOpen reports whether a send that its time limit ended leaves open what the device
// holds. An error before the first write keeps its own answer, and so does a send the device was
// read back after. A write that failed without a read-back stays open: it cannot be told from one
// the limit cut.
func applyOutcomeOpen(result *configuration.ApplyVerifyResult, err error) bool {
	if err != nil {
		var begun *configuration.WritesBegunError
		return errors.As(err, &begun)
	}
	unconfirmed := result.ApplyResult != nil && result.ApplyResult.Unconfirmed
	return result.VerifyResult == nil && !unconfirmed
}

// configApplyResponse maps an apply and verify result to the response. An unconfirmed apply is not
// a success (nothing was verified) and has no failures (nothing was refused), so the client needs
// the Unconfirmed flag to tell it from both.
func configApplyResponse(result *configuration.ApplyVerifyResult) ConfigApplyResponse {
	resp := ConfigApplyResponse{
		Success:  result.ConfigApplied,
		Failures: applyFailureMessages(result),
	}
	if result.ApplyResult != nil {
		resp.AppliedCount = result.ApplyResult.AppliedCount
		resp.FailedCount = result.ApplyResult.FailedCount
		resp.RequiresReboot = result.ApplyResult.RequiresReboot
		resp.Unconfirmed = result.ApplyResult.Unconfirmed
		resp.Warnings = result.ApplyResult.Warnings
		resp.NotSent = result.ApplyResult.NotSent.Named()
	}
	return resp
}

// applyFailureMessages lists the settings the device refused and the read-back differences.
// A refused write names the setting only: the device's own error text can echo the value it
// was sent, such as the MQTT password, so it goes to the server log and never to the caller.
func applyFailureMessages(result *configuration.ApplyVerifyResult) []string {
	failures := []string{}
	if result.ApplyResult != nil {
		for _, f := range result.ApplyResult.Failures {
			failures = append(failures, configuration.RefusedWriteLine(f.Path))
		}
	}
	if result.VerifyResult != nil {
		for _, d := range result.VerifyResult.Differences {
			failures = append(failures, configuration.DifferenceLines(result.VerifyResult.Desired, d)...)
		}
	}
	return failures
}

// writeConfigDeviceError maps errors from talking to a device to API responses.
func (h *Handler) writeConfigDeviceError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, configuration.ErrUnsupportedGeneration) {
		h.responseWriter().WriteError(w, r, http.StatusNotImplemented, apiresp.ErrCodeNotImplemented, err.Error(), nil)
		return
	}
	if errors.Is(err, configuration.ErrUnsupportedSettings) {
		h.responseWriter().WriteError(w, r, http.StatusUnprocessableEntity, apiresp.ErrCodeValidationFailed, err.Error(), nil)
		return
	}
	// Another apply to this device is running, in this process or on another replica. The wait
	// ended, nothing was written, retry.
	if errors.Is(err, configuration.ErrApplyInProgress) {
		h.responseWriter().WriteError(w, r, http.StatusConflict, apiresp.ErrCodeConflict, err.Error(), nil)
		return
	}
	// The rest is a device read error, which also answers a device that is not the stored one with
	// 409 (the message names the fix and holds no secret: two MACs).
	h.writeDeviceReadError(w, r, err)
}

func (h *Handler) VerifyDeviceNewConfig(w http.ResponseWriter, r *http.Request) {
	rw := h.responseWriter()

	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		rw.WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
		return
	}

	_, err = h.DB.GetDevice(uint(id))
	if err != nil {
		rw.WriteNotFoundError(w, r, "Device")
		return
	}

	result, err := h.Service.VerifyDesiredConfig(r.Context(), uint(id))
	if err != nil {
		// Nothing to compare the device with: 404 with the reason, as the drift route answers.
		// Handled here and not in writeConfigDeviceError, which the apply route shares.
		if errors.Is(err, configuration.ErrNoDesiredConfig) {
			rw.WriteError(w, r, http.StatusNotFound, apiresp.ErrCodeNotFound, err.Error(), nil)
			return
		}
		h.writeConfigDeviceError(w, r, err)
		return
	}

	diffs := make([]ConfigDifferenceDTO, 0, len(result.Differences))
	for _, d := range result.Differences {
		d = configuration.MaskDifference(d)
		diffs = append(diffs, ConfigDifferenceDTO{Path: d.Path, Expected: d.Expected, Actual: d.Actual})
	}

	rw.WriteSuccess(w, r, ConfigVerifyResponse{Match: result.Match, Differences: diffs})
}
