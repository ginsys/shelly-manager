package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gorilla/mux"
	"gorm.io/gorm"

	apiresp "github.com/ginsys/shelly-manager/internal/api/response"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/service"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// TypedConfigurationRequest represents a typed configuration request
type TypedConfigurationRequest struct {
	Configuration   *configuration.TypedConfiguration `json:"configuration"`
	ValidationLevel string                            `json:"validation_level,omitempty"` // basic, strict, production
	DeviceModel     string                            `json:"device_model,omitempty"`
	Generation      int                               `json:"generation,omitempty"`
	Capabilities    []string                          `json:"capabilities,omitempty"`
}

// TypedConfigurationResponse represents a typed configuration response
type TypedConfigurationResponse struct {
	Configuration    *configuration.TypedConfiguration `json:"configuration"`
	ValidationResult *configuration.ValidationResult   `json:"validation,omitempty"`
	ConversionInfo   *ConfigurationConversionInfo      `json:"conversion_info,omitempty"`
	// SinceBefore is what the newest read changed, on GET /devices/{id}/config/typed; see sinceBefore.
	SinceBefore json.RawMessage `json:"since_before,omitempty"`
}

// ConfigurationConversionInfo provides information about configuration conversion
type ConfigurationConversionInfo struct {
	HasTypedConfig bool     `json:"has_typed_config"`
	HasRawConfig   bool     `json:"has_raw_config"`
	ConvertedFrom  string   `json:"converted_from,omitempty"` // "raw" or "typed"
	Warnings       []string `json:"warnings,omitempty"`
}

// badRequest answers 400 BAD_REQUEST with the message the web client shows.
func (h *Handler) badRequest(w http.ResponseWriter, r *http.Request, message string) {
	h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, message, nil)
}

// writeDeviceLookupError answers a failed device read: 404 for no such device, 500 otherwise.
func (h *Handler) writeDeviceLookupError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		h.responseWriter().WriteNotFoundError(w, r, "Device")
		return
	}
	h.responseWriter().WriteInternalError(w, r, err)
}

// GetTypedDeviceConfig handles GET /api/v1/devices/{id}/config/typed
func (h *Handler) GetTypedDeviceConfig(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.badRequest(w, r, "Invalid device ID")
		return
	}

	// Get device info for validation context
	device, err := h.DB.GetDevice(uint(id))
	if err != nil {
		h.writeDeviceLookupError(w, r, err)
		return
	}

	// Get device configuration (may be raw JSON or typed)
	rawConfig, err := h.Service.GetDeviceConfig(uint(id))
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to get device config")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	// Convert to typed configuration
	typedConfig, conversionInfo, err := h.convertToTypedConfig(rawConfig.Config, device)
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to convert to typed config")
		h.responseWriter().WriteInternalError(w, r, fmt.Errorf("failed to convert configuration: %w", err))
		return
	}

	// Validate the configuration
	validationLevel := r.URL.Query().Get("validation_level")
	if validationLevel == "" {
		validationLevel = "basic"
	}

	validator := h.createValidator(validationLevel, device)
	configJSON, _ := typedConfig.ToJSON()
	validationResult := validator.ValidateConfiguration(configJSON)

	// The configuration was validated with its real values, and is sent masked, with the template
	// fragments that the validation messages quote masked too.
	scrubValidation(validationResult)
	maskTypedSecrets(typedConfig)

	response := TypedConfigurationResponse{
		Configuration:    typedConfig,
		ValidationResult: validationResult,
		ConversionInfo:   conversionInfo,
		SinceBefore:      h.sinceBefore(rawConfig, device),
	}

	// Wrap response with success for frontend compatibility
	h.responseWriter().WriteSuccess(w, r, response)
}

