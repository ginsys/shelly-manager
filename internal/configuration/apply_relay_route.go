package configuration

import (
	"encoding/json"
	"fmt"
	"strings"
)

// gen1MaxScheduleRules is the most schedule rules a channel keeps. The Gen1 reference says "Shelly1/PM
// supports up to 18 schedule rules" and "Shelly2.5 supports up to 20 schedule rules"; the larger
// bound is used for every model, so a rule above 18 on a Shelly 1 is left to the device to refuse.
const gen1MaxScheduleRules = 20

// unsupportedRelayValues returns the paths of one relay channel whose value no device keeps: a
// negative max power, an empty schedule rule, a rule with a comma (rules are sent comma-separated)
// and more rules than gen1MaxScheduleRules.
func unsupportedRelayValues(channel int, relay SingleRelayConfig) []string {
	path := fmt.Sprintf("relay.relays[%d].", channel)
	var unsupported []string
	if relay.MaxPower != nil && *relay.MaxPower < 0 {
		unsupported = append(unsupported, path+"max_power")
	}
	// restore_last and match_input are the Gen2 words for last and switch. A Gen1 device has no such
	// words, and a template can store them.
	if relay.DefaultState != nil && (*relay.DefaultState == "restore_last" || *relay.DefaultState == "match_input") {
		unsupported = append(unsupported, path+"default_state")
	}
	if unsupportedScheduleRules(relay.ScheduleRules) {
		unsupported = append(unsupported, path+"schedule_rules")
	}
	return unsupported
}

// unsupportedScheduleRules reports a schedule no device keeps: more rules than gen1MaxScheduleRules,
// an empty rule, or a rule with a comma (rules are sent comma-separated).
func unsupportedScheduleRules(rules *[]string) bool {
	if rules == nil {
		return false
	}
	if len(*rules) > gen1MaxScheduleRules {
		return true
	}
	for _, rule := range *rules {
		if rule == "" || strings.Contains(rule, ",") {
			return true
		}
	}
	return false
}

// comparableChannelMaxPower returns desired in the shape the read-back of a Shelly 2.5 in relay
// mode has: apply routed the model-wide max_power onto every channel that states none of its own
// (routeGen1MaxPower), so the model-wide value is compared there, channel by channel, and not
// against one value the channels may rightly differ from. Any other device or mode is returned as
// it is. The caller's configuration is never changed.
func comparableChannelMaxPower(desired *DeviceConfiguration, live json.RawMessage, deviceType string) *DeviceConfiguration {
	if desired == nil || desired.PowerMetering == nil || desired.PowerMetering.MaxPower == nil || deviceType != "SHSW-25" {
		return desired
	}
	var liveConfig map[string]interface{}
	if err := json.Unmarshal(live, &liveConfig); err != nil || !gen1MaxPowerIsPerChannel(deviceType, liveConfig) {
		return desired
	}

	var relay RelayConfig
	if desired.Relay != nil {
		relay = *desired.Relay
	}
	channels := len(relayMaps(liveConfig["relays"]))
	if len(relay.Relays) > channels {
		channels = len(relay.Relays)
	}
	if channels == 0 {
		return desired
	}

	relays := make([]SingleRelayConfig, channels)
	copy(relays, relay.Relays)
	// A channel that no entry names is added with the next id the list leaves free: the list may
	// name only a later channel.
	named := make(map[int]bool, len(relay.Relays))
	for _, entry := range relay.Relays {
		named[entry.ID] = true
	}
	free := 0
	for i := range relays {
		if i >= len(relay.Relays) {
			for named[free] {
				free++
			}
			relays[i].ID = free
			free++
		}
		if relays[i].MaxPower == nil {
			relays[i].MaxPower = IntPtr(*desired.PowerMetering.MaxPower)
		}
	}
	relay.Relays = relays

	power := *desired.PowerMetering
	power.MaxPower = nil
	normalized := *desired
	normalized.Relay = &relay
	normalized.PowerMetering = &power
	if power == (PowerMeteringConfig{}) {
		// Nothing else is stated, and the read-back has no model-wide section to compare it with.
		normalized.PowerMetering = nil
	}
	return &normalized
}

// withoutRoutedMaxPower returns desired without the model-wide max_power when desired states relay
// mode on a Shelly 2.5. The pre-write round trip reads the converted document back by its own
// mode, and a 2.5 in relay mode keeps no model-wide value, so a value that apply routes onto the
// channels would otherwise read as dropped. Verify compares it channel by channel
// (comparableChannelMaxPower). Any other configuration is returned as it is; desired is never changed.
func withoutRoutedMaxPower(desired *DeviceConfiguration, deviceType string) *DeviceConfiguration {
	if desired == nil || desired.PowerMetering == nil || desired.PowerMetering.MaxPower == nil ||
		desired.System == nil || desired.System.Device == nil || desired.System.Device.Mode == nil ||
		*desired.System.Device.Mode != "relay" || deviceType != "SHSW-25" {
		return desired
	}
	power := *desired.PowerMetering
	power.MaxPower = nil
	normalized := *desired
	normalized.PowerMetering = &power
	if power == (PowerMeteringConfig{}) {
		normalized.PowerMetering = nil
	}
	return &normalized
}

// routeGen1MaxPower moves the model-wide max_power of a Shelly 2.5 in relay mode onto its channels.
// The Gen1 reference says of POST /settings max_power: "Overpower threshold in Watts for roller
// mode only. For relay mode the device keeps separate, per-channel configurations", and of
// POST /settings/relay/<n> max_power: "Set per-channel overpower threshold (used in relay mode)".
// A channel that states its own value keeps it. The mode is the one this apply writes (the mode in
// apiConfig), else the one read from the settings the device reported before the write; every other
// model, and the roller mode, is left as it is.
func routeGen1MaxPower(apiConfig map[string]interface{}, live json.RawMessage, deviceType string) {
	maxPower, ok := apiConfig["max_power"]
	if !ok || deviceType != "SHSW-25" {
		return
	}
	var liveConfig map[string]interface{}
	if err := json.Unmarshal(live, &liveConfig); err != nil {
		return
	}
	if mode, stated := apiConfig["mode"].(string); stated {
		liveConfig["mode"] = mode
	}
	if !gen1MaxPowerIsPerChannel(deviceType, liveConfig) {
		return
	}

	desired := relayMaps(apiConfig["relays"])
	channels := len(relayMaps(liveConfig["relays"]))
	if len(desired) > channels {
		channels = len(desired)
	}
	if row, known := gen1ActionTable(deviceType); known && channels < row.indexes {
		// The model's channel count is the minimum: settings read before a switch to relay mode may
		// hold only the rollers, and a desired list may state only some channels.
		channels = row.indexes
	}
	if channels == 0 {
		return
	}

	relays := make([]interface{}, channels)
	for i := range relays {
		channel := map[string]interface{}{}
		if i < len(desired) {
			for key, value := range desired[i] {
				channel[key] = value
			}
		}
		if _, own := channel["max_power"]; !own {
			channel["max_power"] = maxPower
		}
		relays[i] = channel
	}
	apiConfig["relays"] = relays
	delete(apiConfig, "max_power")
}
