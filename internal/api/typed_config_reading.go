package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/service"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// convertToTypedConfig converts a stored configuration to the typed one. It is a typed configuration
// already, one in the stored names (a template leaves that), or a reading of a device, which the
// reader of its generation reads: the one apply, verify and the drift check use.
func (h *Handler) convertToTypedConfig(rawConfig json.RawMessage, device *database.Device) (*configuration.TypedConfiguration, *ConfigurationConversionInfo, error) {
	conversionInfo := &ConfigurationConversionInfo{
		HasRawConfig: len(rawConfig) > 0,
	}

	// Try to parse as typed configuration first
	typedConfig, err := configuration.FromJSON(rawConfig)
	if err == nil {
		// Successfully parsed as typed config
		conversionInfo.HasTypedConfig = true
		return typedConfig, conversionInfo, nil
	}

	var rawData map[string]interface{}
	if err := json.Unmarshal(rawConfig, &rawData); err != nil {
		return nil, conversionInfo, fmt.Errorf("invalid JSON configuration: %w", err)
	}

	decoder := json.NewDecoder(bytes.NewReader(rawConfig))
	decoder.DisallowUnknownFields()
	var stored configuration.DeviceConfiguration
	if decoder.Decode(&stored) == nil {
		typed, info := readStoredNames(&stored, conversionInfo)
		return typed, info, nil
	}

	if isGen2Document(rawData) {
		return convertGen2ToTypedConfig(rawConfig, conversionInfo)
	}

	return h.convertGen1ToTypedConfig(rawConfig, rawData, service.DeviceModel(device), conversionInfo)
}

// typedFromStored puts a configuration in the stored names into the typed one, which has no light
// and no action section.
func typedFromStored(stored *configuration.DeviceConfiguration) *configuration.TypedConfiguration {
	typed := &configuration.TypedConfiguration{
		WiFi: stored.WiFi, MQTT: stored.MQTT, Auth: stored.Auth, System: stored.System,
		Network: stored.Network, Cloud: stored.Cloud, Location: stored.Location,
		Relay: stored.Relay, PowerMetering: stored.PowerMetering, Dimming: stored.Dimming,
		Roller: stored.Roller, Input: stored.Input, LED: stored.LED,
	}
	if stored.CoIoT != nil {
		typed.CoIoT = &configuration.CoIoTConfig{CoIoTConfiguration: *stored.CoIoT}
	}
	return typed
}

// readStoredNames reads a stored configuration that the typed one cannot hold whole, and says what
// it does not show.
func readStoredNames(stored *configuration.DeviceConfiguration, conversionInfo *ConfigurationConversionInfo) (*configuration.TypedConfiguration, *ConfigurationConversionInfo) {
	conversionInfo.ConvertedFrom = "raw"
	conversionInfo.HasTypedConfig = true
	var unshown []string
	if stored.Actions != nil {
		unshown = append(unshown, "actions")
	}
	if stored.Light != nil {
		unshown = append(unshown, "light")
	}
	if len(unshown) > 0 {
		conversionInfo.Warnings = []string{
			"Settings the typed configuration has no place for, not shown: " + strings.Join(unshown, ", "),
		}
	}
	return typedFromStored(stored), conversionInfo
}

// gen1ShownKeys are the top-level keys of a Gen1 /settings document that are not repeated in the raw
// part. gen1FlatKeysRead adds the keys that count only when a value was taken from them.
var gen1ShownKeys = map[string]bool{
	"name": true, "discoverable": true, "mode": true, "timezone": true, "lat": true, "lng": true,
	// Sections of one model or another, shown or left to the device's page.
	"relays": true, "lights": true, "meter": true, "meters": true, "meter_0": true, "meter_1": true,
	"rollers": true, "inputs": true, "led_status_disable": true, "led_power_disable": true,
	"white": true, "effect": true, "effects": true,
	"ext_power": true, "ext_sensors": true, "temperature": true, "overtemp": true,
	"btn_type": true, "calibrated": true, "obstacle_mode": true, "brightness": true,
}