// GetTypedDeviceConfigNormalized handles GET /api/v1/devices/{id}/config/typed/normalized
// Returns the saved typed configuration in normalized format for comparison
func (h *Handler) GetTypedDeviceConfigNormalized(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.badRequest(w, r, "Invalid device ID")
		return
	}

	// Get device info for validation context
	device, err := h.DB.GetDevice(uint(id))
	if err != nil {
		h.writeDeviceLookupError(w, r, err)
		return
	}

	// Get device configuration (may be raw JSON or typed)
	rawConfig, err := h.Service.GetDeviceConfig(uint(id))
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to get device config for normalization")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	// Convert to typed configuration
	typedConfig, _, err := h.convertToTypedConfig(rawConfig.Config, device)
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to convert to typed config for normalization")
		h.responseWriter().WriteInternalError(w, r, fmt.Errorf("failed to convert configuration: %w", err))
		return
	}

	// Normalize the typed configuration, with its secrets masked
	maskTypedSecrets(typedConfig)
	normalizer := NewConfigNormalizer()
	normalized := normalizer.NormalizeTypedConfig(typedConfig)

	// The same answer shape as GET /devices/{id}/config/current/normalized.
	h.responseWriter().WriteSuccess(w, r, map[string]interface{}{"configuration": normalized})
}

// UpdateTypedDeviceConfig handles PUT /api/v1/devices/{id}/config/typed
func (h *Handler) UpdateTypedDeviceConfig(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.badRequest(w, r, "Invalid device ID")
		return
	}

	// Decode request. The raw body is kept: a decoded struct cannot tell a secret sent as null
	// from one left out.
	raw, readErr := io.ReadAll(r.Body)
	var req TypedConfigurationRequest
	if readErr != nil || json.Unmarshal(raw, &req) != nil {
		h.badRequest(w, r, "Invalid JSON")
		return
	}

	if req.Configuration == nil {
		h.badRequest(w, r, "Configuration is required")
		return
	}

	// Get device info for validation context
	device, err := h.DB.GetDevice(uint(id))
	if err != nil {
		h.writeDeviceLookupError(w, r, err)
		return
	}

	// The client read the configuration masked: a mask or an omitted secret keeps the stored
	// value, and only an explicit "" or null removes it. This happens before the configuration is
	// validated and stored.
	removed, nullErr := wrappedNullSecretPaths(raw, "configuration")
	if nullErr != nil {
		h.badRequest(w, r, "Invalid JSON: "+nullErr.Error())
		return
	}
	stored, storedReading := h.storedTypedConfig(uint(id), device)
	dropOldAccessPointPassword(req.Configuration, storedReading, removed)
	if restoreErr := restoreTypedSecrets(req.Configuration, stored, removed); restoreErr != nil {
		h.badRequest(w, r, restoreErr.Error())
		return
	}

	// Validate the configuration
	validationLevel := req.ValidationLevel
	if validationLevel == "" {
		validationLevel = "basic"
	}

	validator := h.createValidator(validationLevel, device)
	configJSON, err := req.Configuration.ToJSON()
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, fmt.Errorf("failed to serialize configuration: %w", err))
		return
	}

	validationResult := validator.ValidateConfiguration(configJSON)
	scrubValidation(validationResult)
	if !validationResult.Valid {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeValidationFailed,
			"Configuration validation failed", validationResult)
		return
	}

	// Update device configuration
	err = h.Service.ConfigSvc.UpdateDeviceConfigFromJSON(uint(id), configJSON)
	if err != nil {
		h.logger.WithFields(map[string]any{
			"device_id": id,
			"error":     err.Error(),
		}).Error("Failed to update device config")
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}

	// The stored configuration is the one just written: the answer carries it masked.
	maskTypedSecrets(req.Configuration)
	response := TypedConfigurationResponse{
		Configuration:    req.Configuration,
		ValidationResult: validationResult,
	}

	h.responseWriter().WriteSuccess(w, r, response)
}

// ValidateTypedConfig handles POST /api/v1/config/validate-typed
func (h *Handler) ValidateTypedConfig(w http.ResponseWriter, r *http.Request) {
	var req TypedConfigurationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.badRequest(w, r, "Invalid JSON")
		return
	}

	if req.Configuration == nil {
		h.badRequest(w, r, "Configuration is required")
		return
	}

	// Create validator with provided context
	validationLevel := req.ValidationLevel
	if validationLevel == "" {
		validationLevel = "basic"
	}

	var validator *configuration.ConfigurationValidator
	if req.DeviceModel != "" {
		validator = h.createValidator(validationLevel, requestDevice(req.DeviceModel, req.Generation))
	} else {
		validator = h.createGenericValidator(validationLevel, req.Capabilities)
	}

	// Validate the configuration
	configJSON, err := req.Configuration.ToJSON()
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, fmt.Errorf("failed to serialize configuration: %w", err))
		return
	}

	h.responseWriter().WriteSuccess(w, r, validator.ValidateConfiguration(configJSON))
}

