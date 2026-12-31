package configuration

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/seal"
	secrets "github.com/ginsys/shelly-manager/internal/redact"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// Why a drift check could not check a device, kept in the run's result beside the error text. The
// first four and FailureNoAddress are reasons of a search too (database.ProblemLoginNeeded and the
// ones beside it).
const (
	FailureLoginNeeded        = "login_needed"
	FailureStoredLoginRefused = "stored_login_refused"
	FailureNoAnswer           = "no_answer"
	FailureReadFailed         = "read_failed"
	FailureOtherDevice        = "other_device"
	FailureDeviceRemoved      = "device_removed"
	FailureNoAddress          = "no_address"
)

// failureReason is the code of a failed check of the device with these record settings.
func failureReason(err error, settings string) string {
	switch {
	// Not ErrDeviceNotFound: the comparison says that for any failed read of the record.
	case errors.Is(err, gorm.ErrRecordNotFound):
		return FailureDeviceRemoved
	// Before ErrDeviceIdentity, which it is too.
	case errors.Is(err, ErrNoAddress):
		return FailureNoAddress
	case errors.Is(err, ErrDeviceIdentity):
		return FailureOtherDevice
	// The repair is the login on the device's page, where a refused one is repaired.
	case errors.Is(err, seal.ErrGone):
		return FailureStoredLoginRefused
	case shelly.IsAuthError(err):
		if user, pass := storedLogin(settings); user != "" && pass != "" {
			return FailureStoredLoginRefused
		}
		return FailureLoginNeeded
	case shelly.IsNoAnswer(err):
		return FailureNoAnswer
	}
	return FailureReadFailed
}

// storedLogin is the login that a device record holds, "" and "" where it holds none.
func storedLogin(settings string) (user, pass string) {
	var stored struct {
		AuthUser string `json:"auth_user"`
		AuthPass string `json:"auth_pass"`
	}
	// Settings that do not parse hold no login that anything could send.
	_ = json.Unmarshal([]byte(settings), &stored)
	if stored.AuthUser == "" && stored.AuthPass == "" {
		if user, pass, ok := LegacyDeviceAuth(settings); ok {
			return user, pass
		}
	}
	return stored.AuthUser, stored.AuthPass
}

// DriftChannel is the channel that a difference of a list setting belongs to.
type DriftChannel struct {
	Item int    `json:"item"`
	Name string `json:"name,omitempty"`
}

// driftChannels names the channel of each difference that stands in a list, by the path of the
// difference. A path counts channels by their place in the lists that were compared, which are not
// always the saved ones, so the names come from the comparison and are kept with the result.
func driftChannels(differences []ConfigDifference, items map[string]listItem) map[string]DriftChannel {
	var channels map[string]DriftChannel
	for _, d := range differences {
		line := ComparisonLine{Path: d.Path}
		line.name(items)
		if line.Item == nil {
			continue
		}
		if channels == nil {
			channels = map[string]DriftChannel{}
		}
		channels[d.Path] = DriftChannel{Item: *line.Item, Name: line.Name}
	}
	return channels
}

// listItems are the channels and actions that desired holds, by their paths.
func listItems(desired *DeviceConfiguration) map[string]listItem {
	result := &CompareResult{}
	NewConfigComparator().listDeviceOnly(reflect.ValueOf(desired), "", result)
	// Listed from the top, every path starts with the dot that joins it to nothing.
	items := map[string]listItem{}
	for path, item := range result.items {
		items[strings.TrimPrefix(path, ".")] = item
	}
	return items
}

// RunCounts says in numbers what a run found. Errors are the devices that could not be checked,
// NoSettings those with no saved settings and LeftOut those not started because the run ended
// early: its time limit, or a stop of the server.
type RunCounts struct {
	Total      int `json:"total"`
	InSync     int `json:"in_sync"`
	Drifted    int `json:"drifted"`
	Errors     int `json:"errors"`
	NoSettings int `json:"no_settings"`
	LeftOut    int `json:"left_out"`
}

// DriftRunSummary is a run with what it found in numbers, read from its result.
type DriftRunSummary struct {
	DriftDetectionRun
	Counts *RunCounts `json:"counts,omitempty"` // nil where the run has no result that can be read
}

