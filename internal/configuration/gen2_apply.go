package configuration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ginsys/shelly-manager/internal/shelly"
)

// Gen2ConfigClient is what the Gen2 apply needs from a client: one <Component>.SetConfig call that
// returns the restart_required answer of the device. *gen2.Client implements it. A client that
// does not stays refused with ErrUnsupportedGeneration, whatever generation it reports.
type Gen2ConfigClient interface {
	CallConfigSetter(ctx context.Context, method string, params map[string]interface{}) (restartRequired bool, err error)
}

// gen2Sections lists the sections of the Gen2 config document that apply writes, in order, with
// the RPC method that writes each. Later slices add their sections here.
var gen2Sections = []struct {
	key    string
	method string
}{
	{"sys", "Sys.SetConfig"},
	{"mqtt", "MQTT.SetConfig"},
	{"cloud", "Cloud.SetConfig"},
	{gen2BLEKey, "BLE.SetConfig"},
	{gen2EthKey, "Eth.SetConfig"},
}

// gen2ApplyKeys are the fixed top-level keys of a Gen2 config document that apply writes. The
// channel sections switch:N, input:N and light:N are written too (gen2KeyApplies), and wifi is last.
// cover:0 is the one cover the stored roller maps to (gen2_cover.go); eth and ble are the Pro
// models' components (gen2_eth_ble.go).
var gen2ApplyKeys = map[string]bool{"sys": true, "mqtt": true, "cloud": true, "wifi": true, gen2CoverKey: true, gen2EthKey: true, gen2BLEKey: true}

// gen2Write is one SetConfig call of an apply: the section key, the method and its parameters.
type gen2Write struct {
	key    string
	method string
	params map[string]interface{}
	body   map[string]interface{}
}

// gen2WritesOf lists the calls an apply makes, in order: the fixed sections, then each input, then
// each switch, then each light, by id, then the cover, then the Wi-Fi access point, roaming and station. An input
// comes before the switch it drives, because the type of the input must be set before the in_mode
// of the switch (follow and flip need an input that has a state). A device in cover profile has no
// switch, so the cover has no order to keep against one. The station comes last: the device
// reconnects about a second after it, and an access point switched on is on before the station moves.
func gen2WritesOf(apiConfig map[string]interface{}) []gen2Write {
	var writes []gen2Write
	for _, section := range gen2Sections {
		if body, ok := apiConfig[section.key].(map[string]interface{}); ok && len(body) > 0 {
			writes = append(writes, gen2Write{key: section.key, method: section.method, params: map[string]interface{}{"config": body}, body: body})
		}
	}
	for _, channel := range []struct{ kind, method string }{{"input", "Input.SetConfig"}, {"switch", "Switch.SetConfig"}, {"light", "Light.SetConfig"}} {
		for _, id := range gen2ChannelIDs(apiConfig, channel.kind) {
			key := channel.kind + ":" + strconv.Itoa(id)
			if body, ok := apiConfig[key].(map[string]interface{}); ok && len(body) > 0 {
				writes = append(writes, gen2Write{key: key, method: channel.method, params: map[string]interface{}{"id": id, "config": body}, body: body})
			}
		}
	}
	if body, ok := apiConfig[gen2CoverKey].(map[string]interface{}); ok && len(body) > 0 {
		writes = append(writes, gen2Write{key: gen2CoverKey, method: "Cover.SetConfig", params: map[string]interface{}{"id": 0, "config": body}, body: body})
	}
	for _, part := range []string{"ap", "roam", "sta"} {
		if keys := gen2WiFiPart(apiConfig, part); len(keys) > 0 {
			writes = append(writes, gen2Write{key: "wifi." + part, method: "WiFi.SetConfig", params: map[string]interface{}{"config": map[string]interface{}{part: keys}}, body: keys})
		}
	}
	return writes
}

// applyCheck returns the paths of a desired configuration that apply cannot write.
type applyCheck func(desired *DeviceConfiguration, deviceType string) ([]string, error)