// ConvertConfigToTyped handles POST /api/v1/config/convert-to-typed
func (h *Handler) ConvertConfigToTyped(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Configuration json.RawMessage `json:"configuration"`
		DeviceModel   string          `json:"device_model,omitempty"`
		Generation    int             `json:"generation,omitempty"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.badRequest(w, r, "Invalid JSON")
		return
	}

	if len(req.Configuration) == 0 {
		h.badRequest(w, r, "Configuration is required")
		return
	}

	// Convert to typed configuration, in the device context the request names
	typedConfig, conversionInfo, err := h.convertToTypedConfig(req.Configuration, requestDevice(req.DeviceModel, req.Generation))
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, fmt.Errorf("failed to convert configuration: %w", err))
		return
	}

	response := TypedConfigurationResponse{
		Configuration:  typedConfig,
		ConversionInfo: conversionInfo,
	}

	h.responseWriter().WriteSuccess(w, r, response)
}

// ConvertTypedToRaw handles POST /api/v1/config/convert-to-raw
func (h *Handler) ConvertTypedToRaw(w http.ResponseWriter, r *http.Request) {
	var req TypedConfigurationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.badRequest(w, r, "Invalid JSON")
		return
	}

	if req.Configuration == nil {
		h.badRequest(w, r, "Configuration is required")
		return
	}

	// Convert to raw JSON
	rawJSON, err := req.Configuration.ToJSON()
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, fmt.Errorf("failed to convert to raw JSON: %w", err))
		return
	}

	response := map[string]interface{}{
		"configuration": rawJSON,
		"conversion_info": ConfigurationConversionInfo{
			HasTypedConfig: true,
			HasRawConfig:   true,
			ConvertedFrom:  "typed",
		},
	}

	h.responseWriter().WriteSuccess(w, r, response)
}

// templateSchemaForDevices is the schema of a global or group template, with a note at each setting
// that the type or the firmware of a stored device cannot take, and a mark on each that no stored
// device can take. Model and generation are the ones apply would use.
func (h *Handler) templateSchemaForDevices() (map[string]interface{}, error) {
	devices, err := h.DB.GetDevices()
	if err != nil {
		return nil, fmt.Errorf("failed to list devices: %w", err)
	}
	fit := make([]configuration.FitDevice, len(devices))
	for i := range devices {
		generation, settingsErr := service.ClientGeneration(&devices[i])
		model := service.DeviceModel(&devices[i])
		// Without a stored model, DeviceModel answers the type, which on a discovered device is a
		// display label. A Gen1 label is no model the converter knows; no list tells a Gen2 model
		// code from a label, so a Gen2 type is not used.
		if generation > 1 && configuration.DeviceModel(devices[i].Settings, "") == "" {
			model = ""
		}
		fit[i] = configuration.FitDevice{
			ID: devices[i].ID, Name: devices[i].Name, Model: model,
			Generation: generation, SettingsUnreadable: settingsErr != nil,
		}
	}
	if err := h.withReadings(fit); err != nil {
		return nil, err
	}
	schema := configuration.GetTemplateConfigurationSchema()
	configuration.AnnotateNotOn(schema, fit)
	return schema, nil
}

// GetConfigurationSchema handles GET /api/v1/config/schema.
//
// With ?device_type=<model> or ?device_id=<id> it returns the schema of the configuration stored
// for that model (configuration.GetDeviceConfigurationSchema): only the model's sections, only
// stored fields, and each field marked x-applicable when apply can write it. device_id resolves
// the model the way apply does. scope=global or scope=group returns the schema of such a template
// (configuration.GetTemplateConfigurationSchema), with the types of the stored devices that cannot
// take a setting (configuration.AnnotateNotOn). Without a parameter it returns the generic
// schema. A parameter that is present but empty, a malformed query string, or more than one of
// the three parameters is a 400.
func (h *Handler) GetConfigurationSchema(w http.ResponseWriter, r *http.Request) {
	// r.URL.Query() drops a malformed pair without a word, so "?device_id=%ZZ" would read as no
	// parameter and return the generic schema. Parse the raw query and refuse it instead.
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest,
			"Invalid query string", nil)
		return
	}
	deviceType := query.Get("device_type")
	generation := 0 // a device_type has none: only a device carries its generation

	if query.Has("device_type") && deviceType == "" {
		h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest,
			"device_type must not be empty", nil)
		return
	}
	if query.Has("scope") {
		scope := query.Get("scope")
		if query.Has("device_type") || query.Has("device_id") {
			h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest,
				"Use scope, device_type or device_id, not more than one", nil)
			return
		}
		if scope != configuration.ScopeGlobal && scope != configuration.ScopeGroup {
			h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest,
				"scope must be global or group; a device_type template uses device_type", nil)
			return
		}
		schema, err := h.templateSchemaForDevices()
		if err != nil {
			h.responseWriter().WriteInternalError(w, r, err)
			return
		}
		h.responseWriter().WriteSuccess(w, r, schema)
		return
	}
	if query.Has("device_id") {
		idParam := query.Get("device_id")
		if query.Has("device_type") {
			h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest,
				"Use device_type or device_id, not both", nil)
			return
		}
		id, err := strconv.ParseUint(idParam, 10, 32)
		if err != nil {
			h.responseWriter().WriteError(w, r, http.StatusBadRequest, apiresp.ErrCodeBadRequest, "Invalid device ID", nil)
			return
		}
		device, err := h.DB.GetDevice(uint(id))
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				h.responseWriter().WriteNotFoundError(w, r, "Device")
			} else {
				h.responseWriter().WriteInternalError(w, r, err)
			}
			return
		}
		deviceType, generation = schemaModel(device)
	}

	if deviceType == "" {
		h.responseWriter().WriteSuccess(w, r, configuration.GetConfigurationSchema())
		return
	}
	h.responseWriter().WriteSuccess(w, r, configuration.GetDeviceConfigurationSchemaFor(deviceType, generation))
}

// schemaModel gives what the settings schema of a device is made from. An empty model would read
// as "no parameter" and give the generic schema, whose fields are not all stored: a device without a
// model gets the unsupported-model schema instead.
func schemaModel(device *database.Device) (model string, generation int) {
	model = service.DeviceModel(device)
	if model == "" {
		model = "unknown"
	}
	return model, deviceGeneration(device)
}

// BulkValidateConfigs handles POST /api/v1/config/bulk-validate
func (h *Handler) BulkValidateConfigs(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Configurations  []TypedConfigurationRequest `json:"configurations"`
		ValidationLevel string                      `json:"validation_level,omitempty"`
		StopOnError     bool                        `json:"stop_on_error,omitempty"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.badRequest(w, r, "Invalid JSON")
		return
	}

	if len(req.Configurations) == 0 {
		h.badRequest(w, r, "No configurations provided")
		return
	}

	validationLevel := req.ValidationLevel
	if validationLevel == "" {
		validationLevel = "basic"
	}

	results := make([]struct {
		Index            int                             `json:"index"`
		ValidationResult *configuration.ValidationResult `json:"validation"`
		Error            string                          `json:"error,omitempty"`
	}, 0, len(req.Configurations))

	for i, configReq := range req.Configurations {
		if configReq.Configuration == nil {
			results = append(results, struct {
				Index            int                             `json:"index"`
				ValidationResult *configuration.ValidationResult `json:"validation"`
				Error            string                          `json:"error,omitempty"`
			}{
				Index: i,
				Error: "Configuration is required",
			})

			if req.StopOnError {
				break
			}
			continue
		}

		// Create validator
		var validator *configuration.ConfigurationValidator
		if configReq.DeviceModel != "" {
			validator = h.createValidator(validationLevel, requestDevice(configReq.DeviceModel, configReq.Generation))
		} else {
			validator = h.createGenericValidator(validationLevel, configReq.Capabilities)
		}

		// Validate
		configJSON, err := configReq.Configuration.ToJSON()
		if err != nil {
			results = append(results, struct {
				Index            int                             `json:"index"`
				ValidationResult *configuration.ValidationResult `json:"validation"`
				Error            string                          `json:"error,omitempty"`
			}{
				Index: i,
				Error: fmt.Sprintf("Failed to serialize configuration: %v", err),
			})

			if req.StopOnError {
				break
			}
			continue
		}

		validationResult := validator.ValidateConfiguration(configJSON)
		results = append(results, struct {
			Index            int                             `json:"index"`
			ValidationResult *configuration.ValidationResult `json:"validation"`
			Error            string                          `json:"error,omitempty"`
		}{
			Index:            i,
			ValidationResult: validationResult,
		})

		if req.StopOnError && !validationResult.Valid {
			break
		}
	}

	// Calculate summary
	valid := 0
	invalid := 0
	for _, result := range results {
		if result.Error != "" || (result.ValidationResult != nil && !result.ValidationResult.Valid) {
			invalid++
		} else {
			valid++
		}
	}

	response := map[string]interface{}{
		"summary": map[string]interface{}{
			"total":   len(req.Configurations),
			"valid":   valid,
			"invalid": invalid,
		},
		"results": results,
	}

	h.responseWriter().WriteSuccess(w, r, response)
}

