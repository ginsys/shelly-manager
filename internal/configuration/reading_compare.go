package configuration

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/rawtext"
	secrets "github.com/ginsys/shelly-manager/internal/redact"
)

// The states of a line in the table of the settings.
const (
	LineSame       = "same"
	LineDiffers    = "differs"
	LineNotSet     = "not_set"
	LineNotChecked = "not_checked"
	LineNotRead    = "not_read"
)

// Why a line has the state it has, where the state does not say it.
const (
	WhyNotInReading = "not_in_reading" // a read of the device does not ask for this setting
	WhyNotOnDevice  = "not_on_device"  // the device has no such channel or section
	WhyNotReported  = "not_reported"   // the device's firmware lacks it, so a send leaves it out
)

// KeptComparison is the desired configuration of a device against its last reading.
type KeptComparison struct {
	// ReadAt is when the device was read. Nil: there is no reading to compare with.
	ReadAt *time.Time `json:"read_at"`
	// Reason says why nothing could be compared.
	Reason  string           `json:"reason,omitempty"`
	Differs int              `json:"differs"`
	Lines   []ComparisonLine `json:"lines"`
	// NotSent names the settings a Gen1 device does not report, which a send leaves out.
	NotSent *NotSent `json:"not_sent,omitempty"`
}

// ComparisonLine is one setting, or one channel or section that the device does not have.
type ComparisonLine struct {
	Path  string `json:"path"`
	State string `json:"state"`
	Why   string `json:"why,omitempty"`
	// Set and Device are the value set here and the value of the reading. Neither is ever filled
	// for a secret.
	Set    any  `json:"set,omitempty"`
	Device any  `json:"device,omitempty"`
	Secret bool `json:"secret,omitempty"`
	// Source names the template or the device override that sets the value.
	Source string `json:"source,omitempty"`
	// Item and Name say which channel or action a line in a list belongs to.
	Item *int   `json:"item,omitempty"`
	Name string `json:"name,omitempty"`
}

// The reasons are fixed sentences: an error can quote a stored value, so it goes to the log.
const (
	reasonDesired    = "The settings stored here hold something that cannot be compared. The server log says why."
	reasonReading    = "The reading cannot be compared. The server log says why."
	reasonGeneration = "The reading does not say which generation the device is."
)

var errNoGeneration = errors.New("the reading does not say which generation the device is")

// CompareKeptReading compares the desired configuration of a device with its last stored reading,
// by the comparison that verify makes with a live device. It contacts no device and stores
// nothing. A comparison that cannot be made is no error: it says why in Reason. Wanted settings
// that cannot be read at all are an error, as they are for the configuration itself.
func (s *Service) CompareKeptReading(deviceID uint) (*KeptComparison, error) {
	var device Device
	if err := s.db.First(&device, deviceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: device %d", ErrDeviceNotFound, deviceID)
		}
		return nil, fmt.Errorf("failed to get device: %w", err)
	}
	record, err := s.ConfigurationSvc.repo.GetDevice(deviceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get device: %w", err)
	}

	answer := &KeptComparison{Lines: []ComparisonLine{}}
	desired, sources, err := s.ConfigurationSvc.GetDesiredConfig(deviceID)
	if err != nil {
		return nil, err
	}
	// Where the strict parse of apply and verify refuses the record, what it holds is listed
	// unchecked.
	if comparable, parseErr := parseComparableDesiredConfig(record.DesiredConfig); parseErr != nil {
		s.logNotCompared(deviceID, parseErr)
		answer.Reason = reasonDesired
	} else {
		desired = comparable
	}

	stored, err := s.GetDeviceConfig(deviceID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("failed to get the stored reading: %w", err)
	}
	// Only what a read stored is a reading: an edit and a restore leave the row "pending".
	read := err == nil && stored.SyncStatus == "synced" && stored.LastSynced != nil
	if read && answer.Reason == "" && rawtext.IsUnreadable(stored.Config) {
		s.logNotCompared(deviceID, errors.New("the stored reading is unreadable"))
		answer.Reason = reasonReading
	}
	if !read || answer.Reason != "" {
		state := LineNotRead
		if answer.Reason != "" {
			state = LineNotChecked
		}
		if read {
			answer.ReadAt = stored.LastSynced
		}
		answer.listSet(desired, state, sources)
		return answer, nil
	}
	answer.ReadAt = stored.LastSynced

	_, err = s.compareReading(answer, desired, sources, stored.Config, DeviceModel(device.Settings, device.Type))
	if err != nil {
		s.logNotCompared(deviceID, err)
		answer.Reason = reasonReading
		if errors.Is(err, errNoGeneration) {
			answer.Reason = reasonGeneration
		}
		answer.Lines, answer.Differs = []ComparisonLine{}, 0
		answer.listSet(desired, LineNotChecked, sources)
	}
	return answer, nil
}

