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
	WhyNotOnModel   = "not_on_model"   // the device's model lacks it, so a send leaves it out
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
	// found is what the comparator found in a stored reading, for the drift lines.
	found []ConfigDifference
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
	// reasonNothingCompared is for the device list only: the Settings tab shows each line.
	reasonNothingCompared = "Nothing set here can be compared with a reading."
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
	read := err == nil && holdsReading(*stored)
	if read {
		answer.ReadAt = stored.LastSynced
		if answer.Reason == "" {
			s.compareStored(answer, deviceID, desired, sources, stored.Config, DeviceModel(device.Settings, device.Type))
		}
	}
	if !read || answer.Reason != "" {
		state := LineNotRead
		if answer.Reason != "" {
			state = LineNotChecked
		}
		// The strict parse refused what reasonDesired lists, so that stays whole.
		had := desired
		if answer.Reason != reasonDesired {
			var lacked []string
			had, lacked = withoutModelLacks(desired, DeviceModel(device.Settings, device.Type))
			if len(lacked) > 0 {
				answer.NotSent = &NotSent{Model: lacked}
			}
		}
		answer.listSet(had, state, sources)
		answer.listLacked(desired, had, sources)
	}
	return answer, nil
}

// compareStored fills answer from a stored reading. Where nothing can be compared, answer says why
// and holds no line and no difference.
func (s *Service) compareStored(answer *KeptComparison, deviceID uint, desired *DeviceConfiguration,
	sources map[string]string, raw json.RawMessage, deviceType string) {
	var err error
	if rawtext.IsUnreadable(raw) {
		err = errors.New("the stored reading is unreadable")
	} else {
		var result *CompareResult
		if result, err = s.compareReading(answer, desired, sources, raw, deviceType); err == nil {
			answer.found = result.Differences
			return
		}
	}
	s.logNotCompared(deviceID, err)
	answer.Reason = reasonReading
	if errors.Is(err, errNoGeneration) {
		answer.Reason = reasonGeneration
	}
	answer.Lines, answer.Differs = []ComparisonLine{}, 0
}

// ListedDevice is what CheckKeptReadings needs of one device of the device list.
type ListedDevice struct {
	ID             uint
	Type           string
	Settings       string
	DesiredConfig  string
	ConfigApplied  bool
	SettingsSentAt *time.Time
}

// SettingsCheck is what the device list says of a stored reading against the saved settings.
type SettingsCheck struct {
	ReadAt  *time.Time `json:"read_at,omitempty"`
	Differs int        `json:"differs"`
	// Reason says why nothing was compared. It is one of the fixed sentences of KeptComparison.
	Reason string `json:"reason,omitempty"`
}

// CheckKeptReadings gives the comparison of CompareKeptReading, as a number, for the devices of a
// list that are marked applied. A device has no entry where no reading made after its last send
// is stored, except where its saved settings cannot be read: that entry says why, reading or not.
// It contacts no device, stores nothing and reads the stored readings once.
func (s *Service) CheckKeptReadings(devices []ListedDevice) (map[uint]*SettingsCheck, error) {
	applied := slices.DeleteFunc(slices.Clone(devices), func(d ListedDevice) bool { return !d.ConfigApplied })
	compared, err := s.compareListed(applied)
	if err != nil {
		return nil, err
	}
	checks := make(map[uint]*SettingsCheck, len(compared))
	for id, c := range compared {
		checks[id] = &SettingsCheck{ReadAt: c.ReadAt, Differs: c.Differs, Reason: c.Reason}
	}
	return checks, nil
}

// compareListed compares the devices that have saved settings with their stored readings, which it
// reads once. An applied device counts a reading only when it was made after its last send; a device
// that waits for a send counts any reading. A device has no entry where no reading counts, except
// where its saved settings cannot be read: that entry says why. The number of differences of the
// device list and of the page of differences both come from here.
func (s *Service) compareListed(devices []ListedDevice) (map[uint]*KeptComparison, error) {
	compared := map[uint]*KeptComparison{}
	type pending struct {
		device  ListedDevice
		desired *DeviceConfiguration
	}
	var waiting []pending
	var ids []uint
	for _, device := range devices {
		if !hasDesiredConfig(device.DesiredConfig) {
			continue
		}
		desired, err := parseComparableDesiredConfig(device.DesiredConfig)
		// The parser stops after the first value of a text; the Settings tab reads all of it.
		if err == nil && !json.Valid([]byte(device.DesiredConfig)) {
			err = errors.New("the saved settings are not one JSON document")
		}
		if err != nil {
			s.logNotCompared(device.ID, err)
			compared[device.ID] = &KeptComparison{Reason: reasonDesired}
			continue
		}
		if device.ConfigApplied && device.SettingsSentAt == nil {
			continue
		}
		waiting = append(waiting, pending{device, desired})
		ids = append(ids, device.ID)
	}
	if len(waiting) == 0 {
		return compared, nil
	}

	stored, err := s.storedRows(ids)
	if err != nil {
		return nil, err
	}
	for _, p := range waiting {
		row, ok := stored[p.device.ID]
		if !ok || !holdsReading(row) ||
			p.device.ConfigApplied && !row.LastSynced.After(*p.device.SettingsSentAt) {
			continue
		}
		answer := &KeptComparison{ReadAt: row.LastSynced}
		s.compareStored(answer, p.device.ID, p.desired, nil, row.Config, DeviceModel(p.device.Settings, p.device.Type))
		// Without a difference the list says "In sync", which needs one setting found equal, or
		// nothing saved that the model has.
		onlyLacked := answer.NotSent != nil && len(answer.NotSent.Model) > 0 &&
			!slices.ContainsFunc(answer.Lines, func(line ComparisonLine) bool {
				return line.State != LineNotSet && line.Why != WhyNotOnModel
			})
		if answer.Reason == "" && answer.Differs == 0 && !onlyLacked &&
			!slices.ContainsFunc(answer.Lines, func(line ComparisonLine) bool { return line.State == LineSame }) {
			answer.Reason = reasonNothingCompared
		}
		compared[p.device.ID] = answer
	}
	return compared, nil
}

