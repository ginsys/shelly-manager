package configuration

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// EveryDevice says whether every device takes all the settings of one template.
type EveryDevice struct {
	Fits    bool            `json:"fits"`
	Refused []EveryRefusing `json:"refused"`
	// LeftOut are the settings that some first generation models do not have. A send to one of them
	// leaves the setting out, so it does not count against Fits.
	LeftOut []EveryLeftOut `json:"left_out,omitempty"`
	// CheckFailed says why the check did not run. It holds no stored value.
	CheckFailed string `json:"check_failed,omitempty"`
}

// EveryLeftOut is one part that some models do not have: the name the forms give it, and the names
// of those models.
type EveryLeftOut struct {
	Name   string   `json:"name"`
	Models []string `json:"models"`
}

// EveryRefusing is one setting that not every device takes: its path, the name the forms give it, and why.
type EveryRefusing struct {
	Path string `json:"path"`
	Name string `json:"name"`
	// Models are the names of the first generation models that refuse it. AllFirstGen says all do.
	Models      []string `json:"models,omitempty"`
	AllFirstGen bool     `json:"all_first_gen,omitempty"`
	// SecondGen is "every", "some" or empty.
	SecondGen string `json:"second_gen,omitempty"`
	// Shared is "address" or "client_id" for a setting that two devices cannot both hold.
	Shared string `json:"shared,omitempty"`
}

// secondGenParts are the parts only some second generation devices have. The Gen2 check knows no
// model, so it accepts them.
var secondGenParts = []string{"relay.", "input.", "light.", "roller.", "network.eth.", "system.device.ble."}

// sentFrom is what a send to a device with only this template would check. The string says why the
// template cannot be read, without a stored value.
func (s *ConfigurationService) sentFrom(template *ServiceConfigTemplate) (*DeviceConfiguration, string) {
	const cannot = "the template cannot be read"
	var config DeviceConfiguration
	if json.Unmarshal(template.Config, &config) != nil {
		return nil, cannot
	}
	if unknown := unknownSettings(template.Config); unknown != "" {
		return nil, "the template " + unknown
	}
	raw, err := s.desiredFromLayers([]ConfigLayer{{Name: template.Name, Config: &config}})
	if err != nil {
		return nil, cannot
	}
	desired, err := parseComparableDesiredConfig(string(raw))
	if err != nil {
		return nil, cannot
	}
	return desired, ""
}

// HoldsNoSetting says that a send with only this template would send nothing. It is false for a
// template that cannot be read.
func (s *ConfigurationService) HoldsNoSetting(template *ServiceConfigTemplate) bool {
	desired, unreadable := s.sentFrom(template)
	// sendsSetting leaves out an empty network name, which a send does write.
	return unreadable == "" && !sendsSetting(*desired) && (desired.WiFi == nil || desired.WiFi.SSID == nil)
}

