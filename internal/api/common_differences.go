package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/ginsys/shelly-manager/internal/configuration"
)

// comparedDevice is a device whose import was read, with its settings by dotted path (settingsOf).
type comparedDevice struct {
	id         uint
	name       string
	model      string
	generation int
	doc        map[string]any
	settings   map[string]any
}

type settingDevice struct {
	DeviceID   uint   `json:"device_id"`
	DeviceName string `json:"device_name"`
}

type settingValue struct {
	Value   any             `json:"value"`
	Devices []settingDevice `json:"devices"`
}

// settingDifference is a setting that devices hold differently, or that some hold and others, whose
// type takes it, do not.
type settingDifference struct {
	Path string `json:"path"`
	// Values has the value more devices use first.
	Values  []*settingValue `json:"values"`
	Missing []settingDevice `json:"missing,omitempty"`
	// Only names the types that have the setting, where another compared type cannot take it.
	Only []string `json:"only,omitempty"`
}

// settingOfSomeTypes is equal on every device that holds it, and the other types cannot take it.
type settingOfSomeTypes struct {
	Path  string   `json:"path"`
	Types []string `json:"types"`
}

// settingNotInTemplate is equal on every device that holds it and still not common, because a list
// goes into a template whole or not at all.
type settingNotInTemplate struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

const (
	reasonChannelCount = "channel_count" // the devices' lists differ in length
	reasonOtherChannel = "other_channel" // another element of the list has nothing in common
)

// settingsOf lists the settings of a stripped document by dotted path. An element of a list of objects
// is keyed by its id, a list of plain values is one setting, and the MQTT broker is one setting, its
// server with its port.
func settingsOf(doc map[string]any) map[string]any {
	out := map[string]any{}
	addSettings("", doc, out)
	if server, ok := out["mqtt.server"]; ok {
		if port, has := out["mqtt.port"]; has {
			out["mqtt.server"] = fmt.Sprintf("%v:%v", server, port)
			delete(out, "mqtt.port")
		}
	}
	return out
}

func addSettings(path string, node any, into map[string]any) {
	join := func(key string) string { return strings.TrimPrefix(path+"."+key, ".") }
	switch n := node.(type) {
	case map[string]any:
		for key, child := range n {
			addSettings(join(key), child, into)
		}
	case []any:
		if len(n) == 0 {
			into[path] = n
			return
		}
		if _, objects := n[0].(map[string]any); !objects {
			into[path] = n
			return
		}
		for i, element := range n {
			object, _ := element.(map[string]any)
			key := strconv.Itoa(i)
			if id, ok := object["id"]; ok {
				key = fmt.Sprint(id)
			}
			for field, child := range object {
				if field != "id" {
					addSettings(join(key+"."+field), child, into)
				}
			}
		}
	case nil:
	default:
		into[path] = n
	}
}

// listOf splits a path at its list position: the list's prefix and the position. ok is false for a
// path outside every list.
func listOf(segments []string) (list, position string, ok bool) {
	for i, segment := range segments {
		if _, err := strconv.Atoi(segment); err == nil {
			return strings.Join(segments[:i], ".") + ".", segment, true
		}
	}
	return "", "", false
}

// positionsOf is the list positions a device holds anything under.
func positionsOf(settings map[string]any, list string) map[string]bool {
	positions := map[string]bool{}
	for path := range settings {
		if rest, ok := strings.CutPrefix(path, list); ok {
			position, _, _ := strings.Cut(rest, ".")
			positions[position] = true
		}
	}
	return positions
}

// differencesOf sorts every setting that is not in common into one of three lists. A setting that
// every holder has as an empty list is in none: a template cannot carry it.
func differencesOf(devices []*comparedDevice, common map[string]any) ([]settingDifference, []settingOfSomeTypes, []settingNotInTemplate) {
	differences, onlySome, notInTemplate := []settingDifference{}, []settingOfSomeTypes{}, []settingNotInTemplate{}
	held := map[string]bool{}
	for _, d := range devices {
		d.settings = settingsOf(d.doc)
		for path := range d.settings {
			held[path] = true
		}
	}
	paths := make([]string, 0, len(held))
	for path := range held {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	shared := settingsOf(common)
	schemas := &configuration.TypeSchemas{}
	for _, path := range paths {
		if _, ok := shared[path]; ok {
			continue
		}
		segments := strings.Split(path, ".")
		var holders, absent []*comparedDevice
		values := []*settingValue{}
		byValue := map[string]*settingValue{}
		somethingHeld := false
		for _, d := range devices {
			value, ok := d.settings[path]
			if !ok {
				absent = append(absent, d)
				continue
			}
			holders = append(holders, d)
			if list, isList := value.([]any); !isList || len(list) > 0 {
				somethingHeld = true
			}
			encoded, _ := json.Marshal(value) // a decoded JSON value encodes again
			group := byValue[string(encoded)]
			if group == nil {
				group = &settingValue{Value: value}
				byValue[string(encoded)] = group
				values = append(values, group)
			}
			group.Devices = append(group.Devices, settingDevice{DeviceID: d.id, DeviceName: d.name})
		}
		if !somethingHeld {
			continue
		}

		list, position, inList := listOf(segments)
		var missing []settingDevice
		lacking := false
		for _, d := range absent {
			// What a device of the same type holds, the type takes.
			sameType := slices.ContainsFunc(holders, func(h *comparedDevice) bool {
				return h.model == d.model && h.generation == d.generation
			})
			channelAbsent := false
			if inList {
				positions := positionsOf(d.settings, list)
				channelAbsent = len(positions) > 0 && !positions[position]
			}
			if !sameType && schemas.Lacks(d.model, d.generation, segments, channelAbsent) {
				lacking = true
				continue
			}
			missing = append(missing, settingDevice{DeviceID: d.id, DeviceName: d.name})
		}

		var types []string
		if lacking {
			for _, d := range devices {
				if _, ok := d.settings[path]; ok || slices.ContainsFunc(missing, func(m settingDevice) bool { return m.DeviceID == d.id }) {
					types = append(types, configuration.DeviceTypeName(d.model))
				}
			}
			slices.Sort(types)
			types = slices.Compact(types)
		}

		switch {
		case len(values) > 1 || len(missing) > 0:
			slices.SortStableFunc(values, func(a, b *settingValue) int { return len(b.Devices) - len(a.Devices) })
			differences = append(differences, settingDifference{Path: path, Values: values, Missing: missing, Only: types})
		case lacking:
			onlySome = append(onlySome, settingOfSomeTypes{Path: path, Types: types})
		default:
			reason := reasonOtherChannel
			if inList && slices.ContainsFunc(holders, func(h *comparedDevice) bool {
				return len(positionsOf(h.settings, list)) != len(positionsOf(holders[0].settings, list))
			}) {
				reason = reasonChannelCount
			}
			notInTemplate = append(notInTemplate, settingNotInTemplate{Path: path, Reason: reason})
		}
	}
	return differences, onlySome, notInTemplate
}

// formDeviceOf names a device whose configuration form belongs to all of them: they are one model of
// one known generation. Zero where they are not.
func formDeviceOf(devices []*comparedDevice) uint {
	if len(devices) == 0 || devices[0].generation == generationUnknown {
		return 0
	}
	for _, d := range devices[1:] {
		if d.model != devices[0].model || d.generation != devices[0].generation {
			return 0
		}
	}
	return devices[0].id
}
