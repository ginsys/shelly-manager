package configuration

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// SchemaKeyNotOn lists, on a node of a template schema, the device types in use that cannot take it.
// SchemaKeyNoDevice is set on a field that no device in use can take.
// SchemaKeyTypeCheck, on the root, says how many devices that was worked out from.
const (
	SchemaKeyNotOn     = "x-not-on"
	SchemaKeyNoDevice  = "x-no-device"
	SchemaKeyTypeCheck = "x-type-check"
)

// NotOnType is one device type of a note: its model code, its readable name and how many devices have
// it. With OlderFirmware the type takes the setting, and the devices named there do not have it.
type NotOnType struct {
	DeviceType    string   `json:"device_type"`
	Name          string   `json:"name"`
	Devices       int      `json:"devices"`
	OlderFirmware []string `json:"older_firmware,omitempty"`
}

// TypeCheck counts the devices the notes were worked out from, those among them of unknown type, and
// the first generation devices whose firmware no stored reading shows.
type TypeCheck struct {
	Devices int `json:"devices"`
	Unknown int `json:"unknown"`
	Unread  int `json:"unread"`
}

// AnnotateNotOn marks a template schema with the device types of devices that cannot take a setting:
// the schema of that type lacks it, or marks it not applicable. A section or list a type cannot take
// at all is marked once, and nothing below it names that type again. What apply writes on no model is
// left alone: the schema marks it not applicable already. A device of unknown type is counted and
// named nowhere.
//
// A first generation device whose stored reading shows that its firmware does not have a setting of
// its type is named there too, and a field no device of known type can take is marked
// SchemaKeyNoDevice.
func AnnotateNotOn(schema map[string]interface{}, devices []FitDevice) {
	type inUse struct {
		model string
		gen2  bool
	}
	type counted struct {
		FitDevice
		inUse
		lacks []string
	}
	check := TypeCheck{Devices: len(devices)}
	count := map[inUse]int{}
	var known []counted
	for _, device := range devices {
		// A Gen1 model the converter does not know has a schema that says nothing: apply does not
		// refuse by it, and that covers a Gen1 record whose model is only a display label.
		if device.SettingsUnreadable || device.Generation < 1 || device.Generation > 3 || device.Model == "" ||
			(device.Generation == 1 && !IsSupportedDeviceType(device.Model)) {
			check.Unknown++
			continue
		}
		t := inUse{device.Model, device.Generation > 1}
		count[t]++
		var lacks []string
		if !t.gen2 {
			if readingOf(device.Reading) == nil {
				check.Unread++
			}
			lacks = firmwareLacks(device.Reading)
		}
		known = append(known, counted{device, t, lacks})
	}
	schema[SchemaKeyTypeCheck] = check

	name := DeviceTypeName
	types := make([]inUse, 0, len(count))
	for t := range count {
		types = append(types, t)
	}
	slices.SortFunc(types, func(a, b inUse) int {
		return cmp.Or(cmp.Compare(name(a.model), name(b.model)), cmp.Compare(a.model, b.model))
	})
	own := map[inUse]map[string]interface{}{}
	for _, t := range types {
		generation := 1
		if t.gen2 {
			generation = 2
		}
		note := NotOnType{DeviceType: t.model, Name: name(t.model), Devices: count[t]}
		own[t] = GetDeviceConfigurationSchemaFor(t.model, generation)
		for field, node := range childNodes(schema) {
			markNotOn(node, childNodes(own[t])[field], field, t.gen2, note)
		}
	}
	if len(known) == 0 {
		return
	}
	// The notes of older firmware stand after those of the types.
	for _, t := range types {
		for _, setting := range unreportedSettings {
			var older []string
			for _, device := range known {
				if device.inUse == t && slices.Contains(device.lacks, setting.path) {
					older = append(older, cmp.Or(device.Name, fmt.Sprintf("Device %d", device.ID)))
				}
			}
			if len(older) == 0 {
				continue
			}
			node, ownNode := schema, own[t]
			for _, field := range strings.Split(setting.path, ".") {
				node, ownNode = childNodes(node)[field], childNodes(ownNode)[field]
			}
			// A type that lacks the setting is named by its type already.
			if typeTakes(node, ownNode, setting.path, t.gen2) {
				notes, _ := node[SchemaKeyNotOn].([]NotOnType)
				node[SchemaKeyNotOn] = append(notes, NotOnType{DeviceType: t.model, Name: name(t.model),
					Devices: len(older), OlderFirmware: older})
			}
		}
	}
	for field, node := range childNodes(schema) {
		takers := make([]taker, 0, len(known))
		for _, device := range known {
			takers = append(takers, taker{childNodes(own[device.inUse])[field], device.gen2, device.lacks})
		}
		markNoDevice(node, field, takers)
	}
}

// taker is one device in use at a node of the template schema: the same node of the schema of its
// type, and what its firmware lacks.
type taker struct {
	own   map[string]interface{}
	gen2  bool
	lacks []string
}

// markNoDevice marks each field at or below node that apply writes on some model and that no device
// still listed can take.
func markNoDevice(node map[string]interface{}, path string, devices []taker) {
	children := childNodes(node)
	if len(children) == 0 {
		takes := func(d taker) bool { return typeTakes(node, d.own, path, d.gen2) }
		if node[SchemaKeyApplicable] == true && !slices.ContainsFunc(devices, takes) {
			node[SchemaKeyNoDevice] = true
		}
		return
	}
	for name, child := range children {
		at := childPath(node, path, name)
		below := make([]taker, 0, len(devices))
		for _, d := range devices {
			if !slices.Contains(d.lacks, at) {
				below = append(below, taker{childNodes(d.own)[name], d.gen2, d.lacks})
			}
		}
		markNoDevice(child, at, below)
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