// FitEveryDevice checks a template that is bound to no one model: with the check a send uses, for each
// first generation model and once for the second generation, and then for what only some second
// generation devices have and what two devices cannot share. It returns nil for a template of one model
// and for one that holds no setting.
func (s *ConfigurationService) FitEveryDevice(template *ServiceConfigTemplate) *EveryDevice {
	if template.Scope == ScopeDeviceType {
		return nil
	}
	// The errors are not passed on or logged: their text can quote a stored value.
	failed := func(why string) *EveryDevice {
		s.logger.WithFields(map[string]any{"template_id": template.ID, "component": "config_service"}).
			Warn("Could not check a template against every device")
		return &EveryDevice{Refused: []EveryRefusing{}, CheckFailed: why}
	}

	desired, unreadable := s.sentFrom(template)
	if unreadable != "" {
		return failed(unreadable)
	}
	held := settingsHeld(desired)
	if len(held) == 0 {
		return nil
	}

	schema := GetDeviceConfigurationSchema("")
	channels := listChannels(desired)
	refused := map[string]*EveryRefusing{}
	entry := func(setting string) *EveryRefusing {
		if refused[setting] == nil {
			refused[setting] = &EveryRefusing{Path: setting, Name: settingName(schema, setting, channels)}
		}
		return refused[setting]
	}
	// under runs one generation's check and returns the settings it refuses, each once.
	under := func(generation int, model string) ([]string, error) {
		converter, check := s.checkFor(generation, s.loginHooks != nil)
		desired, held := desired, held
		if generation == 1 {
			desired, _ = withoutModelLacks(desired, model)
			held = settingsHeld(desired)
		}
		paths, checkErr := check(desired, model)
		// A refused section stands for what apply compares of it: not a value that apply moves to
		// the channels.
		compared := settingsHeld(withoutRoutedMaxPower(desired, model))
		if generation != 1 {
			// The second generation check compares no write-only password, so none is in a refused section.
			compared = slices.DeleteFunc(compared, func(s string) bool { return s == "wifi.password" || s == "wifi.ap.pass" })
		}
		var settings []string
		for _, path := range paths {
			settings = append(settings, settingsUnder(byChannel(path, channels), compared)...)
		}
		if generation == 1 && checkErr == nil {
			var early []string
			early, checkErr = refusedBeforeWrite(converter, desired, model)
			// These name a list entry by its channel already.
			for _, path := range early {
				for _, setting := range settingsUnder(path, held) {
					if holds(held, setting) {
						settings = append(settings, setting)
					}
				}
			}
		}
		slices.Sort(settings)
		return slices.Compact(settings), checkErr
	}

	models := SupportedDeviceTypeInfos()
	lacking := map[string][]string{}
	for _, model := range models {
		_, names := withoutModelLacks(desired, model.DeviceType)
		for _, name := range names {
			lacking[name] = append(lacking[name], model.Name)
		}
		settings, checkErr := under(1, model.DeviceType)
		if checkErr != nil {
			return failed("the settings check could not run")
		}
		for _, setting := range settings {
			r := entry(setting)
			r.Models = append(r.Models, model.Name)
			r.AllFirstGen = len(r.Models) == len(models)
		}
	}
	second, err := under(2, "")
	if err != nil {
		return failed("the settings check could not run")
	}
	for _, setting := range second {
		entry(setting).SecondGen = "every"
	}
	for _, setting := range held {
		ofSome := slices.ContainsFunc(secondGenParts, func(part string) bool { return strings.HasPrefix(setting, part) })
		if ofSome && !strings.HasSuffix(setting, ".id") && !slices.Contains(second, setting) {
			entry(setting).SecondGen = "some"
		}
	}
	// A send refuses a light the device does not report, also for an entry that holds only its id.
	if desired.Light != nil {
		for i := range desired.Light.Lights {
			// A negative number is refused as such, on its id: no second row for the entry.
			if desired.Light.Lights[i].ID < 0 {
				continue
			}
			light := byChannel(fmt.Sprintf("light.lights.%d", i), channels)
			if !slices.ContainsFunc(held, func(setting string) bool {
				return strings.HasPrefix(setting, light+".") && setting != light+".id"
			}) {
				entry(light).SecondGen = "some"
			}
		}
	}
	// No cover takes an enabled safety switch with two inputs, and a send names the switch.
	if r := desired.Roller; r != nil && r.InputMode != nil && *r.InputMode == rollerInputDual &&
		r.SafetyMode != nil && gen2CoverDirections[*r.SafetyMode] != "" {
		entry("roller.safety_mode").SecondGen = "every"
	}
	for setting, why := range oneDeviceOnly(desired) {
		entry(setting).Shared = why
	}

	fit := &EveryDevice{Fits: len(refused) == 0, Refused: []EveryRefusing{}}
	for _, setting := range slices.Sorted(maps.Keys(refused)) {
		fit.Refused = append(fit.Refused, *refused[setting])
	}
	for _, name := range slices.Sorted(maps.Keys(lacking)) {
		fit.LeftOut = append(fit.LeftOut, EveryLeftOut{Name: name, Models: lacking[name]})
	}
	return fit
}

