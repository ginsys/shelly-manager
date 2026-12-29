package configuration

import (
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strconv"

	"github.com/ginsys/shelly-manager/internal/logging"
)

// Gen2Converter converts between the stored configuration and the document that a Gen2 or later
// device returns from Shelly.GetConfig, which is keyed by component (sys, wifi, mqtt, switch:0 and
// so on). It reads and writes the sys, mqtt, cloud, switch, input and light sections, the cover:0 roller,
// the Wi-Fi station and the eth and ble.rpc of a Pro model so far: a setting of any other section has no mapping, so the round-trip
// check in unsupportedGen2Settings refuses it before the device is touched. Each later section is added
// together with the code that writes it.
type Gen2Converter struct {
	logger *logging.Logger
}

// NewGen2Converter creates a Gen2 converter.
func NewGen2Converter(logger *logging.Logger) *Gen2Converter {
	if logger == nil {
		logger = logging.GetDefault()
	}
	return &Gen2Converter{logger: logger}
}

// Generation returns 2: Gen3 and later devices speak the same RPC.
func (c *Gen2Converter) Generation() int { return 2 }

// SupportedDeviceTypes returns no list: the Gen2 path does not match on a model name.
func (c *Gen2Converter) SupportedDeviceTypes() []string { return nil }

// FromAPIConfig reads the sys section of a Shelly.GetConfig document. A null value, such as a
// device with no name, is an unset setting.
func (c *Gen2Converter) FromAPIConfig(apiJSON json.RawMessage, _ string) (*DeviceConfiguration, error) {
	var doc map[string]interface{}
	if err := json.Unmarshal(apiJSON, &doc); err != nil {
		return nil, fmt.Errorf("failed to parse Gen2 config: %w", err)
	}
	config := &DeviceConfiguration{}
	sys, _ := doc["sys"].(map[string]interface{})

	device := &TypedDeviceConfig{}
	if raw, ok := sys["device"].(map[string]interface{}); ok {
		if name, ok := raw["name"].(string); ok {
			device.Name = StringPtr(name)
		}
		if eco, ok := raw["eco_mode"].(bool); ok {
			device.EcoMode = BoolPtr(eco)
		}
		if discoverable, ok := raw["discoverable"].(bool); ok {
			device.Discoverable = BoolPtr(discoverable)
		}
	}
	if device.Name != nil || device.EcoMode != nil || device.Discoverable != nil {
		config.System = &SystemConfiguration{Device: device}
	}

	// An empty time server means none, and cannot be told from an unset one in SNTPConfig.
	if raw, ok := sys["sntp"].(map[string]interface{}); ok {
		if server, ok := raw["server"].(string); ok && server != "" {
			if config.System == nil {
				config.System = &SystemConfiguration{}
			}
			config.System.SNTP = &SNTPConfig{Server: server}
		}
	}

	location := &LocationConfiguration{}
	if raw, ok := sys["location"].(map[string]interface{}); ok {
		if tz, ok := raw["tz"].(string); ok {
			location.Timezone = StringPtr(tz)
		}
		if lat, ok := raw["lat"].(float64); ok {
			location.Latitude = Float64Ptr(lat)
		}
		if lon, ok := raw["lon"].(float64); ok {
			location.Longitude = Float64Ptr(lon)
		}
	}
	if location.Timezone != nil || location.Latitude != nil || location.Longitude != nil {
		config.Location = location
	}

	config.MQTT = gen2MQTTFromDoc(doc["mqtt"])
	if raw, ok := doc["cloud"].(map[string]interface{}); ok {
		cloud := &CloudConfiguration{}
		if enable, ok := raw["enable"].(bool); ok {
			cloud.Enable = BoolPtr(enable)
		}
		if server, ok := raw["server"].(string); ok && server != "" {
			cloud.Server = StringPtr(server)
		}
		if cloud.Enable != nil || cloud.Server != nil {
			config.Cloud = cloud
		}
	}
	config.Relay, config.Input = gen2ChannelsFromDoc(doc)
	config.Roller = gen2CoverFromDoc(doc)
	config.Light = gen2LightsFromDoc(doc)
	config.WiFi = gen2WiFiFromDoc(doc["wifi"])
	if eth := gen2EthFromDoc(doc[gen2EthKey]); eth != nil {
		config.Network = &NetworkConfiguration{Ethernet: eth}
	}
	if ble := gen2BLEFromDoc(doc[gen2BLEKey]); ble != nil {
		if config.System == nil {
			config.System = &SystemConfiguration{Device: &TypedDeviceConfig{}}
		} else if config.System.Device == nil {
			config.System.Device = &TypedDeviceConfig{}
		}
		config.System.Device.BleConfig = ble
	}
	return config, nil
}

