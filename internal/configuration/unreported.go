package configuration

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// A Gen1 firmware can lack a setting that came later. It takes the write without an error and does
// not report the key, so a send leaves the setting out and sends the rest, and a comparison does not
// count it (ginsys/shelly-manager#1107).

// NotSent names the settings left out: the ones the device does not report and the ones its model
// does not have.
type NotSent struct {
	Settings []string `json:"settings,omitempty"`
	Firmware string   `json:"firmware,omitempty"`
	// Model names what the model of the device does not have; no firmware brings it.
	Model []string `json:"model,omitempty"`
	paths []string
}

// Named is n for an answer, or nil when nothing was left out.
func (n NotSent) Named() *NotSent {
	if len(n.Settings) == 0 && len(n.Model) == 0 {
		return nil
	}
	return &n
}

type unreportedSetting struct {
	path string // desired configuration path
	name string // as a person reads it
	key  string // key in GET /settings, "object.key" for a nested one
	// whole names the setting when the device reports not even the object of the key.
	whole string
	// inObject marks a setting that is left out only inside an object the device does report.
	inObject bool
}

// unreportedSettings is every setting that may be left out. Nothing that signs in, joins a network,
// holds a password or names the device is on it: a missing key there stays a difference.
var unreportedSettings = []unreportedSetting{
	{path: "system.device.eco_mode", name: "Eco mode", key: "eco_mode_enabled"},
	{path: "system.device.discoverable", name: "Discoverable", key: "discoverable"},
	{path: "led.power_indication", name: "Power indication", key: "led_power_disable"},
	{path: "led.network_indication", name: "Network indication", key: "led_status_disable"},
	{path: "coiot.enable", name: "Enable CoIoT", key: "coiot.enabled", whole: "CoIoT"},
	{path: "coiot.update_period", name: "CoIoT update period", key: "coiot.update_period", whole: "CoIoT"},
	{path: "coiot.peer", name: "CoIoT peer", key: "coiot.peer", whole: "CoIoT"},
	{path: "system.sntp", name: "Time server", key: "sntp.server"},
	{path: "mqtt.clean_session", name: "MQTT clean session", key: "mqtt.clean_session", inObject: true},
	{path: "mqtt.keep_alive", name: "MQTT keep alive", key: "mqtt.keep_alive", inObject: true},
	{path: "mqtt.update_period", name: "MQTT update period", key: "mqtt.update_period", inObject: true},
	{path: "wifi.roam_enable", name: "Roaming", key: "ap_roaming.enabled"},
	{path: "wifi.roam_threshold", name: "Roaming threshold", key: "ap_roaming.threshold"},
	{path: "wifi.recovery_reboot", name: "Wi-Fi recovery restart", key: "wifirecovery_reboot_enabled"},
}

// withoutUnreported is desired without the settings that the answer to GET /settings does not
// report, with their names. With no reading nothing is left out. only, when set, narrows the choice
// to what a send left out: a key the device reported before a write and not after it is a failure.
// The caller's configuration is never changed.
func withoutUnreported(desired *DeviceConfiguration, raw json.RawMessage, only *NotSent) (*DeviceConfiguration, NotSent) {
	var left NotSent
	doc := readingOf(raw)
	if desired == nil || doc == nil {
		return desired, left
	}
	encoded, err := json.Marshal(desired)
	if err != nil {
		return desired, left
	}
	kept := &DeviceConfiguration{}
	if err := json.Unmarshal(encoded, kept); err != nil {
		return desired, left
	}
	// An empty section sets nothing, so it names nothing.
	dropEmptySections(reflect.ValueOf(kept).Elem())

	for _, s := range unreportedSettings {
		if only != nil && !slices.Contains(only.paths, s.path) {
			continue
		}
		object, _, nested := strings.Cut(s.key, ".")
		_, hasObject := doc[object]
		if !s.missingFrom(doc) || !unsetAt(reflect.ValueOf(kept).Elem(), strings.Split(s.path, ".")) {
			continue
		}
		name := s.name
		if nested && !hasObject && s.whole != "" {
			name = s.whole
		}
		left.paths = append(left.paths, s.path)
		if !slices.Contains(left.Settings, name) {
			left.Settings = append(left.Settings, name)
		}
	}
	if len(left.paths) == 0 {
		return desired, left
	}
	dropEmptySections(reflect.ValueOf(kept).Elem())
	left.Firmware = firmwareOf(doc)
	return kept, left
}