// applyPathFor picks the converter and the refusal check for a client. Generation 1 takes the
// Gen1 path. A later generation takes the Gen2 path only when the client can call the
// <Component>.SetConfig methods; any other client is refused before anything is written.
func (s *ConfigurationService) applyPathFor(client ShellyClient, loginSupported bool) (ConfigConverter, applyCheck, error) {
	generation := client.GetGeneration()
	_, gen2 := client.(Gen2ConfigClient)
	if generation == 1 || (generation >= 2 && gen2) {
		converter, check := s.checkFor(generation, loginSupported)
		return converter, check, nil
	}
	return nil, nil, fmt.Errorf("%w: generation %d", ErrUnsupportedGeneration, generation)
}

// checkFor is the refusal check of generation 1, or of a later one, with the converter it reads by.
func (s *ConfigurationService) checkFor(generation int, loginSupported bool) (ConfigConverter, applyCheck) {
	if generation == 1 {
		converter := NewGen1Converter(s.logger)
		return converter, func(desired *DeviceConfiguration, deviceType string) ([]string, error) {
			return unsupportedApplySettings(converter, desired, deviceType, loginSupported)
		}
	}
	converter := NewGen2Converter(s.logger)
	return converter, func(desired *DeviceConfiguration, _ string) ([]string, error) {
		return unsupportedGen2Settings(converter, desired, loginSupported)
	}
}

// unsupportedGen2Settings returns the sorted paths of desired that the Gen2 apply cannot write
// and read back. Only the sys, mqtt, cloud, switch, input and light sections, the cover, the Wi-Fi
// and the login have a mapping so far, so every other populated setting is reported through the round trip: the
// converter drops it, and it is missing on the way back. loginSupported says whether the caller can
// store a new login (LoginHooks): without it every login setting is refused. An MQTT password with no user is refused
// too: the device takes the password only together with the user.
func unsupportedGen2Settings(converter ConfigConverter, desired *DeviceConfiguration, loginSupported bool) ([]string, error) {
	// A setting with no key, or a value no Gen2 word names, is named on its own: left in, the round
	// trip reports the whole section.
	unsupported, mapped := unmappedMQTTSettings(desired.MQTT)
	channelPaths, checkedChannels, keptChannels := unmappedChannelSettings(desired)
	unsupported = append(unsupported, channelPaths...)
	lightPaths, lightRest, keptLights := unmappedLightSettings(desired.Light)
	unsupported = append(unsupported, lightPaths...)
	keptChannels["light.lights"] = keptLights
	rollerPaths, rollerRest := unmappedRollerSettings(desired.Roller)
	unsupported = append(unsupported, rollerPaths...)
	wifiPaths, wifiRest := unmappedWiFiSettings(desired.WiFi)
	unsupported = append(unsupported, wifiPaths...)
	unsupported = append(unsupported, unmappedLoginSettings(desired.Auth, loginSupported)...)
	unsupported = append(unsupported, unmappedEthSettings(desired.Network)...)
	unsupported = append(unsupported, unmappedBLESettings(desired.System)...)
	checked := *checkedChannels
	checked.MQTT = mapped
	checked.Roller = rollerRest
	checked.Light = lightRest
	checked.WiFi = wifiRest
	checked.Auth = nil // the login is written with Shelly.SetAuth and read from the device info, not from the document

	apiJSON, err := converter.ToAPIConfig(&checked, "")
	if err != nil {
		return nil, fmt.Errorf("failed to convert desired config: %w", err)
	}
	var apiConfig map[string]interface{}
	if err = json.Unmarshal(apiJSON, &apiConfig); err != nil {
		return nil, fmt.Errorf("failed to parse converted config: %w", err)
	}

	for key, value := range apiConfig {
		if !gen2KeyApplies(key, value) {
			unsupported = append(unsupported, key)
		}
	}

	// A device reports the input that a mode belongs to, but a document that only writes the mode
	// holds it in switch:N and no input:N. Give the round trip the input a device would have.
	if checked.Input != nil {
		for _, in := range checked.Input.Inputs {
			key := "input:" + strconv.Itoa(in.ID)
			if _, held := apiConfig[key]; !held && in.Mode != nil {
				apiConfig[key] = map[string]interface{}{}
			}
		}
	}
	roundTrip, err := json.Marshal(apiConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to check converted config: %w", err)
	}

	back, err := converter.FromAPIConfig(roundTrip, "")
	if err != nil {
		return nil, fmt.Errorf("failed to check converted config: %w", err)
	}
	// Channels pair by id, as verify does: a desired list may skip an id or sit in any order.
	for _, diff := range NewChannelIDConfigComparator().Compare(&checked, back).Differences {
		if diff.Actual == nil {
			unsupported = append(unsupported, originalChannelPath(diff.Path, keptChannels))
		}
	}

	// The device takes any string as a time server, so a typo would silently stop its clock.
	// The Gen1 rule applies: a plain host name or IPv4 address. A host:port form is refused too.
	if desired.System != nil && desired.System.SNTP != nil && desired.System.SNTP.Server != "" && !validTimeServer(desired.System.SNTP.Server) {
		unsupported = append(unsupported, "system.sntp.server")
	}

	if desired.MQTT != nil && gen2PasswordIsSet(desired.MQTT) && desired.MQTT.User == nil {
		unsupported = append(unsupported, "mqtt.pass")
	}
	// The device stores one host:port string. A server that has a port and a separate port would be
	// written as host:port:port. A bracketed IPv6 endpoint in one string is read back split, and the
	// verify step shared with Gen1 does not split it, so IPv6 takes a host and a port apart.
	if m := desired.MQTT; m != nil && m.Server != nil {
		if host, _, splitErr := net.SplitHostPort(*m.Server); splitErr == nil && (m.Port != nil || strings.Contains(host, ":")) {
			unsupported = append(unsupported, "mqtt.server")
		}
	}

	sort.Strings(unsupported)
	out := unsupported[:0]
	for i, path := range unsupported {
		if i == 0 || path != unsupported[i-1] {
			out = append(out, path)
		}
	}
	return out, nil
}