// refusedBeforeWrite is what a first generation apply refuses before it writes and the configuration
// and the model alone decide: the mode the configuration sets, and a setting the model never takes.
// What hangs on the state of a device is not known here.
func refusedBeforeWrite(converter ConfigConverter, config *DeviceConfiguration, deviceType string) ([]string, error) {
	raw, err := converter.ToAPIConfig(config, deviceType)
	if err != nil {
		return nil, err
	}
	var apiConfig map[string]interface{}
	if err := json.Unmarshal(raw, &apiConfig); err != nil {
		return nil, err
	}
	mode, _ := apiConfig["mode"].(string)
	var paths []string
	// Ids that are not the channels would put a mode's refusal on an entry that does not hold the
	// setting. A send refuses the ids before it looks at the mode.
	if lights := relayMaps(apiConfig["lights"]); hasColorWhiteChannels(deviceType) && len(lights) > 0 &&
		idsAreChannels(config.Light.Lights, gen1LightCount(deviceType)) {
		paths = lightModePaths(mode, lights, config, deviceType)
	}
	if mode == "roller" {
		paths = append(paths, rollerInputPaths(config, deviceType)...)
	}
	// A Dimmer 1 never reports the flag that apply asks for (checkPulseModeBeforeWrite).
	if _, wanted := apiConfig["pulse_mode"]; wanted && deviceType == "SHDM-1" {
		paths = append(paths, "dimming.leading_edge")
	}
	return paths, nil
}

// idsAreChannels says that apply writes each entry of a list on the channel its id names.
func idsAreChannels(list any, count int) bool {
	ids, ok := channelIDs(reflect.ValueOf(list))
	return ok && slices.Equal(ids, gen1Channels(list, count))
}

// settingsHeld are the settings a configuration holds. The Bluetooth switch has no unset form, so a
// configuration that leaves it out holds it as off.
func settingsHeld(config *DeviceConfiguration) []string {
	held := heldSettings(config)
	s := config.System
	if s != nil && s.Device != nil && s.Device.BleConfig != nil && !s.Device.BleConfig.Enable {
		held = slices.DeleteFunc(held, func(setting string) bool { return setting == "system.device.ble.enable" })
	}
	return held
}

// holds says that the settings held have one at the path or under it.
func holds(held []string, path string) bool {
	return slices.ContainsFunc(held, func(setting string) bool {
		return setting == path || strings.HasPrefix(setting, path+".")
	})
}

// settingsUnder are the settings a refused path stands for: those held under it, the list it is a
// place in, or the path itself.
func settingsUnder(path string, held []string) []string {
	// A reason, such as "(the mode is roller)", is no part of the setting.
	plain, _, _ := strings.Cut(path, " (")
	at := strings.NewReplacer("[", ".", "]", "").Replace(plain)
	var under []string
	for _, setting := range held {
		if strings.HasPrefix(setting, at+".") && !strings.HasSuffix(setting, ".id") {
			under = append(under, setting)
		}
	}
	if len(under) > 0 {
		return under
	}
	for _, setting := range held {
		if strings.HasPrefix(at, setting+".") {
			return []string{setting}
		}
	}
	return []string{at}
}

// oneDeviceOnly are the settings of a configuration that two devices cannot both hold: a fixed address
// and an MQTT client id.
func oneDeviceOnly(config *DeviceConfiguration) map[string]string {
	shared := map[string]string{}
	set := func(value *string) bool { return value != nil && *value != "" }
	// An address the DHCP mode leaves unused is no fixed address, and the static mode alone names none.
	address := func(prefix string, mode *string, ip *StaticIPConfig) {
		if (mode != nil && *mode == "dhcp") || ip == nil || !set(ip.IP) {
			return
		}
		if mode != nil && *mode == "static" {
			shared[prefix+".ipv4mode"] = "address"
		}
		field := ".static_ip.ip"
		if prefix != "wifi" {
			field = ".ip.ip"
		}
		shared[prefix+field] = "address"
	}
	if w := config.WiFi; w != nil {
		address("wifi", w.IPv4Mode, w.StaticIP)
	}
	if n := config.Network; n != nil {
		if e := n.Ethernet; e != nil {
			address("network.eth", e.IPv4Mode, e.StaticIP)
		}
		if n.WiFi != nil && n.WiFi.STA != nil {
			address("network.wifi.sta", n.WiFi.STA.IPv4Mode, n.WiFi.STA.StaticIP)
		}
	}
	if m := config.MQTT; m != nil && set(m.ClientID) {
		shared["mqtt.id"] = "client_id"
	}
	return shared
}