// GetDeviceCapabilities handles GET /api/v1/devices/{id}/capabilities.
//
// The success body is bare, with no {success, data} envelope: the device page and the API docs
// read it that way. The failures use the error envelope.
func (h *Handler) GetDeviceCapabilities(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id, err := strconv.ParseUint(vars["id"], 10, 32)
	if err != nil {
		h.badRequest(w, r, "Invalid device ID")
		return
	}

	// Get device from database
	device, err := h.DB.GetDevice(uint(id))
	if err != nil {
		h.writeDeviceLookupError(w, r, err)
		return
	}

	// Extract model and generation from device settings
	var settings map[string]interface{}
	if err := json.Unmarshal([]byte(device.Settings), &settings); err != nil {
		h.responseWriter().WriteInternalError(w, r, fmt.Errorf("invalid device settings: %w", err))
		return
	}

	model := device.Type // fallback to device type
	if modelStr, ok := settings["model"].(string); ok && modelStr != "" {
		model = modelStr
	}

	generation := deviceGeneration(device)

	capabilities := h.getDeviceCapabilities(model, generation)

	response := struct {
		DeviceID     uint     `json:"device_id"`
		DeviceModel  string   `json:"device_model"`
		Generation   int      `json:"generation"`
		Capabilities []string `json:"capabilities"`
	}{
		DeviceID:     device.ID,
		DeviceModel:  model,
		Generation:   generation,
		Capabilities: capabilities,
	}

	w.Header().Set("Content-Type", "application/json")
	h.writeJSON(w, response)
}