// unmappedMQTTSettings returns the paths of the MQTT settings that MQTT.SetConfig has no key for
// here, and the rest of the section, or nil when nothing else is set.
func unmappedMQTTSettings(m *MQTTConfiguration) ([]string, *MQTTConfiguration) {
	if m == nil {
		return nil, nil
	}
	rest := *m
	var paths []string
	if rest.CleanSession != nil {
		paths, rest.CleanSession = append(paths, "mqtt.clean_session"), nil
	}
	if rest.KeepAlive != nil {
		paths, rest.KeepAlive = append(paths, "mqtt.keep_alive"), nil
	}
	if rest.MaxQueuedMessages != nil {
		paths, rest.MaxQueuedMessages = append(paths, "mqtt.max_qos_msgs"), nil
	}
	if rest.RetainPeriod != nil {
		paths, rest.RetainPeriod = append(paths, "mqtt.retain"), nil
	}
	if rest.UpdatePeriod != nil {
		paths, rest.UpdatePeriod = append(paths, "mqtt.update_period"), nil
	}
	if rest.UseClientCert != nil {
		paths, rest.UseClientCert = append(paths, "mqtt.ssl_ca"), nil
	}
	if rest.EnableSNI != nil {
		paths, rest.EnableSNI = append(paths, "mqtt.enable_sni"), nil
	}
	if rest == (MQTTConfiguration{}) {
		return paths, nil
	}
	return paths, &rest
}