func gen1FlatKeysRead(typed *configuration.TypedConfiguration, rawData map[string]interface{}) map[string]bool {
	read := map[string]bool{}
	read["mqtt"] = holdsValue(typed.MQTT)
	read["auth"] = holdsValue(typed.Auth) && rawData["auth"] != nil
	read["login"] = holdsValue(typed.Auth)
	read["cloud"] = holdsValue(typed.Cloud)
	read["coiot"] = typed.CoIoT != nil && holdsValue(&typed.CoIoT.CoIoTConfiguration)
	if wifi := typed.WiFi; wifi != nil {
		read["wifi_sta"] = wifi.Enable != nil || wifi.SSID != nil || wifi.Password != nil || wifi.IPv4Mode != nil ||
			wifi.StaticIP != nil
		read["wifi_ap"] = holdsValue(wifi.AccessPoint)
		read["ap_roaming"] = wifi.RoamEnable != nil || wifi.RoamThreshold != nil
		read["wifirecovery_reboot_enabled"] = wifi.RecoveryReboot != nil
	}
	if system := typed.System; system != nil {
		read["sntp"] = system.SNTP != nil
		if device := system.Device; device != nil {
			read["device"] = device.Hostname != nil || device.MAC != nil
			read["eco_mode_enabled"] = device.EcoMode != nil
		}
	}
	if dimming := typed.Dimming; dimming != nil {
		read["min_brightness"] = dimming.MinBrightness != nil
		read["zcross_debounce"] = dimming.ZcrossDebounce != nil
		read["pulse_mode"] = dimming.LeadingEdge != nil
		read["warm_up"] = dimming.WarmupEnabled != nil || dimming.WarmupBrightness != nil || dimming.WarmupTime != nil
		read["fade_rate"] = dimming.FadeRate != nil
		read["transition"] = dimming.TransitionTime != nil
		read["night_mode"] = dimming.NightModeEnabled != nil || dimming.NightModeStart != nil ||
			dimming.NightModeEnd != nil || dimming.NightModeBrightness != nil
	}
	// A SHSW-25 in relay mode takes the limit from its channels, so the flat key is shown by the typed
	// value only where it says the same.
	if power := typed.PowerMetering; power != nil && power.MaxPower != nil {
		flat, ok := shelly.WholeNumber(rawData["max_power"])
		read["max_power"] = ok && flat == *power.MaxPower
	}
	return read
}

// holdsValue reports whether the reader put anything into a section.
func holdsValue[T comparable](section *T) bool {
	var none T
	return section != nil && *section != none
}

// convertGen1ToTypedConfig reads a first-generation document with the reader apply, verify and the
// drift check use, and adds what only the form shows. A top-level key it reads nothing from is kept
// in the raw part.
func (h *Handler) convertGen1ToTypedConfig(rawConfig json.RawMessage, rawData map[string]interface{}, model string, conversionInfo *ConfigurationConversionInfo) (*configuration.TypedConfiguration, *ConfigurationConversionInfo, error) {
	stored, err := configuration.NewGen1Converter(nil).FromAPIConfig(rawConfig, model)
	if err != nil {
		return nil, conversionInfo, err
	}
	typed := typedFromStored(stored)

	// Apply refuses the section of the mode the device is not in.
	if stored.System != nil && stored.System.Device != nil {
		switch configuration.StringVal(stored.System.Device.Mode, "") {
		case "roller":
			typed.Relay, typed.Input = nil, nil
		case "relay":
			typed.Roller = nil
		}
	}

	addDeviceIdentity(typed, rawData)
	h.keepTypedSpellings(typed, rawData)

	conversionInfo.ConvertedFrom = "raw"
	conversionInfo.HasTypedConfig = true
	conversionInfo.Warnings = []string{}

	read := gen1FlatKeysRead(typed, rawData)
	unread := map[string]interface{}{}
	for key, value := range rawData {
		if !gen1ShownKeys[key] && !read[key] {
			unread[key] = value
		}
	}
	if len(unread) > 0 {
		typed.Raw, err = json.Marshal(unread)
		if err != nil {
			return nil, conversionInfo, err
		}
		keys := getKeys(unread)
		slices.Sort(keys)
		conversionInfo.Warnings = append(conversionInfo.Warnings,
			"Unconverted settings stored in raw field: "+strings.Join(keys, ", "))
	}
	return typed, conversionInfo, nil
}

