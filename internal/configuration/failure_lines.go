package configuration

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	secrets "github.com/ginsys/shelly-manager/internal/redact"
)

// What a send did not bring about, in the words of a person. The setting names are the titles of
// the configuration schema, joined as the pages join them.

// writtenAs maps the name of a refused write, where apply reports the device's own word, to its
// setting.
var writtenAs = map[string]string{
	"name": "system.device.name", "eco_mode_enabled": "system.device.eco_mode",
	"discoverable": "system.device.discoverable", "sntp": "system.sntp",
	"timezone": "location.tz", "lat": "location.lat", "lng": "location.lng",
	"max_power": "power_metering.max_power", "cloud.enabled": "cloud.enable",
	"led_power_disable": "led.power_indication", "led_status_disable": "led.network_indication",
	"ap_roaming_enabled": "wifi.roam_enable", "ap_roaming_threshold": "wifi.roam_threshold",
	"wifirecovery_reboot_enabled": "wifi.recovery_reboot",
}

// RefusedWriteLine says that the device did not confirm the write of an ApplyFailure.Path.
func RefusedWriteLine(path string) string {
	if setting, ok := writtenAs[path]; ok {
		path = setting
	}
	return SettingName(nil, path) + ": the device did not confirm the write"
}

// DifferenceLines says what a read-back difference is: one line, or one for each setting of a
// section that the device does not report. desired names the channel a path stands in.
func DifferenceLines(desired *DeviceConfiguration, d ConfigDifference) []string {
	diffs := []ConfigDifference{d}
	if v := reflect.Indirect(reflect.ValueOf(d.Expected)); d.Actual == nil && v.Kind() == reflect.Struct && !isOpaqueStruct(v.Type()) {
		section := &CompareResult{}
		NewConfigComparator().listDeviceOnly(v, d.Path, section)
		diffs = diffs[:0]
		for _, value := range section.values {
			diffs = append(diffs, ConfigDifference{Path: value.path, Expected: value.actual})
		}
	}
	lines := make([]string, 0, len(diffs))
	for _, leaf := range diffs {
		leaf = MaskDifference(leaf)
		lines = append(lines, SettingName(desired, leaf.Path)+": "+differenceWords(leaf)+".")
	}
	return lines
}

// differenceWords never shows a secret, and only a single value.
func differenceWords(d ConfigDifference) string {
	secret := slices.ContainsFunc(strings.Split(d.Path, "."), secrets.IsKey)
	wanted, plain := said(d.Expected)
	has, plainHas := said(d.Actual)
	switch {
	case d.Actual == nil && d.Expected != nil && (secret || !plain):
		return "the device does not report it"
	case secret || !plain:
		return "the device holds a different value"
	case d.Actual == nil:
		return "wanted " + wanted + ", the device does not report it"
	case !plainHas:
		return "the device holds a different value"
	}
	return "wanted " + wanted + ", the device has " + has
}

// said is a single value as a person reads it.
func said(value any) (string, bool) {
	switch v := value.(type) {
	case bool:
		if v {
			return "on", true
		}
		return "off", true
	case string:
		if v == "" {
			return "nothing", true
		}
		return v, v != secrets.Placeholder
	case json.Number, float64, int:
		return fmt.Sprint(v), true
	}
	return "", false
}

// SettingName is a setting as the pages name it, such as "MQTT Settings › Server", or
// "Relay 0 › Name" for one in a channel.
func SettingName(desired *DeviceConfiguration, path string) string {
	listed := &CompareResult{}
	NewConfigComparator().listDeviceOnly(reflect.ValueOf(desired), "", listed)

	node := GetConfigurationSchema()
	keys := strings.Split(path, ".")
	var names []string
	for i, key := range keys {
		if number, err := strconv.Atoi(key); err == nil && i > 0 {
			// Listed from the top, a path starts with the dot that joins it to nothing.
			if item, ok := listed.items["."+strings.Join(keys[:i+1], ".")]; ok {
				number = item.id
			}
			node, _ = node["items"].(map[string]interface{})
			names = []string{fmt.Sprintf("%s %d", strings.TrimSuffix(label(keys[i-1]), "s"), number)}
			continue
		}
		properties, _ := node["properties"].(map[string]interface{})
		node, _ = properties[key].(map[string]interface{})
		title, _ := node["title"].(string)
		if title == "" {
			title = label(key)
		}
		names = append(names, title)
	}
	return strings.Join(names, " › ")
}

// label is the name of a key that the schema gives no title.
func label(key string) string {
	text := strings.ReplaceAll(key, "_", " ")
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}