// applyGen2Config applies a configuration to a Gen2 or later device. It has its own flow because
// the device decides whether a write needs a reboot: the Gen1 reboot rules do not apply, and a
// reboot happens only when an answer says restart_required, or a cover write changes
// invert_directions (applyGen2Sections).
func (a *ConfigApplier) applyGen2Config(ctx context.Context, client ShellyClient, config *DeviceConfiguration, deviceType string, result *ApplyResult, startTime time.Time) (*ApplyResult, error) {
	setter, ok := client.(Gen2ConfigClient)
	if !ok {
		return nil, fmt.Errorf("%w: the client cannot write Gen2 settings", ErrUnsupportedGeneration)
	}

	apiJSON, err := a.converter.ToAPIConfig(config, deviceType)
	if err != nil {
		return nil, fmt.Errorf("failed to convert config to API format: %w", err)
	}
	var apiConfig map[string]interface{}
	if err = json.Unmarshal(apiJSON, &apiConfig); err != nil {
		return nil, fmt.Errorf("failed to parse API config: %w", err)
	}
	readLive := liveReaderOf(client)
	result.stationMoves, err = prepareWiFiStation(ctx, readLive, apiConfig)
	if err != nil {
		return nil, err
	}
	if result.stationMoves && config.Auth != nil && config.Auth.Enable != nil {
		// Where the answer of either change is lost, the other cannot be told apart, and the stored
		// login could no longer be trusted. Nothing has been written yet.
		return nil, &refusedBeforeWriteError{fmt.Errorf("%w: auth.enable: a login change cannot be applied together with a change of the Wi-Fi network; apply them one at a time", ErrUnsupportedSettings)}
	}
	for _, write := range gen2WritesOf(apiConfig) {
		result.SettingsCount += len(gen2Leaves(write.key, write.body))
	}

	owedBefore, err := refuseFromLiveDevice(ctx, client, readLive, config, apiConfig, result.stationMoves)
	if err != nil {
		return nil, err
	}

	// A reboot an earlier apply left owed stays owed until a reboot succeeds.
	if a.owed != nil && a.owed.pending {
		result.RequiresReboot = true
		result.Warnings = append(result.Warnings, "Device reboot still owed from an earlier apply")
	}

	if err = a.guardWrite(ctx); err != nil {
		return nil, err
	}
	if err := a.applyGen2Sections(ctx, setter, apiConfig, result, owedBefore); err != nil {
		return nil, fmt.Errorf("device rejected the login while applying: %w", err)
	}
	if err := a.applyGen2Login(ctx, client, config.Auth, result); err != nil {
		return nil, err
	}

	result.Duration = time.Since(startTime)
	result.Success = result.FailedCount == 0

	a.logger.WithFields(map[string]any{
		"device_ip":       client.GetIP(),
		"device_type":     deviceType,
		"settings_count":  result.SettingsCount,
		"applied_count":   result.AppliedCount,
		"failed_count":    result.FailedCount,
		"requires_reboot": result.RequiresReboot,
		"duration_ms":     result.Duration.Milliseconds(),
		"component":       "config_applier",
	}).Info("Gen2 configuration apply completed")

	return result, nil
}

// refuseFromLiveDevice stops an apply, before the first write, on what only the live document can say.
// The device is read once for every check, and only when the configuration sets an input mode, a
// switch or input key that a device may lack, or the cover; a device that cannot be read is refused
// too. The result names the sections whose write owes a restart before the request goes out, with the
// reason: a cover that changes the direction (refuseUncoverableRoller) and an Ethernet section that
// changes a value (refuseEthernet). Ethernet adds an Eth.GetStatus read, and a WiFi.GetStatus read when
// the Ethernet address differs, only for a change that can move the device off the manager's address.
func refuseFromLiveDevice(ctx context.Context, client ShellyClient, readLive liveReader, config *DeviceConfiguration, apiConfig map[string]interface{}, stationMoves bool) (owed map[string]string, err error) {
	withMode := false
	if config.Input != nil {
		for _, in := range config.Input.Inputs {
			if in.Mode != nil {
				if _, ok := gen2InModes[*in.Mode]; ok {
					withMode = true
				}
			}
		}
	}
	// Against an empty document every desired key is missing, so this learns whether any is desired.
	withKeys := len(unreportedChannelKeys(nil, config)) > 0
	withCover := false
	if body, ok := apiConfig[gen2CoverKey].(map[string]interface{}); ok && len(body) > 0 {
		withCover = true
	}
	withEth, withBLE := len(gen2Body(apiConfig, gen2EthKey)) > 0, len(gen2Body(apiConfig, gen2BLEKey)) > 0
	withLight := config.Light != nil && len(config.Light.Lights) > 0
	if !withMode && !withKeys && !withCover && !withEth && !withBLE && !withLight {
		return nil, nil
	}

	what := "a switch or input setting"
	switch {
	case withMode:
		what = "an input mode"
	case withCover:
		what = "the cover"
	case withEth:
		what = "the Ethernet settings"
	case withBLE:
		what = "the Bluetooth settings"
	case withLight:
		what = "a light"
	}
	doc, err := readLive(ctx)
	if err != nil {
		return nil, &refusedBeforeWriteError{fmt.Errorf("could not read the device before writing %s: %w", what, err)}
	}
	if err = refuseInputIDWithMode(doc, config); err != nil {
		return nil, err
	}
	if err = refuseRemappedInputs(doc, config); err != nil {
		return nil, err
	}
	missing := unreportedChannelKeys(doc, config)
	missing = append(missing, unreportedEthBLEKeys(doc, apiConfig)...)
	if len(missing) > 0 {
		return nil, &refusedBeforeWriteError{fmt.Errorf("%w: %s: the device's firmware does not report the key, so nothing was written", ErrUnsupportedSettings, strings.Join(missing, ", "))}
	}
	if err = refuseUnreportedLights(doc, apiConfig, config.Light); err != nil {
		return nil, err
	}
	reversesCover, err := refuseUncoverableRoller(doc, apiConfig)
	if err != nil {
		return nil, err
	}
	// A station password is no network move, but a wrong one strands a device reached over Wi-Fi as a
	// moved network does, so an Ethernet change is held back from both.
	_, sendsPassword := gen2WiFiStation(apiConfig)["pass"]
	ethChanged, err := refuseEthernet(ctx, client, doc, apiConfig, stationMoves || sendsPassword)
	if err != nil {
		return nil, err
	}
	owed = map[string]string{}
	if reversesCover {
		owed[gen2CoverKey] = "a changed motor direction needs a restart"
	}
	if ethChanged {
		owed[gen2EthKey] = "an Ethernet change needs a restart"
	}
	for key, reason := range reversedSwitches(doc, config) {
		owed[key] = reason
	}
	return owed, nil
}