// ReadingTimes gives, for each of the devices that has a stored reading, when it was read.
func (s *Service) ReadingTimes(ids []uint) (map[uint]time.Time, error) {
	var rows []DeviceConfig
	err := s.db.Select("device_id", "sync_status", "last_synced").Where("device_id IN ?", ids).Order("id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to get the times of the stored readings: %w", err)
	}
	read := make(map[uint]time.Time, len(rows))
	seen := make(map[uint]bool, len(rows))
	// As GetDeviceConfig does, the first row of a device is its reading.
	for _, row := range rows {
		if !seen[row.DeviceID] && holdsReading(row) {
			read[row.DeviceID] = *row.LastSynced
		}
		seen[row.DeviceID] = true
	}
	return read, nil
}

// StoredReadings gives, for each of the devices that has one, its stored reading. It reads the
// stored readings once.
func (s *Service) StoredReadings(ids []uint) (map[uint]json.RawMessage, error) {
	rows, err := s.storedRows(ids)
	if err != nil {
		return nil, err
	}
	readings := make(map[uint]json.RawMessage, len(rows))
	for id, row := range rows {
		if holdsReading(row) {
			readings[id] = row.Config
		}
	}
	return readings, nil
}

// storedRows gives, for each of the devices that has one, the row that holds its stored reading. It
// reads them once.
func (s *Service) storedRows(ids []uint) (map[uint]DeviceConfig, error) {
	var rows []DeviceConfig
	if err := s.db.Where("device_id IN ?", ids).Order("id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to get the stored readings: %w", err)
	}
	// As GetDeviceConfig does, the first row of a device is its reading.
	first := make(map[uint]DeviceConfig, len(rows))
	for _, row := range rows {
		if _, seen := first[row.DeviceID]; !seen {
			first[row.DeviceID] = row
		}
	}
	return first, nil
}

// holdsReading says that the row holds what a read of the device stored: an edit and a restore leave
// it "pending".
func holdsReading(row DeviceConfig) bool {
	return row.SyncStatus == "synced" && row.LastSynced != nil
}

// logNotCompared logs why nothing was compared. A decoder quotes a number that it cannot hold, so
// that value is left out.
func (s *Service) logNotCompared(deviceID uint, err error) {
	text := err.Error()
	var wrong *json.UnmarshalTypeError
	if errors.As(err, &wrong) {
		text = fmt.Sprintf("field %q cannot be read as %s", wrong.Field, wrong.Type)
	}
	var noTime *time.ParseError
	if errors.As(err, &noTime) {
		text = "a value cannot be read as a time"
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

	// What the model does not have is neither compared nor listed.
	var lacked []string
	whole := desired
	if _, gen1 := converter.(*Gen1Converter); gen1 {
		desired, lacked = withoutModelLacks(desired, deviceType)
	}

	// A read does not ask a device for its actions, so they are listed and not compared.
	compared := *comparableSettings(desired)
	compared.Actions = nil
	imported.Actions = nil
	result, notSent := NewConfigVerifier(converter, s.logger).compareRead(&compared, imported, raw, deviceType, nil)
	notSent.Model = lacked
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
	answer.listLacked(whole, desired, sources)
	return result, nil
}

// listLacked lists what is set here and the model lacks: the values of whole that kept, the same
// settings without them, does not hold. Such a line replaces one that only says what the device has.
func (c *KeptComparison) listLacked(whole, kept *DeviceConfiguration, sources map[string]string) {
	all, has := &KeptComparison{}, &KeptComparison{}
	all.listSet(whole, LineNotChecked, sources)
	has.listSet(kept, LineNotChecked, sources)
	path := func(p string) func(ComparisonLine) bool {
		return func(line ComparisonLine) bool { return line.Path == p }
	}
	for _, line := range all.Lines {
		if slices.ContainsFunc(has.Lines, path(line.Path)) {
			continue
		}
		line.Why = WhyNotOnModel
		if at := slices.IndexFunc(c.Lines, path(line.Path)); at >= 0 {
			line.Device = c.Lines[at].Device
			c.Lines[at] = line
			continue
		}
		c.add(line)
	}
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
	items := listItems(desired)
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