// Helper methods

// isGen2Document reports whether a stored configuration is a Shelly.GetConfig document of a second or
// later generation, which always has a sys object. A Gen1 /settings document has none. The device row
// is not read: its firmware and gen cannot tell the generations apart (ginsys/shelly-manager#798).
func isGen2Document(rawData map[string]interface{}) bool {
	_, ok := rawData["sys"].(map[string]interface{})
	return ok
}

// convertGen2ToTypedConfig reads a second-generation document with the reader the Gen2 apply uses. The
// raw part is the whole document as stored, so a typed save loses nothing the form has no home for. It
// is a copy of the import: no save or apply reads it as settings, and the normalized read lists its keys
// as additional settings (ginsys/shelly-manager#801). A warning names each top-level key that the reader
// reads nothing from.
func convertGen2ToTypedConfig(rawConfig json.RawMessage, conversionInfo *ConfigurationConversionInfo) (*configuration.TypedConfiguration, *ConfigurationConversionInfo, error) {
	converter := configuration.NewGen2Converter(nil)
	config, err := converter.FromAPIConfig(rawConfig, "")
	if err != nil {
		return nil, conversionInfo, err
	}
	unread, err := converter.UnreadKeys(rawConfig)
	if err != nil {
		return nil, conversionInfo, err
	}

	conversionInfo.ConvertedFrom = "raw"
	conversionInfo.HasTypedConfig = true
	if len(unread) > 0 {
		conversionInfo.Warnings = []string{
			"Unconverted settings stored in raw field: " + strings.Join(unread, ", "),
		}
	}
	return &configuration.TypedConfiguration{
		WiFi: config.WiFi, MQTT: config.MQTT, System: config.System, Cloud: config.Cloud,
		Location: config.Location, Relay: config.Relay, Input: config.Input, Raw: rawConfig,
	}, conversionInfo, nil
}

// createValidator creates a configuration validator for the given device
func (h *Handler) createValidator(validationLevel string, device *database.Device) *configuration.ConfigurationValidator {
	var level configuration.ValidationLevel
	switch validationLevel {
	case "strict":
		level = configuration.ValidationLevelStrict
	case "production":
		level = configuration.ValidationLevelProduction
	default:
		level = configuration.ValidationLevelBasic
	}

	deviceModel := device.Type
	generation := deviceGeneration(device)
	capabilities := h.getDeviceCapabilities(device.Type, generation)

	return configuration.NewConfigurationValidator(level, deviceModel, generation, capabilities)
}