// liveReader returns the device's parsed configuration. liveReaderOf reads it at most once per apply,
// so the Wi-Fi check and the checks of refuseFromLiveDevice see one snapshot and cost one GetConfig.
type liveReader func(ctx context.Context) (map[string]interface{}, error)

func liveReaderOf(client ShellyClient) liveReader {
	var (
		read bool
		doc  map[string]interface{}
		err  error
	)
	return func(ctx context.Context) (map[string]interface{}, error) {
		if !read {
			read = true
			var live *shelly.DeviceConfig
			if live, err = client.GetConfig(ctx); err == nil {
				err = json.Unmarshal(live.Raw, &doc)
			}
		}
		return doc, err
	}
}

// gen2Body returns the keys a converted document holds for one section, or nil.
func gen2Body(apiConfig map[string]interface{}, key string) map[string]interface{} {
	body, _ := apiConfig[key].(map[string]interface{})
	return body
}

// refuseRemappedInputs refuses an apply that would put the mode of input N on a switch that runs
// another input. The mode of an input is written as the in_mode of switch N, and a model with a
// selectable input (input_id) runs the mode on the input that switch names, so the write would
// change the behavior of the wrong input. Only a switch that names another input is refused: one with
// no input_id, or its own, is written as before. A device that reports no switch N at all (a light
// device) is refused too, because the write would come back as a failed row.
func refuseRemappedInputs(doc map[string]interface{}, config *DeviceConfiguration) error {
	if config.Input == nil {
		return nil
	}
	var paths, noSwitch []string
	for i, in := range config.Input.Inputs {
		if in.Mode == nil {
			continue
		}
		if _, ok := gen2InModes[*in.Mode]; !ok {
			continue
		}
		path := "input.inputs." + strconv.Itoa(i) + ".mode"
		sw, held := doc["switch:"+strconv.Itoa(in.ID)].(map[string]interface{})
		if !held {
			noSwitch = append(noSwitch, path)
		} else if selected, ok := sw["input_id"].(float64); ok && selected != float64(in.ID) {
			paths = append(paths, path)
		}
	}
	if len(noSwitch) > 0 {
		return &refusedBeforeWriteError{fmt.Errorf("%w: %s: the device reports no switch of that number, and the mode is written to the switch", ErrUnsupportedSettings, strings.Join(noSwitch, ", "))}
	}
	if len(paths) == 0 {
		return nil
	}
	return &refusedBeforeWriteError{fmt.Errorf("%w: %s: the switch of that input runs another input, and the mode is written to the switch", ErrUnsupportedSettings, strings.Join(paths, ", "))}
}

