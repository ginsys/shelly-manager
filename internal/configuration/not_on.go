package configuration

import (
	"cmp"
	"slices"
)

// SchemaKeyNotOn lists, on a node of a template schema, the device types in use that cannot take it.
// SchemaKeyTypeCheck, on the root, says how many devices that was worked out from.
const (
	SchemaKeyNotOn     = "x-not-on"
	SchemaKeyTypeCheck = "x-type-check"
)

// NotOnType is one device type of a note: its model code, its readable name and how many devices have it.
type NotOnType struct {
	DeviceType string `json:"device_type"`
	Name       string `json:"name"`
	Devices    int    `json:"devices"`
}

// TypeCheck counts the devices the notes were worked out from, and those among them of unknown type.
type TypeCheck struct {
	Devices int `json:"devices"`
	Unknown int `json:"unknown"`
}

// AnnotateNotOn marks a template schema with the device types of devices that cannot take a setting:
// the schema of that type lacks it, or marks it not applicable. A section or list a type cannot take
// at all is marked once, and nothing below it names that type again. What apply writes on no model is
// left alone: the schema marks it not applicable already. A device of unknown type is counted and
// named nowhere.
func AnnotateNotOn(schema map[string]interface{}, devices []FitDevice) {
	type inUse struct {
		model string
		gen2  bool
	}
	check := TypeCheck{Devices: len(devices)}
	count := map[inUse]int{}
	for _, device := range devices {
		// A Gen1 model the converter does not know has a schema that says nothing: apply does not
		// refuse by it. A device with no stored model holds a display label here, not a model.
		if device.SettingsUnreadable || device.Generation < 1 || device.Generation > 3 || device.Model == "" ||
			(device.Generation == 1 && !IsSupportedDeviceType(device.Model)) {
			check.Unknown++
			continue
		}
		count[inUse{device.Model, device.Generation > 1}]++
	}
	schema[SchemaKeyTypeCheck] = check

	name := func(model string) string { return cmp.Or(deviceTypeNames[model], model) }
	types := make([]inUse, 0, len(count))
	for t := range count {
		types = append(types, t)
	}
	slices.SortFunc(types, func(a, b inUse) int {
		return cmp.Or(cmp.Compare(name(a.model), name(b.model)), cmp.Compare(a.model, b.model))
	})
	for _, t := range types {
		generation := 1
		if t.gen2 {
			generation = 2
		}
		note := NotOnType{DeviceType: t.model, Name: name(t.model), Devices: count[t]}
		own := GetDeviceConfigurationSchemaFor(t.model, generation)
		for field, node := range childNodes(schema) {
			markNotOn(node, childNodes(own)[field], field, t.gen2, note)
		}
	}
}

// markNotOn adds note to node, or to the nodes below it, where the device schema own cannot take it.
func markNotOn(node, own map[string]interface{}, path string, gen2 bool, note NotOnType) {
	if !anyModelWrites(node) {
		return
	}
	if !typeTakes(node, own, path, gen2) {
		notes, _ := node[SchemaKeyNotOn].([]NotOnType)
		node[SchemaKeyNotOn] = append(notes, note)
		return
	}
	for name, child := range childNodes(node) {
		markNotOn(child, childNodes(own)[name], childPath(node, path, name), gen2, note)
	}
}

// anyModelWrites says whether the template schema marks node, or a field below it, applicable.
func anyModelWrites(node map[string]interface{}) bool {
	children := childNodes(node)
	if len(children) == 0 {
		return node[SchemaKeyApplicable] == true
	}
	for _, child := range children {
		if anyModelWrites(child) {
			return true
		}
	}
	return false
}

// typeTakes says whether a type takes node, or a field below it that the template can write.
func typeTakes(node, own map[string]interface{}, path string, gen2 bool) bool {
	children := childNodes(node)
	if len(children) == 0 {
		// A one-sided path is unmarked although apply takes one of its values.
		_, oneSided := gen2OneSidedPaths[path]
		return own[SchemaKeyApplicable] == true || (gen2 && oneSided && own != nil)
	}
	for name, child := range children {
		if anyModelWrites(child) && typeTakes(child, childNodes(own)[name], childPath(node, path, name), gen2) {
			return true
		}
	}
	return false
}

// childNodes is the fields of an object node, or of the items of a list of objects. A leaf has none.
func childNodes(node map[string]interface{}) map[string]map[string]interface{} {
	properties := schemaProperties(node)
	if properties == nil {
		items, _ := node["items"].(map[string]interface{})
		properties = schemaProperties(items)
	}
	children := make(map[string]map[string]interface{}, len(properties))
	for name, child := range properties {
		if childNode, ok := child.(map[string]interface{}); ok {
			children[name] = childNode
		}
	}
	return children
}

// childPath is the path of a field below node, with "[]" for the items of a list.
func childPath(node map[string]interface{}, path, name string) string {
	if schemaProperties(node) == nil {
		return path + "[]." + name
	}
	return path + "." + name
}
