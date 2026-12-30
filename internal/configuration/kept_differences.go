package configuration

import (
	"strings"
	"time"
)

// The kinds of a device on the page of the settings that differ.
const (
	KindDrifted = "drifted"
	KindNotSent = "not_sent"
)

// DeviceDifferences is a device whose last reading differs from what was sent to it, or that waits
// for a send. Its lines are those that differ.
type DeviceDifferences struct {
	ID   uint
	Kind string
	// BeforeSend says that the reading is not newer than the last send.
	BeforeSend bool
	KeptComparison
}

// KeptDifferences gives, in the order of devices, the drifted ones and those that wait for a send,
// and the number of sent ones that could not be compared. It contacts no device.
func (s *Service) KeptDifferences(devices []ListedDevice) ([]DeviceDifferences, int, error) {
	compared, err := s.compareListed(devices)
	if err != nil {
		return nil, 0, err
	}
	// Saved settings that cannot be read leave the reading unlooked at; its age is still said.
	var undated []uint
	for id, answer := range compared {
		if answer.Reason == reasonDesired {
			undated = append(undated, id)
		}
	}
	var read map[uint]time.Time
	if len(undated) > 0 {
		if read, err = s.ReadingTimes(undated); err != nil {
			return nil, 0, err
		}
	}
	var found []DeviceDifferences
	notCompared := 0
	for _, device := range devices {
		if !hasDesiredConfig(device.DesiredConfig) {
			continue
		}
		answer, kind := compared[device.ID], KindNotSent
		switch {
		case device.ConfigApplied && (answer == nil || answer.Reason != ""):
			notCompared++
			continue
		case device.ConfigApplied && answer.Differs == 0:
			continue
		case device.ConfigApplied:
			kind = KindDrifted
		case answer == nil:
			answer = &KeptComparison{}
		}
		entry := DeviceDifferences{ID: device.ID, Kind: kind, KeptComparison: *answer}
		if at, ok := read[device.ID]; ok {
			entry.ReadAt = &at
		}
		// A device that waits with nothing to compare is still told what a send leaves out.
		if kind == KindNotSent && entry.NotSent == nil {
			entry.NotSent = modelNotSent(device)
		}
		sent := device.SettingsSentAt
		entry.BeforeSend = sent != nil && entry.ReadAt != nil && !entry.ReadAt.After(*sent)
		entry.Lines = []ComparisonLine{}
		for _, line := range answer.Lines {
			if line.State != LineDiffers {
				continue
			}
			if line.Path == "mqtt.server" {
				line.Set, line.Device = withoutLogin(line.Set), withoutLogin(line.Device)
			}
			entry.Lines = append(entry.Lines, line)
		}
		found = append(found, entry)
	}
	return found, notCompared, nil
}

// modelNotSent names what a send to the device leaves out because its model does not have it.
func modelNotSent(device ListedDevice) *NotSent {
	desired, err := parseComparableDesiredConfig(device.DesiredConfig)
	if err != nil {
		return nil
	}
	_, lacked := withoutModelLacks(desired, DeviceModel(device.Settings, device.Type))
	if len(lacked) == 0 {
		return nil
	}
	return &NotSent{Model: lacked}
}

// withoutLogin masks a login typed in front of a broker address. A password has a field of its own,
// and one written here leaves the server in no difference and on no page of differences.
func withoutLogin(value any) any {
	address, ok := value.(string)
	if at := strings.LastIndex(address, "@"); ok && at >= 0 {
		return redactedSecret + address[at:]
	}
	return value
}