// applyGen2Sections writes each section the configuration sets. A section the device refuses is
// recorded and the next one is tried, except when the device rejects the login: every later write
// would be rejected too, so that error stops the apply and is returned.
//
// An answer that asks for a restart is recorded as owed right away, when the owed flag is
// persisted. Unlike the Gen1 flow, a write whose answer was lost is not recorded beforehand,
// because the device, not the manager, decides whether it needs a restart.
//
// A section in owedBefore (section key to reason) owes a restart whether or not the answer says so: a
// cover write that changes invert_directions, and an Ethernet write that changes a value, because the
// references say each requires a restart (known from the live read). That is known before the request,
// so it is recorded before it: a lost answer must not lose it.
func (a *ConfigApplier) applyGen2Sections(ctx context.Context, setter Gen2ConfigClient, apiConfig map[string]interface{}, result *ApplyResult, owedBefore map[string]string) error {
	// The MQTT and Wi-Fi passwords stay out of every error, log line and failure, whichever section fails.
	var secret string
	if mqtt, ok := apiConfig["mqtt"].(map[string]interface{}); ok {
		secret, _ = mqtt["pass"].(string)
	}
	if secret == "" {
		secret, _ = gen2WiFiStation(apiConfig)["pass"].(string)
	}
	if secret == "" {
		secret, _ = gen2WiFiPart(apiConfig, "ap")["pass"].(string)
	}
	for _, section := range gen2WritesOf(apiConfig) {
		leaves := gen2Leaves(section.key, section.body)

		if reason, owed := owedBefore[section.key]; owed {
			a.markGen2RestartOwed(section.method, reason, result)
		}
		restart, err := setter.CallConfigSetter(ctx, section.method, section.params)
		if err != nil {
			if secret != "" {
				// A device may echo a request in any encoding, and no list of encodings is
				// complete, so while the apply holds a password the text of every error is hidden
				// whole. The cause stays for errors.Is.
				err = &redactedError{
					msg: "the device refused the " + section.method + " write; its error text is hidden because this apply holds a password",
					err: err,
				}
			}
			if section.key == "wifi.sta" && result.stationMoves && !deviceAnswered(err) {
				// No answer is not a refusal: the device may have taken the new network and left
				// this address before it replied. The write is neither a failure nor an applied
				// setting, and the read that follows decides. The restart the answer would have
				// asked for is unknown, so none is requested.
				a.logger.WithFields(map[string]any{
					"error":     err.Error(),
					"method":    section.method,
					"component": "config_applier",
				}).Warn("No answer to the " + section.key + " write after a network change; the read that follows decides")
				continue
			}
			a.logger.WithFields(map[string]any{
				"error":     err.Error(),
				"method":    section.method,
				"component": "config_applier",
			}).Warn("Failed to apply " + section.key + " settings")
			for _, leaf := range leaves {
				value := fmt.Sprintf("%v", leaf.value)
				if strings.HasSuffix(leaf.path, ".pass") {
					value = redactedSecret
				}
				result.Failures = append(result.Failures, ApplyFailure{Path: leaf.path, Value: value, Error: err.Error()})
			}
			result.FailedCount += len(leaves)
			if shelly.IsAuthError(err) {
				return err
			}
			continue
		}
		result.AppliedCount += len(leaves)

		if restart {
			a.markGen2RestartOwed(section.method, section.method+" asked for a restart", result)
		}
	}
	return nil
}

// markGen2RestartOwed records that a restart is owed, with the reason the warning gives.
func (a *ConfigApplier) markGen2RestartOwed(method, reason string, result *ApplyResult) {
	if !result.RequiresReboot {
		result.RequiresReboot = true
		result.Warnings = append(result.Warnings,
			"Device reboot required for some settings to take effect ("+reason+")")
	}
	if a.owed == nil || a.owed.pending {
		return
	}
	if err := a.owed.store(true); err != nil {
		// A reboot that fails after this would leave nothing owed. Failing the apply keeps it
		// from rebooting or verifying. The API shows a failure by its path only, so the warning
		// carries what is still to do.
		result.Failures = append(result.Failures, ApplyFailure{
			Path:  "reboot",
			Value: method,
			Error: "the restart the device asked for could not be recorded as owed: " + err.Error(),
		})
		result.FailedCount++
		result.Warnings = append(result.Warnings,
			"The device asked for a restart that could not be recorded as owed. Reboot the device by hand, then apply again.")
		return
	}
	a.owed.pending = true
}

type gen2Leaf struct {
	path  string
	value interface{}
}

// gen2Leaves returns the settings of one section as dotted paths, sorted, such as sys.device.name.
func gen2Leaves(prefix string, body map[string]interface{}) []gen2Leaf {
	var leaves []gen2Leaf
	for key, value := range body {
		path := prefix + "." + key
		if nested, ok := value.(map[string]interface{}); ok {
			leaves = append(leaves, gen2Leaves(path, nested)...)
			continue
		}
		leaves = append(leaves, gen2Leaf{path: path, value: value})
	}
	sort.Slice(leaves, func(i, j int) bool { return leaves[i].path < leaves[j].path })
	return leaves
}

