package api

import (
	"bytes"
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
	// channels is, per list of objects, the ids of its items, those holding no setting included.
	channels map[string]map[string]bool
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
// server with its port. channels receives the ids of each such list.
func settingsOf(doc map[string]any, channels map[string]map[string]bool) map[string]any {
	out := map[string]any{}
	addSettings("", doc, out, channels)
	if server, ok := out["mqtt.server"]; ok {
		if port, has := out["mqtt.port"]; has {
			out["mqtt.server"] = fmt.Sprintf("%v:%v", server, port)
			delete(out, "mqtt.port")
		}
	}
	return out
}

func addSettings(path string, node any, into map[string]any, channels map[string]map[string]bool) {
	join := func(key string) string { return strings.TrimPrefix(path+"."+key, ".") }
	switch n := node.(type) {
	case map[string]any:
		for key, child := range n {
			addSettings(join(key), child, into, channels)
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
			if channels[path+"."] == nil {
				channels[path+"."] = map[string]bool{}
			}
			channels[path+"."][key] = true
			for field, child := range object {
				if field != "id" {
					addSettings(join(key+"."+field), child, into, channels)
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

// allHold says that every device holds the setting with this value. The common part pairs list items by
// position, so it can name an id under which the devices do not agree.
func allHold(devices []*comparedDevice, path string, value any) bool {
	want, _ := json.Marshal(value) // a decoded JSON value encodes again
	return !slices.ContainsFunc(devices, func(d *comparedDevice) bool {
		held, ok := d.settings[path]
		got, _ := json.Marshal(held)
		return !ok || !bytes.Equal(got, want)
	})
}

// differencesOf sorts every setting that is not in common into one of three lists. A setting that
// every holder has as an empty list is in none: a template cannot carry it.
func differencesOf(devices []*comparedDevice, common map[string]any) ([]settingDifference, []settingOfSomeTypes, []settingNotInTemplate) {
	differences, onlySome, notInTemplate := []settingDifference{}, []settingOfSomeTypes{}, []settingNotInTemplate{}
	held := map[string]bool{}
	for _, d := range devices {
		d.channels = map[string]map[string]bool{}
		d.settings = settingsOf(d.doc, d.channels)
		for path := range d.settings {
			held[path] = true
		}
	}
	paths := make([]string, 0, len(held))
	for path := range held {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	shared := settingsOf(common, map[string]map[string]bool{})
	schemas := &configuration.TypeSchemas{}
	for _, path := range paths {
		if value, ok := shared[path]; ok && allHold(devices, path, value) {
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
		lacking, mayHave := false, false
		for _, d := range absent {
			// What a device of the same type holds, the type takes.
			sameType := slices.ContainsFunc(holders, func(h *comparedDevice) bool {
				return h.model == d.model && h.generation == d.generation
			})
			channelAbsent := false
			if inList {
				channelAbsent = len(d.channels[list]) > 0 && !d.channels[list][position]
			}
			if !sameType && schemas.Lacks(d.model, d.generation, segments, channelAbsent) {
				lacking = true
				continue
			}
			mayHave = mayHave || !sameType && !configuration.KnowsType(d.model, d.generation)
			missing = append(missing, settingDevice{DeviceID: d.id, DeviceName: d.name})
		}

		// "Only these types have it" also says that the others do not, so it needs every one of them known.
		var types []string
		if lacking && !mayHave {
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
				return len(h.channels[list]) != len(holders[0].channels[list])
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
	if len(devices) == 0 || devices[0].generation == generationUnknown || devices[0].model == "" {
		return 0
	}
	for _, d := range devices[1:] {
		if d.model != devices[0].model || d.generation != devices[0].generation {
			return 0
		}
	}
	return devices[0].id
}
