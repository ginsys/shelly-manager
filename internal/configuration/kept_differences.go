package configuration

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
		sent := device.SettingsSentAt
		entry.BeforeSend = sent != nil && answer.ReadAt != nil && !answer.ReadAt.After(*sent)
		entry.Lines = []ComparisonLine{}
		for _, line := range answer.Lines {
			if line.State == LineDiffers {
				entry.Lines = append(entry.Lines, line)
			}
		}
		found = append(found, entry)
	}
	return found, notCompared, nil
}