// unmappedLoginSettings returns the paths of a desired login that the Gen2 apply refuses, before
// anything is written. A Gen2 device has one user, admin; the password is write-only. Every rule
// keeps the manager from holding a login the device does not accept: it is stored after the device
// took it, and only the one it took.
func unmappedLoginSettings(auth *AuthConfiguration, loginSupported bool) []string {
	if auth == nil {
		return nil
	}
	if auth.Enable == nil && auth.Username == nil && auth.Password == nil && auth.Realm == nil {
		return nil
	}
	if !loginSupported {
		return []string{"auth.enable"}
	}
	var paths []string
	if auth.Realm != nil {
		paths = append(paths, "auth.realm")
	}
	switch {
	case auth.Enable == nil:
		paths = append(paths, "auth.enable")
	case *auth.Enable:
		if auth.Username == nil || *auth.Username != gen2LoginUser {
			paths = append(paths, "auth.user")
		}
		if auth.Password == nil || !gen2WiFiPasswordUsable(*auth.Password) {
			paths = append(paths, "auth.pass")
		}
	default:
		if auth.Username != nil {
			paths = append(paths, "auth.user")
		}
		if auth.Password != nil {
			paths = append(paths, "auth.pass")
		}
	}
	return paths
}

// gen2LoginUser is the one user a Gen2 device allows.
const gen2LoginUser = "admin"

// gen2LoginUnansweredWarning is the warning of a login write that got no answer. A failure's text
// never reaches the caller, so the warning carries the difference from a refusal.
const gen2LoginUnansweredWarning = "The device gave no answer to the login write; it may have switched its login, so the stored login may now be stale. If the next request is refused, store the right login with PUT /devices/{id}/config/auth"

// gen2LoginRefused reports whether the device wrote an answer to the login write: an error of its
// own or a status. A reply that ends early or is not JSON holds an underlying error and proves
// nothing about whether the device took the request, so it is not an answer.
func gen2LoginRefused(err error) bool {
	var deviceErr *shelly.DeviceError
	return errors.As(err, &deviceErr) && deviceErr.Err == nil
}

// applyGen2Login writes the login last, with Shelly.SetAuth, and only when everything before it
// went through, so the stored login and the cached client never fall behind the device. The device
// never returns the password, but the call carries ha1, which is enough to answer a digest
// challenge: the text of a device error is never kept for this write, only whether the device
// answered. Nothing is stored on a failure, and an answer that never arrived says the stored login
// may now be stale. A device that rejects the manager's own login stops the apply.
func (a *ConfigApplier) applyGen2Login(ctx context.Context, client ShellyClient, auth *AuthConfiguration, result *ApplyResult) error {
	if !a.writeLogin || result.FailedCount > 0 || auth == nil || auth.Enable == nil {
		return nil
	}
	enabled := *auth.Enable
	username, password := "", ""
	if enabled && auth.Username != nil && auth.Password != nil {
		username, password = *auth.Username, *auth.Password
	}
	result.SettingsCount++
	failure := ApplyFailure{Path: "auth", Value: "enable"}

	loginClient, ok := client.(LoginSettingsClient)
	if !ok {
		failure.Error = errNoLoginClient.Error()
		result.Failures = append(result.Failures, failure)
		result.FailedCount++
		return nil
	}

	var err error
	if enabled {
		err = loginClient.SetAuth(ctx, username, password)
	} else {
		err = loginClient.ResetAuth(ctx)
	}
	if err != nil {
		if shelly.IsAuthError(err) {
			return fmt.Errorf("device rejected the login while applying: %w", shelly.ErrAuthRequired)
		}
		failure.Error = "the device refused the login write"
		if !gen2LoginRefused(err) {
			failure.Error = "no answer to the login write; the stored login may now be stale"
			result.Warnings = append(result.Warnings, gen2LoginUnansweredWarning)
		}
		result.Failures = append(result.Failures, failure)
		result.FailedCount++
		return nil
	}

	result.AppliedCount++
	result.login = &LoginChange{Enabled: enabled}
	if enabled {
		result.login.Username, result.login.Password = username, password
	}
	return nil
}