// addDeviceIdentity shows the host name and MAC address a reading names. They are no setting: the
// shared reader leaves them out, so that verify never compares them.
func addDeviceIdentity(typed *configuration.TypedConfiguration, rawData map[string]interface{}) {
	device, _ := rawData["device"].(map[string]interface{})
	hostname, hasHostname := device["hostname"].(string)
	mac, hasMAC := device["mac"].(string)
	if !hasHostname && !hasMAC {
		return
	}
	if typed.System == nil {
		typed.System = &configuration.SystemConfiguration{}
	}
	if typed.System.Device == nil {
		typed.System.Device = &configuration.TypedDeviceConfig{}
	}
	if hasHostname {
		typed.System.Device.Hostname = configuration.StringPtr(hostname)
	}
	if hasMAC {
		typed.System.Device.MAC = configuration.StringPtr(mac)
	}
}

// keepTypedSpellings reads the typed names that an edit can leave beside the device's own: an "auth"
// section wins over "login", and a "pass" wins over "key" or "password", even when it is null.
func (h *Handler) keepTypedSpellings(typed *configuration.TypedConfiguration, rawData map[string]interface{}) {
	auth, ok := rawData["auth"].(map[string]interface{})
	if !ok {
		auth, ok = rawData["login"].(map[string]interface{})
	}
	if ok {
		typed.Auth = h.convertAuthConfig(auth)
	}
	if typed.WiFi == nil {
		return
	}
	typedPass(rawData["wifi_sta"], &typed.WiFi.Password)
	if typed.WiFi.AccessPoint != nil {
		typedPass(rawData["wifi_ap"], &typed.WiFi.AccessPoint.Password)
	}
}

func typedPass(section interface{}, password **string) {
	data, _ := section.(map[string]interface{})
	if value, present := data["pass"]; present {
		*password = nil
		if text, ok := value.(string); ok {
			*password = &text
		}
	}
}

// passwordField reads a password under its typed name, or under the device's own name where the
// typed name is not in the map. A typed name that is present wins even when its value is not a
// string, so a null "pass" never lets the device spelling take its place.
func passwordField(data map[string]interface{}, typed, device string) (string, bool) {
	if v, present := data[typed]; present {
		s, ok := v.(string)
		return s, ok
	}
	s, ok := data[device].(string)
	return s, ok
}

// convertAuthConfig reads a login section under the typed names or the device's own.
func (h *Handler) convertAuthConfig(data map[string]interface{}) *configuration.AuthConfiguration {
	auth := &configuration.AuthConfiguration{}

	// Handle both "enable" and "enabled" (Shelly devices use "enabled")
	if enable, ok := data["enable"].(bool); ok {
		auth.Enable = configuration.BoolPtr(enable)
	} else if enabled, ok := data["enabled"].(bool); ok {
		auth.Enable = configuration.BoolPtr(enabled)
	}

	// Handle both "user" and "username" (Shelly devices use "username")
	if user, ok := data["user"].(string); ok {
		auth.Username = configuration.StringPtr(user)
	} else if username, ok := data["username"].(string); ok {
		auth.Username = configuration.StringPtr(username)
	}

	// The device spells the login password "password"; "pass" wins where a configuration has both.
	if pass, ok := passwordField(data, "pass", "password"); ok {
		auth.Password = configuration.StringPtr(pass)
	}

	if realm, ok := data["realm"].(string); ok {
		auth.Realm = configuration.StringPtr(realm)
	}

	return auth
}