// logNotCompared logs why nothing was compared. A decoder quotes a number that it cannot hold, so
// that value is left out.
func (s *Service) logNotCompared(deviceID uint, err error) {
	text := err.Error()
	var wrong *json.UnmarshalTypeError
	if errors.As(err, &wrong) {
		text = fmt.Sprintf("field %q cannot be read as %s", wrong.Field, wrong.Type)
	}
	s.logger.WithFields(map[string]any{"device_id": deviceID, "error": text}).
		Warn("The desired configuration cannot be compared with the stored reading")
}

// compareReading fills answer from one stored reading, and gives what the comparator found.
func (s *Service) compareReading(answer *KeptComparison, desired *DeviceConfiguration, sources map[string]string,
	raw json.RawMessage, deviceType string) (*CompareResult, error) {
	var document struct {
		Metadata struct {
			Generation int `json:"generation"`
		} `json:"_metadata"`
		DeviceInfo struct {
			AuthEnabled *bool `json:"auth_en"`
		} `json:"device_info"`
		Sys  json.RawMessage `json:"sys"`
		WiFi json.RawMessage `json:"wifi_sta"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, err
	}
	var converter ConfigConverter
	generation := document.Metadata.Generation
	// Without the number, the part that only one generation reports says which it is.
	reported := func(part json.RawMessage) bool { return generation == 0 && part != nil && string(part) != "null" }
	switch {
	case generation >= 2, reported(document.Sys):
		converter = NewGen2Converter(s.logger)
	case generation == 1, reported(document.WiFi):
		converter = NewGen1Converter(s.logger)
	default:
		return nil, errNoGeneration
	}
	imported, err := converter.FromAPIConfig(raw, deviceType)
	if err != nil {
		return nil, err
	}
	if _, gen2 := converter.(*Gen2Converter); gen2 && document.DeviceInfo.AuthEnabled != nil {
		imported.Auth = gen2LoginAsRead(*document.DeviceInfo.AuthEnabled)
	}

	// A read does not ask a device for its actions, so they are listed and not compared.
	compared := *comparableSettings(desired)
	compared.Actions = nil
	imported.Actions = nil
	result, notSent := NewConfigVerifier(converter, s.logger).compareRead(&compared, imported, raw, deviceType, nil)
	answer.NotSent = notSent.Named()

	listed, onDevice := map[string]bool{}, map[string]int{}
	for _, value := range result.values {
		line, ok := lineOf(value, result.items)
		if value.expected != nil {
			listed[value.path] = true
		}
		if !ok {
			continue
		}
		if value.expected != nil && !value.unset {
			line.Source = sourceOf(sources, line.Path)
		}
		before := len(answer.Lines)
		answer.add(line)
		// The device has it and the comparison was given nothing, although something may be set
		// here: verify leaves out a password and a value that is switched off.
		if value.expected == nil && len(answer.Lines) > before {
			onDevice[line.Path] = before
		}
	}

	// What is set here and no comparison looked at: passwords, values that are switched off, actions.
	left := &KeptComparison{}
	left.listSet(desired, LineNotChecked, sources)
	for _, line := range left.Lines {
		// The one model-wide limit that a Shelly 2.5 keeps per channel is compared on the channels.
		if listed[line.Path] || line.Path == "power_metering.max_power" && len(desiredChannelPower(result)) > 0 ||
			answer.underAbsent(line.Path) {
			continue
		}
		if strings.HasPrefix(line.Path, "actions.") {
			line.Why = WhyNotInReading
		}
		// system.sntp is left out as a whole section, so its server line lies under the path.
		if slices.ContainsFunc(notSent.paths, func(path string) bool {
			return line.Path == path || strings.HasPrefix(line.Path, path+".")
		}) {
			line.Why = WhyNotReported
		}
		if at, ok := onDevice[line.Path]; ok {
			line.Device = answer.Lines[at].Device
			answer.Lines[at] = line
			continue
		}
		answer.add(line)
	}
	return result, nil
}

// underAbsent reports whether path lies in a channel or section that the device does not have.
// That absence is one line.
func (c *KeptComparison) underAbsent(path string) bool {
	for _, line := range c.Lines {
		if line.Why == WhyNotOnDevice && strings.HasPrefix(path, line.Path+".") {
			return true
		}
	}
	return false
}

// desiredChannelPower lists the channel limits that the comparison was given.
func desiredChannelPower(result *CompareResult) []string {
	var paths []string
	for _, value := range result.values {
		if value.expected != nil && strings.HasPrefix(value.path, "relay.relays.") && strings.HasSuffix(value.path, ".max_power") {
			paths = append(paths, value.path)
		}
	}
	return paths
}

// lineOf makes the line of one value the comparison looked at. It gives false for a value that is
// only the number of a channel.
func lineOf(value comparedValue, items map[string]listItem) (ComparisonLine, bool) {
	line := ComparisonLine{Path: value.path, State: LineNotSet, Set: value.expected, Device: value.actual}
	switch {
	case value.expected == nil:
	case value.unset && (value.equal || !value.compared):
		line.Set = nil
	case !value.compared:
		line.State = LineNotChecked
	case value.equal:
		line.State = LineSame
	default:
		line.State = LineDiffers
	}
	// A channel or a section that the device does not have is one line, with no value of its own.
	// A single setting that the reading lacks differs and no more.
	if v := reflect.ValueOf(line.Set); v.Kind() == reflect.Struct && !isOpaqueStruct(v.Type()) {
		line.Set = nil
		if line.State == LineDiffers && value.actual == nil {
			line.Why = WhyNotOnDevice
		}
	}
	line.name(items)
	if line.Item != nil && line.State != LineDiffers && strings.HasSuffix(line.Path, ".id") {
		return line, false
	}
	return line, true
}

// name fills the channel or action of a line that stands in a list.
func (l *ComparisonLine) name(items map[string]listItem) {
	parts := strings.Split(l.Path, ".")
	for end := len(parts); end > 0; end-- {
		if item, ok := items[strings.Join(parts[:end], ".")]; ok {
			id := item.id
			l.Item, l.Name = &id, item.name
			return
		}
	}
}

// listSet adds one line for every setting that desired holds, all in one state.
func (c *KeptComparison) listSet(desired *DeviceConfiguration, state string, sources map[string]string) {
	result := &CompareResult{}
	NewConfigComparator().listDeviceOnly(reflect.ValueOf(desired), "", result)
	// Listed from the top, every path starts with the dot that joins it to nothing.
	items := map[string]listItem{}
	for path, item := range result.items {
		items[strings.TrimPrefix(path, ".")] = item
	}
	for _, value := range result.values {
		line := ComparisonLine{Path: strings.TrimPrefix(value.path, "."), State: state, Set: value.actual}
		line.name(items)
		if line.Item != nil && (strings.HasSuffix(line.Path, ".id") || line.Name != "" &&
			(strings.HasSuffix(line.Path, ".name") || strings.HasSuffix(line.Path, ".index"))) {
			continue
		}
		line.Source = sourceOf(sources, line.Path)
		c.add(line)
	}
}

// add appends a line. A secret leaves without its values.
func (c *KeptComparison) add(line ComparisonLine) {
	for _, key := range strings.Split(line.Path, ".") {
		if !secrets.IsKey(key) {
			continue
		}
		if line.State == LineNotSet {
			return
		}
		line.Secret, line.Set, line.Device = true, nil, nil
		break
	}
	if line.State == LineDiffers {
		c.Differs++
	}
	c.Lines = append(c.Lines, line)
}

// sourceOf finds where a set value comes from. A port written inside the MQTT server address and
// the model-wide power limit are compared under a path of their own. A layer sets the actions as
// one list.
func sourceOf(sources map[string]string, path string) string {
	if source, ok := sources[path]; ok {
		return source
	}
	switch {
	case strings.HasPrefix(path, "actions."):
		return sources["actions"]
	case path == "mqtt.port":
		return sources["mqtt.server"]
	case strings.HasPrefix(path, "relay.relays.") && strings.HasSuffix(path, ".max_power"):
		return sources["power_metering.max_power"]
	}
	return ""
}