// UnreadKeys returns, sorted, the top-level keys of a Shelly.GetConfig document that FromAPIConfig reads
// nothing from. It looks at keys only, so a setting under a key that is read, such as sys.cfg_rev, is
// not named.
func (c *Gen2Converter) UnreadKeys(apiJSON json.RawMessage) ([]string, error) {
	var doc map[string]interface{}
	if err := json.Unmarshal(apiJSON, &doc); err != nil {
		return nil, fmt.Errorf("failed to parse Gen2 config: %w", err)
	}
	var keys []string
	for key, value := range doc {
		if !gen2KeyApplies(key, value) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys, nil
}

// redactedSecret is the text the API shows in place of a secret that is set.
const redactedSecret = "********"

// gen2MQTTFromDoc reads the mqtt section. The device returns no password. A null value, such as a
// broker that is not set, is an unset setting. The server is one "host:port" string that is split
// into server and port.
func gen2MQTTFromDoc(section interface{}) *MQTTConfiguration {
	raw, ok := section.(map[string]interface{})
	if !ok {
		return nil
	}
	mqtt := &MQTTConfiguration{}
	if enable, ok := raw["enable"].(bool); ok {
		mqtt.Enable = BoolPtr(enable)
	}
	if server, ok := raw["server"].(string); ok && server != "" {
		host, port, err := net.SplitHostPort(server)
		// A login typed on the device's own page has no brackets, which SplitHostPort refuses. Split it
		// as comparableDesired splits the saved address.
		if parts := brokerParts(server); err != nil && len(parts) == 2 {
			host, port, err = parts[0], parts[1], nil
		}
		portNumber, convErr := strconv.Atoi(port)
		if err != nil || convErr != nil {
			mqtt.Server = StringPtr(server)
		} else {
			mqtt.Server = StringPtr(host)
			mqtt.Port = IntPtr(portNumber)
		}
	}
	if user, ok := raw["user"].(string); ok {
		mqtt.User = StringPtr(user)
	}
	if id, ok := raw["client_id"].(string); ok {
		mqtt.ClientID = StringPtr(id)
	}
	if prefix, ok := raw["topic_prefix"].(string); ok {
		mqtt.TopicPrefix = StringPtr(prefix)
	}
	if rpc, ok := raw["rpc_ntf"].(bool); ok {
		mqtt.RPCNotifications = BoolPtr(rpc)
	}
	if status, ok := raw["status_ntf"].(bool); ok {
		mqtt.StatusNotification = BoolPtr(status)
	}
	return mqtt
}

// gen2MQTTToDoc returns the keys of MQTT.SetConfig that the configuration sets. The password is
// sent only with a user, and never when it is empty or is the mask the API shows: neither is a
// password. A setting with no key here, such as keep_alive, is never sent.
func gen2MQTTToDoc(m *MQTTConfiguration) map[string]interface{} {
	mqtt := map[string]interface{}{}
	if m.Enable != nil {
		mqtt["enable"] = *m.Enable
	}
	if m.Server != nil {
		server := *m.Server
		if m.Port != nil {
			server = net.JoinHostPort(server, strconv.Itoa(*m.Port))
		}
		mqtt["server"] = server
	}
	if m.User != nil {
		mqtt["user"] = *m.User
	}
	if gen2PasswordIsSet(m) {
		mqtt["pass"] = *m.Password
	}
	if m.ClientID != nil {
		mqtt["client_id"] = *m.ClientID
	}
	if m.TopicPrefix != nil {
		mqtt["topic_prefix"] = *m.TopicPrefix
	}
	if m.RPCNotifications != nil {
		mqtt["rpc_ntf"] = *m.RPCNotifications
	}
	if m.StatusNotification != nil {
		mqtt["status_ntf"] = *m.StatusNotification
	}
	return mqtt
}

// gen2PasswordIsSet reports whether the configuration holds a password to write.
func gen2PasswordIsSet(m *MQTTConfiguration) bool {
	return m.Password != nil && *m.Password != "" && *m.Password != redactedSecret
}

// ToAPIConfig returns the sys section as the config object of Sys.SetConfig, with only the keys
// the configuration sets: the documentation does not say that SetConfig merges, so a key left out
// is never sent.
func (c *Gen2Converter) ToAPIConfig(config *DeviceConfiguration, _ string) (json.RawMessage, error) {
	if config == nil {
		return nil, fmt.Errorf("config cannot be nil")
	}
	sys := map[string]interface{}{}

	device := map[string]interface{}{}
	if d := configDevice(config); d != nil {
		if d.Name != nil {
			device["name"] = *d.Name
		}
		if d.EcoMode != nil {
			device["eco_mode"] = *d.EcoMode
		}
		if d.Discoverable != nil {
			device["discoverable"] = *d.Discoverable
		}
	}
	if len(device) > 0 {
		sys["device"] = device
	}

	location := map[string]interface{}{}
	if l := config.Location; l != nil {
		if l.Timezone != nil {
			location["tz"] = *l.Timezone
		}
		if l.Latitude != nil {
			location["lat"] = *l.Latitude
		}
		if l.Longitude != nil {
			location["lon"] = *l.Longitude
		}
	}
	if len(location) > 0 {
		sys["location"] = location
	}

	if config.System != nil && config.System.SNTP != nil && config.System.SNTP.Server != "" {
		sys["sntp"] = map[string]interface{}{"server": config.System.SNTP.Server}
	}

	doc := map[string]interface{}{}
	if len(sys) > 0 {
		doc["sys"] = sys
	}
	if config.MQTT != nil {
		if mqtt := gen2MQTTToDoc(config.MQTT); len(mqtt) > 0 {
			doc["mqtt"] = mqtt
		}
	}
	if c := config.Cloud; c != nil {
		cloud := map[string]interface{}{}
		if c.Enable != nil {
			cloud["enable"] = *c.Enable
		}
		if c.Server != nil {
			cloud["server"] = *c.Server
		}
		if len(cloud) > 0 {
			doc["cloud"] = cloud
		}
	}
	if config.Network != nil {
		if eth := gen2EthToDoc(config.Network.Ethernet); len(eth) > 0 {
			doc[gen2EthKey] = eth
		}
	}
	if ble := gen2BLEToDoc(configBLE(config)); ble != nil {
		doc[gen2BLEKey] = ble
	}
	gen2ChannelsToDoc(config, doc)
	gen2CoverToDoc(config, doc)
	gen2LightToDoc(config, doc)
	if config.WiFi != nil {
		if wifi := gen2WiFiToDoc(config.WiFi); len(wifi) > 0 {
			doc["wifi"] = wifi
		}
	}
	return json.Marshal(doc)
}

func configBLE(config *DeviceConfiguration) *BLEConfig {
	if d := configDevice(config); d != nil {
		return d.BleConfig
	}
	return nil
}

func configDevice(config *DeviceConfiguration) *TypedDeviceConfig {
	if config.System == nil {
		return nil
	}
	return config.System.Device
}