// missingFrom says that the reading doc does not report the setting. A send, the notes of the
// template form and the lists of templates and devices all judge a firmware by it.
func (s unreportedSetting) missingFrom(doc map[string]json.RawMessage) bool {
	object, _, _ := strings.Cut(s.key, ".")
	_, hasObject := doc[object]
	return lacksKey(doc, strings.Split(s.key, ".")) && (!s.inObject || hasObject)
}

// firmwareLacks is the paths of the settings that the firmware which gave this stored reading does
// not have. Without a reading there are none: nothing is called unable without proof.
func firmwareLacks(raw json.RawMessage) []string {
	doc := readingOf(raw)
	if doc == nil {
		return nil
	}
	var paths []string
	for _, s := range unreportedSettings {
		if s.missingFrom(doc) {
			paths = append(paths, s.path)
		}
	}
	return paths
}

// readingOf is the device's settings in raw, or nil when raw holds none. The mark is the wifi_sta
// object: every first-generation sample of GET /settings holds it, and it is what a Wi-Fi write must
// not be blind to. An answer without it is an error or a part of an answer and shows nothing to be
// missing, so a setting stays a failure.
func readingOf(raw json.RawMessage) map[string]json.RawMessage {
	var doc map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var station map[string]json.RawMessage
	if json.Unmarshal(doc["wifi_sta"], &station) != nil || station == nil {
		return nil
	}
	return doc
}

// unreportedExcept is the choice of withoutUnreported without the settings a refused path touches.
func unreportedExcept(refused []string) *NotSent {
	only := &NotSent{}
	under := func(path, parent string) bool { return path == parent || strings.HasPrefix(path, parent+".") }
	for _, s := range unreportedSettings {
		if !slices.ContainsFunc(refused, func(r string) bool { return under(s.path, r) || under(r, s.path) }) {
			only.paths = append(only.paths, s.path)
		}
	}
	return only
}

// modelLacks are the listed settings that apply cannot write on a first generation model, whatever
// its firmware. A model the converter does not know has a schema that says nothing.
func modelLacks(model string) []string {
	if !IsSupportedDeviceType(model) {
		return nil
	}
	own := GetDeviceConfigurationSchemaFor(model, 1)
	var paths []string
	for _, s := range unreportedSettings {
		node := own
		for _, field := range strings.Split(s.path, ".") {
			node = childNodes(node)[field]
		}
		if !anyModelWrites(node) {
			paths = append(paths, s.path)
		}
	}
	return paths
}

// lacksKey reports whether the key is absent. An object of another shape counts as reported.
func lacksKey(doc map[string]json.RawMessage, key []string) bool {
	value, ok := doc[key[0]]
	if !ok || len(key) == 1 {
		return !ok
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(value, &object) != nil || object == nil {
		return false
	}
	return lacksKey(object, key[1:])
}

// unsetAt empties the field at the configuration path and reports whether it was set.
func unsetAt(v reflect.Value, path []string) bool {
	for i := 0; i < v.NumField(); i++ {
		if name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ","); name != path[0] {
			continue
		}
		f := v.Field(i)
		if f.IsZero() {
			return false
		}
		if len(path) == 1 {
			f.SetZero()
			return true
		}
		return unsetAt(f.Elem(), path[1:])
	}
	return false
}

var firmwareVersion = regexp.MustCompile(`/v(\d+\.\d+\.\d+)`)

// firmwareOf is the version in the reading's "fw", such as "20230913-112234/v1.14.0-gcb84623".
func firmwareOf(doc map[string]json.RawMessage) string {
	var fw string
	if json.Unmarshal(doc["fw"], &fw) != nil {
		return ""
	}
	if m := firmwareVersion.FindStringSubmatch(fw); m != nil {
		return m[1]
	}
	return ""
}
