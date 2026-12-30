package configuration

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// partsAModelMayLack are the parts of a configuration that are left out where the model does not have
// them. The list is closed: a login, Wi-Fi, MQTT, the device name and an action are never left out,
// and a part added later is refused until it is listed here.
var partsAModelMayLack = []string{
	"dimming", "input", "led", "light", "power_metering", "relay", "roller", "system.device.mode",
}

// gen1Schemas are the settings schemas of the supported first generation models, by model code. They
// are read only.
var gen1Schemas = sync.OnceValue(func() map[string]map[string]interface{} {
	schemas := map[string]map[string]interface{}{}
	for _, model := range SupportedDeviceTypeInfos() {
		schemas[model.DeviceType] = GetDeviceConfigurationSchemaFor(model.DeviceType, 1)
	}
	return schemas
})

// withoutModelLacks returns desired without what the model of the device does not have and another
// first generation model has, with the names the forms give what was left out. A send leaves it out,
// and no comparison looks at it. A value the model has but cannot take stays, and so does a setting
// no first generation model writes. An unknown model keeps everything. The caller's configuration is
// never changed.
func withoutModelLacks(desired *DeviceConfiguration, model string) (*DeviceConfiguration, []string) {
	own, known := gen1Schemas()[model]
	if desired == nil || !known {
		return desired, nil
	}
	encoded, err := json.Marshal(desired)
	if err != nil {
		return desired, nil
	}
	filled := &DeviceConfiguration{}
	if err = json.Unmarshal(encoded, filled); err != nil {
		return desired, nil
	}
	// An empty section sets nothing, so it names nothing.
	dropEmptySections(reflect.ValueOf(filled).Elem())
	if encoded, err = json.Marshal(filled); err != nil {
		return desired, nil
	}
	var doc map[string]any
	if err = json.Unmarshal(encoded, &doc); err != nil {
		return desired, nil
	}

	paths := removeLacked(doc, own, "", "")
	if len(paths) == 0 {
		return desired, nil
	}
	if encoded, err = json.Marshal(doc); err != nil {
		return desired, nil
	}
	kept := &DeviceConfiguration{}
	if err = json.Unmarshal(encoded, kept); err != nil {
		return desired, nil
	}
	dropEmptySections(reflect.ValueOf(kept).Elem())

	schema, channels := GetDeviceConfigurationSchema(""), listChannels(desired)
	var names []string
	for _, path := range paths {
		name := settingName(schema, byChannel(path, channels), channels)
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return kept, names
}

// removeLacked deletes from doc what the model of the schema node own lacks, and returns the paths
// of what it deleted. at is the path of doc with the places of list entries, field without them.
func removeLacked(doc map[string]any, own map[string]interface{}, at, field string) []string {
	var removed []string
	for _, key := range slices.Sorted(maps.Keys(doc)) {
		path, name := strings.TrimPrefix(at+"."+key, "."), strings.TrimPrefix(field+"."+key, ".")
		within := slices.ContainsFunc(partsAModelMayLack, func(part string) bool {
			return name == part || strings.HasPrefix(name, part+".")
		})
		above := slices.ContainsFunc(partsAModelMayLack, func(part string) bool {
			return strings.HasPrefix(part, name+".")
		})
		// The id says which entry an entry is and is no setting.
		if key == "id" || !within && !above {
			continue
		}
		node := childNodes(own)[key]
		entries := entriesOf(doc[key])
		if entries == nil {
			if within && !anyModelWrites(node) && someModelWrites(name) {
				delete(doc, key)
				removed = append(removed, path)
			}
			continue
		}
		var below []string
		onlyIDs := true
		for i, entry := range entries {
			entryPath := path
			if _, list := doc[key].([]any); list {
				entryPath = path + "." + strconv.Itoa(i)
			}
			below = append(below, removeLacked(entry, node, entryPath, name)...)
			for left := range entry {
				onlyIDs = onlyIDs && left == "id"
			}
		}
		// A part the model does not have at all is named once, not setting by setting.
		if within && onlyIDs && !anyModelWrites(node) && someModelWrites(name) {
			delete(doc, key)
			below = []string{path}
		}
		removed = append(removed, below...)
	}
	return removed
}

// entriesOf are the objects of a value: the object itself, or the entries of a list of objects. A
// setting that is a value or a list of values has none.
func entriesOf(value any) []map[string]any {
	switch v := value.(type) {
	case map[string]any:
		return []map[string]any{v}
	case []any:
		var entries []map[string]any
		for _, item := range v {
			entry, ok := item.(map[string]any)
			if !ok {
				return nil
			}
			entries = append(entries, entry)
		}
		return entries
	}
	return nil
}

// someModelWrites says that apply writes the setting at the path, or one below it, on a first
// generation model.
func someModelWrites(path string) bool {
	for _, node := range gen1Schemas() {
		for _, field := range strings.Split(path, ".") {
			node = childNodes(node)[field]
		}
		if anyModelWrites(node) {
			return true
		}
	}
	return false
}
