package configuration

import (
	"cmp"
	"strconv"
)

// DeviceTypeName is the readable name of a model code, or the code where none is known.
func DeviceTypeName(model string) string { return cmp.Or(deviceTypeNames[model], model) }

// TypeSchemas answers what the server knows a type of device cannot take. It keeps the schemas it
// built, so one is used for one answer.
type TypeSchemas struct {
	template map[string]interface{}
	models   map[string]map[string]interface{}
}

// Lacks reports whether the type of this model and generation cannot take the setting at path, a list
// position among its segments. channelAbsent says the device's list has no such channel. The answer is
// false wherever the server does not know: a Gen2 or later device, because one schema serves every
// model of them, a generation nothing states, and a model the converter does not know.
func (s *TypeSchemas) Lacks(model string, generation int, path []string, channelAbsent bool) bool {
	if generation != 1 || !IsSupportedDeviceType(model) {
		return false
	}
	if channelAbsent {
		return true
	}
	if s.template == nil {
		s.template = GetTemplateConfigurationSchema()
		s.models = map[string]map[string]interface{}{}
	}
	own := s.models[model]
	if own == nil {
		own = GetDeviceConfigurationSchemaFor(model, generation)
		s.models[model] = own
	}
	node := s.template
	for _, key := range path {
		if _, err := strconv.Atoi(key); err == nil {
			continue
		}
		node, own = childNodes(node)[key], childNodes(own)[key]
	}
	// A setting apply writes on no model says nothing about one type.
	return node != nil && anyModelWrites(node) && !typeTakes(node, own, "", false)
}