// createGenericValidator creates a generic configuration validator
func (h *Handler) createGenericValidator(validationLevel string, capabilities []string) *configuration.ConfigurationValidator {
	var level configuration.ValidationLevel
	switch validationLevel {
	case "strict":
		level = configuration.ValidationLevelStrict
	case "production":
		level = configuration.ValidationLevelProduction
	default:
		level = configuration.ValidationLevelBasic
	}

	if capabilities == nil {
		capabilities = []string{"wifi", "mqtt"} // Default capabilities
	}

	return configuration.NewConfigurationValidator(level, "generic", 2, capabilities)
}

// generationUnknown is what deviceGeneration answers when neither the settings nor the firmware say.
// A caller makes no claim for it: getDeviceCapabilities lists no ble or ethernet, and the validator
// draws no Gen1 warning.
const generationUnknown = 0

// deviceGeneration reads a device's generation from its "gen" setting, then from the shape of its
// firmware, and answers generationUnknown where neither says (ginsys/shelly-manager#798).
func deviceGeneration(device *database.Device) int {
	var settings map[string]interface{}
	if json.Unmarshal([]byte(device.Settings), &settings) == nil {
		if gen := generationFromSettings(settings, generationUnknown); gen >= 1 {
			return gen
		}
	}
	return generationFromFirmware(device.Firmware)
}

// generationFromFirmware reads the generation from the shape of a firmware string. A Gen1 "fw" is
// "<build>/v<semver>-<hash>", so "v1." is tested first: such a string also starts with a digit and holds a
// dot. A Gen2 or later version is bare ("1.4.4", or "<build>/1.4.4-<hash>" as fw_id). An empty string, or a
// build id with no version, says nothing.
func generationFromFirmware(firmware string) int {
	if strings.HasPrefix(firmware, "v1.") || strings.Contains(firmware, "/v1.") {
		return 1
	}
	if firmware != "" && firmware[0] >= '0' && firmware[0] <= '9' && strings.Contains(firmware, ".") {
		return 2
	}
	return generationUnknown
}

// requestDevice is the device context of a request that names a model and a generation. The generation
// goes in the settings, where deviceGeneration reads it first.
func requestDevice(model string, generation int) *database.Device {
	device := &database.Device{Type: model}
	if generation > 0 {
		device.Settings = fmt.Sprintf(`{"gen":%d}`, generation)
	}
	return device
}

// generationFromSettings reads a device's "gen" setting, or returns fallback where there is none or
// it is not a whole number.
func generationFromSettings(settings map[string]interface{}, fallback int) int {
	if gen, ok := shelly.WholeNumber(settings["gen"]); ok {
		return gen
	}
	return fallback
}

// getDeviceCapabilities returns device capabilities based on model and generation
func (h *Handler) getDeviceCapabilities(model string, generation int) []string {
	capabilities := []string{"wifi"}

	// Every generation has MQTT, cloud and login settings. Gen1 writes the first two through
	// /settings/mqtt and /settings/cloud, and the device login through /settings/login.
	capabilities = append(capabilities, "mqtt", "cloud", "auth")

	// Model-specific capabilities
	switch {
	case strings.Contains(model, "SHSW"):
		capabilities = append(capabilities, "relay", "power_metering")
	case strings.Contains(model, "SHDM"):
		capabilities = append(capabilities, "dimming", "power_metering")
	case strings.Contains(model, "SHPLG"):
		capabilities = append(capabilities, "relay", "power_metering")
	case strings.Contains(model, "SHRGBW"):
		capabilities = append(capabilities, "rgbw", "dimming")
	case strings.Contains(model, "SHHT"):
		capabilities = append(capabilities, "humidity", "temperature")
	case strings.Contains(model, "SHIX3"):
		capabilities = append(capabilities, "input")
	}

	if configuration.HasRollerMode(model) {
		capabilities = append(capabilities, "roller")
	}

	// Generation-specific capabilities
	if generation >= 2 {
		capabilities = append(capabilities, "ble", "ethernet")
	}

	return capabilities
}

// getKeys returns the keys of a map
func getKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
