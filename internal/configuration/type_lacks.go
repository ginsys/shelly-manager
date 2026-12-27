package configuration

import (
	"cmp"
	"strconv"
)

// DeviceTypeName is the readable name of a model code, or the code where none is known.
func DeviceTypeName(model string) string { return cmp.Or(deviceTypeNames[model], model) }

// KnowsType reports whether the server knows what a type of this model and generation has: a Gen1 model
// the converter knows. One schema serves every model of the later generations.
func KnowsType(model string, generation int) bool {
	return generation == 1 && IsSupportedDeviceType(model)
}

// TypeSchemas answers what the server knows a type of device cannot take. It keeps the schemas it
// built, so one is used for one answer.
type TypeSchemas struct {
	template map[string]interface{}
	models   map[string]map[string]interface{}
}

// Lacks reports whether the type of this model and generation cannot take the setting at path, a list
// position among its segments. channelAbsent says the device's list has no such channel. The answer is
// false wherever the server does not know the type (KnowsType).
func (s *TypeSchemas) Lacks(model string, generation int, path []string, channelAbsent bool) bool {
	if !KnowsType(model, generation) {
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
