package service

import (
	"crypto/rand"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database"
)

// checkWorkers is how many devices a check reads at once.
const checkWorkers = 5

// StartDeviceCheck claims a check of the devices and returns the work of it, for the caller to run
// once. It returns nil work when a search or a check already runs, on this server or another. It
// checks the devices that only names, and every device where it names none; a name without a device
// is left out.
func (s *ShellyService) StartDeviceCheck(only ...uint) (func() *database.DeviceSearch, error) {
	devices, err := s.DB.GetDevices()
	if err != nil {
		return nil, err
	}
	if len(only) > 0 {
		devices = slices.DeleteFunc(devices, func(d database.Device) bool { return !slices.Contains(only, d.ID) })
	}
	// Before the claim, so that a check that does not start leaves no running one.
	logins, err := s.loginsToTry("", "")
	if err != nil {
		return nil, err
	}
	check := &database.DeviceSearch{RunID: rand.Text(), Phase: database.SearchChecking, Found: len(devices)}
	claimed, err := s.claimRun(check)
	if err != nil || !claimed {
		return nil, err
	}
	return func() *database.DeviceSearch {
		s.runDeviceCheck(check, devices, logins, only)
		return check
	}, nil
}

// runDeviceCheck reads every device once, a few at a time, and keeps what it could not read. It
// writes nothing to a device. It stops when the row is no longer its own.
func (s *ShellyService) runDeviceCheck(check *database.DeviceSearch, devices []database.Device,
	logins []deviceLogin, only []uint) {
	ctx, record, end := s.keepRun(check)
	defer end()

	// The address is unique among the records and each record is read by one worker, so no address
	// gets two requests of the check at once, unless addresses are moved while it runs.
	queue := make(chan database.Device, len(devices))
	for _, device := range devices {
		queue <- device
	}
	close(queue)

	var workers sync.WaitGroup
	var mu sync.Mutex // guards read
	var read []uint
	for range checkWorkers {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for device := range queue {
				if ctx.Err() != nil {
					return
				}
				if s.checkDevice(check, device, logins, record) {
					mu.Lock()
					read = append(read, device.ID)
					mu.Unlock()
				}
			}
		}()
	}
	workers.Wait()
	// Not where another run has taken over. The sign of life goes on meanwhile.
	if ctx.Err() == nil {
		s.ConfigSvc.RenewDriftLines(read)
	}

	// Before the run ends, so that a page that sees it ended finds the column filled.
	record(func(now time.Time) {
		if ctx.Err() != nil {
			return
		}
		if _, err := database.SaveLastCheck(s.DB.GetDB(), check, now, only...); err != nil {
			s.logger.WithFields(map[string]any{"error": err.Error(), "component": "service"}).
				Warn("Failed to keep the result of the device check")
			check.Failed = true
		}
	})
}

// checkDevice reads one device and records the result. A device that answered counts as seen. One
// that was removed meanwhile leaves the count. It says whether the settings were read.
func (s *ShellyService) checkDevice(check *database.DeviceSearch, device database.Device, logins []deviceLogin,
	record func(func(time.Time))) bool {
	started := time.Now()
	_, reason, err := s.readDeviceSettings(device.ID, logins)
	if err != nil {
		if _, getErr := s.DB.GetDevice(device.ID); errors.Is(getErr, gorm.ErrRecordNotFound) {
			record(func(time.Time) { check.Found-- })
			return false
		}
		if reason == "" {
			reason = database.ProblemReadFailed
		}
		reason = s.searchProblem(device.ID, reason, slog.LevelInfo)
	}
	s.countAnswer(&device, reason)
	record(func(time.Time) {
		check.ReadDone++
		if reason != "" {
			check.Problems = append(check.Problems, database.SearchProblem{
				DeviceID: device.ID, Name: device.Name, IP: device.IP, Reason: reason, At: started.UnixMilli(),
			})
		}
	})
	return reason == ""
}

// countAnswer records a device as seen where the reason of a read of its settings shows that it
// answered: none, or that it asked for a login or refused one.
func (s *ShellyService) countAnswer(device *database.Device, reason string) {
	switch reason {
	case "", database.ProblemLoginNeeded, database.ProblemLoginRefused, database.ProblemStoredLoginRefused:
		if err := s.recordDeviceOnline(device); err != nil {
			s.logger.WithFields(map[string]any{"device_id": device.ID, "error": err.Error(), "component": "service"}).
				Warn("Could not record that the device answered")
		}
	}
}

// CheckFailures gives the devices of a list that the last finished check of each could not read and
// that nothing has read since. It contacts no device.
func (s *ShellyService) CheckFailures(devices []database.Device) (map[uint]database.SearchProblem, error) {
	check, err := database.LastCheck(s.DB.GetDB())
	if err != nil {
		return nil, err
	}
	created := make(map[uint]time.Time, len(devices))
	for _, device := range devices {
		created[device.ID] = device.CreatedAt
	}
	failures := map[uint]database.SearchProblem{}
	var ids []uint
	for _, problem := range check.Problems {
		// A record made after the check can have taken the id of a removed one.
		if made, listed := created[problem.DeviceID]; listed && !problem.Ended && made.UnixMilli() <= problem.At {
			failures[problem.DeviceID] = problem
			ids = append(ids, problem.DeviceID)
		}
	}
	if len(ids) == 0 {
		return failures, nil
	}
	read, err := s.ConfigSvc.ReadingTimes(ids)
	if err != nil {
		return nil, err
	}
	for id, at := range read {
		if at.UnixMilli() > failures[id].At {
			delete(failures, id)
		}
	}
	return failures, nil
}