// readRunResult reads the stored result of a run.
func readRunResult(raw json.RawMessage) (*BulkDriftResult, *RunCounts, error) {
	var result BulkDriftResult
	if json.Unmarshal(raw, &result) != nil {
		// The error of the decoder can quote a value of the result, and the caller logs it.
		return nil, nil, errors.New("the stored result is not a drift result")
	}
	counts := &RunCounts{Total: result.Total, InSync: result.InSync, Drifted: result.Drifted, Errors: result.Errors}
	for _, r := range result.Results {
		switch {
		case r.Status != BulkStatusSkipped:
		case r.Error == ReasonCallEnded:
			counts.LeftOut++
		default:
			counts.NoSettings++
		}
	}
	return &result, counts, nil
}

// UncheckedDevice is a device that a run could not check. It never holds the text of the error,
// which a device writes in part.
type UncheckedDevice struct {
	ID     uint
	Name   string
	Reason string
}

// DriftedDevice is a device that a run found drifted, with the settings that differed.
type DriftedDevice struct {
	ID         uint
	Name       string
	ComparedAt time.Time // when the run compared this device
	KeptComparison
}

// DriftRunDetail is one run with what it found. The run's result document is left out.
type DriftRunDetail struct {
	Run       DriftRunSummary
	Drifted   []DriftedDevice
	Unchecked []UncheckedDevice
}

// GetDriftScheduleRun returns one run of a schedule with its devices, under the names they had then.
// A run that does not exist, or is another schedule's, is gorm.ErrRecordNotFound.
func (s *Service) GetDriftScheduleRun(scheduleID, runID uint) (*DriftRunDetail, error) {
	detail := &DriftRunDetail{Drifted: []DriftedDevice{}, Unchecked: []UncheckedDevice{}}
	if err := s.db.Where("schedule_id = ?", scheduleID).First(&detail.Run.DriftDetectionRun, runID).Error; err != nil {
		return nil, err
	}
	raw := detail.Run.Results
	detail.Run.Results = nil
	if len(raw) == 0 { // the run did not get as far as a result
		return detail, nil
	}
	result, counts, err := readRunResult(raw)
	if err != nil {
		return nil, fmt.Errorf("read the result of the drift run: %w", err)
	}
	detail.Run.Counts = counts
	for _, r := range result.Results {
		switch {
		case r.Status == "error":
			reason := r.Reason
			if reason == "" { // a result from before the codes: nothing is guessed from its text
				reason = FailureReadFailed
			}
			detail.Unchecked = append(detail.Unchecked, UncheckedDevice{ID: r.DeviceID, Name: r.DeviceName, Reason: reason})
		case r.Drift != nil:
			detail.Drifted = append(detail.Drifted, DriftedDevice{ID: r.DeviceID, Name: r.DeviceName,
				ComparedAt: r.Drift.DriftDetected, KeptComparison: runLines(r)})
		}
	}
	return detail, nil
}

// runLines are the stored differences of a device as the lines of the settings table.
func runLines(r DriftResult) KeptComparison {
	answer := KeptComparison{Lines: []ComparisonLine{}}
	for _, stored := range r.Drift.Differences {
		d := MaskDifference(stored) // a result from before a mask was added is masked here
		line := ComparisonLine{Path: d.Path, State: LineDiffers, Set: d.Expected, Device: d.Actual}
		// A whole section has no value of its own to show.
		if _, section := d.Expected.(map[string]any); section {
			line.Set = nil
			if d.Actual == nil {
				line.Why = WhyNotOnDevice
			}
		}
		if channel, ok := r.Channels[d.Path]; ok {
			line.Item, line.Name = &channel.Item, channel.Name
		}
		answer.add(line)
		// add takes both values of a secret. Each side says whether it has one, so that the page
		// can say which side that is.
		if added := &answer.Lines[len(answer.Lines)-1]; added.Secret {
			added.Set, added.Device = secretSide(d.Expected), secretSide(d.Actual)
		}
	}
	return answer
}

// secretSide is what a line says of one side of a secret: nothing, an empty text, or the mask.
func secretSide(value any) any {
	if value == nil || value == "" {
		return value
	}
	return secrets.Placeholder
}
