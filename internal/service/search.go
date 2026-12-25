package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

const (
	// scanWorkers is how many addresses the scan asks at once (discovery.CombinedDiscoveryWith).
	scanWorkers = 50
	// maxScanTime ends a scan of networks too large to finish.
	maxScanTime = 10 * time.Minute
	// searchSignOfLife is well under database.SearchStaleAfter.
	searchSignOfLife = 5 * time.Second
)

// scanTime is how long a scan of networks may take: one timeout for each group of addresses that
// is asked together, one for mDNS, and a margin.
func (s *ShellyService) scanTime(networks []string, timeout time.Duration) time.Duration {
	total := 10 * time.Second
	if s.Config.Discovery.EnableMDNS {
		total += timeout
	}
	for _, network := range networks {
		addresses := 1
		if prefix, err := netip.ParsePrefix(network); err == nil {
			addresses = 1 << (prefix.Addr().BitLen() - prefix.Bits())
		}
		groups := (addresses + scanWorkers - 1) / scanWorkers
		total = min(total+time.Duration(groups)*timeout, s.scanCeiling)
	}
	return min(total, s.scanCeiling)
}

// LastDeviceSearch returns the last search for devices, of any server on the database.
func (s *ShellyService) LastDeviceSearch() (*database.DeviceSearch, error) {
	return database.LastDeviceSearch(s.DB.GetDB())
}

// deviceLogin is a login to try on a device that asks for one.
type deviceLogin struct {
	user, pass string
}

// StartDeviceSearch claims the search for devices and returns the work of it, for the caller to run
// once, which returns the search as it ended. It returns nil work when a search already runs, on
// this server or another. username and
// password are tried on every found device that asks for a login and has none stored; an empty
// username means admin, and without a password only the configured login is tried. The login is
// stored for a device that accepts it, and nowhere else.
func (s *ShellyService) StartDeviceSearch(network, username, password string) (func() *database.DeviceSearch, error) {
	networks, err := s.DiscoveryNetworks(network)
	if err != nil {
		return nil, err
	}
	search := &database.DeviceSearch{RunID: rand.Text(), Phase: database.SearchScanning, Networks: networks}
	claimed, err := database.ClaimDeviceSearch(s.DB.GetDB(), search, time.Now())
	if err != nil || !claimed {
		return nil, err
	}

	var logins []deviceLogin
	if password != "" {
		if username == "" {
			username = "admin"
		}
		logins = append(logins, deviceLogin{username, password})
	}
	if c := s.Config.Provisioning; c.AuthEnabled && c.AuthUser != "" && c.AuthPassword != "" {
		if configured := (deviceLogin{c.AuthUser, c.AuthPassword}); len(logins) == 0 || logins[0] != configured {
			logins = append(logins, configured)
		}
	}

	return func() *database.DeviceSearch {
		s.runDeviceSearch(search, network, logins)
		return search
	}, nil
}

// runDeviceSearch scans, stores what it finds, reads the settings of each found device and records
// how far it is. It stops when the row is no longer its own.
func (s *ShellyService) runDeviceSearch(search *database.DeviceSearch, network string, logins []deviceLogin) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex // guards search
	record := func(change func()) {
		mu.Lock()
		defer mu.Unlock()
		change()
		own, err := database.SaveDeviceSearch(s.DB.GetDB(), search, time.Now())
		switch {
		case err != nil:
			s.logger.WithFields(map[string]any{"error": err.Error(), "component": "service"}).
				Warn("Failed to record the state of the device search")
		case !own && search.EndedAt == 0:
			cancel()
		}
	}

	var signs sync.WaitGroup
	done := make(chan struct{})
	signs.Add(1)
	go func() {
		defer signs.Done()
		ticker := time.NewTicker(searchSignOfLife)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				record(func() {})
			}
		}
	}()
	defer func() {
		close(done)
		signs.Wait()
		record(func() { search.EndedAt = time.Now().UnixMilli() })
	}()

	devices, timedOut, err := s.scanAndStore(ctx, network)
	if err != nil {
		s.logger.WithFields(map[string]any{"error": err.Error(), "component": "service"}).
			Error("Discovery failed")
		record(func() { search.Failed = true })
		return
	}
	record(func() {
		search.Phase, search.Found, search.TimedOut = database.SearchReading, len(devices), timedOut
		for _, device := range devices {
			if device.Added {
				search.NewDevices++
			}
		}
	})

	for _, device := range devices {
		if ctx.Err() != nil {
			return
		}
		reason := s.readFoundDevice(device.ID, logins)
		record(func() {
			search.ReadDone++
			if reason != "" {
				search.Problems = append(search.Problems, database.SearchProblem{
					DeviceID: device.ID, Name: device.Name, IP: device.IP, Reason: reason,
				})
			}
		})
	}
}

// readFoundDevice imports the settings of a found device, after it tried the logins on one that
// asks for a login and has none stored. It returns why the settings could not be read, or "". It
// never takes getClientWithAuthRetry, which removes a stored login that the device refuses.
func (s *ShellyService) readFoundDevice(id uint, logins []deviceLogin) string {
	device, err := s.DB.GetDevice(id)
	if err != nil {
		return s.searchProblem(id, database.ProblemReadFailed, err)
	}
	settings, err := parseClientSettings(device.Settings)
	if err != nil {
		return s.searchProblem(id, database.ProblemReadFailed, err)
	}
	stored := settings.AuthUser != "" && settings.AuthPass != ""

	refused, notKept := false, false
	if settings.AuthEnabled && !stored {
		refused, notKept = s.tryLogins(device, settings.Gen, logins)
	}

	client, err := s.getClientWithRetry(device, false)
	if err == nil {
		_, err = s.ConfigSvc.ImportFromDevice(id, client)
	}
	switch {
	case err == nil:
		return ""
	case shelly.IsAuthError(err) && stored:
		return s.searchProblem(id, database.ProblemStoredLoginRefused, err)
	case shelly.IsAuthError(err) && notKept:
		return s.searchProblem(id, database.ProblemReadFailed, err)
	case shelly.IsAuthError(err) && refused:
		return s.searchProblem(id, database.ProblemLoginRefused, err)
	case shelly.IsAuthError(err):
		return s.searchProblem(id, database.ProblemLoginNeeded, err)
	case shelly.IsUnanswered(err):
		return s.searchProblem(id, database.ProblemNoAnswer, err)
	}
	return s.searchProblem(id, database.ProblemReadFailed, err)
}

func (s *ShellyService) searchProblem(id uint, reason string, err error) string {
	s.logger.WithFields(map[string]any{
		"device_id": id, "reason": reason, "error": err.Error(), "component": "service",
	}).Warn("Device search could not read the settings of a device")
	return reason
}

// tryLogins tries each login on the device and saves the first one it takes. refused says that the
// device refused every login tried; notKept that it took one which was not saved, because the
// device at the address is not shown to be the stored one.
func (s *ShellyService) tryLogins(device *database.Device, gen int, logins []deviceLogin) (refused, notKept bool) {
	for _, login := range logins {
		client, err := newDeviceClient(gen, device.IP, login.user, login.pass)
		if err != nil {
			return false, false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, err = client.GetStatus(ctx)
		cancel()
		switch {
		case shelly.IsAuthError(err):
			refused = true
		case err != nil:
			return false, false
		default:
			identityErr := s.checkStoredIdentity(device)
			s.clientMu.Lock()
			saved := s.keepWorkingLoginLocked(device, login.user, login.pass, true, identityErr)
			s.clientMu.Unlock()
			return false, !saved
		}
	}
	return refused, false
}

// keepWorkingLoginLocked saves a login that the device took, but only for the stored device:
// another device accepting it proves nothing about this record. It reports whether the record
// holds the login now. The caller holds clientMu.
func (s *ShellyService) keepWorkingLoginLocked(device *database.Device, user, pass string, identityRead bool, identityErr error) bool {
	fields := map[string]any{"device_id": device.ID, "device_ip": device.IP, "component": "service"}
	if !identityRead || identityErr != nil {
		fields["identity_read"], fields["error"] = identityRead, errorText(identityErr)
		s.logger.WithFields(fields).
			Warn("Not saving the login: the device at this address is not shown to be the stored device")
		return false
	}
	if err := s.saveWorkingLoginLocked(device, user, pass); err != nil {
		fields["error"] = err.Error()
		s.logger.WithFields(fields).Warn("Failed to save device credentials")
		return false
	}
	// A login saved by somebody else meanwhile stays, and then this one was not written.
	now, err := parseClientSettings(device.Settings)
	if err != nil || now.AuthUser != user || now.AuthPass != pass {
		return false
	}
	s.logger.WithFields(fields).Info("Saved working credentials to device")
	return true
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// scanAndStore scans the networks of network and stores every device found. timedOut says that the
// scan ran out of time, so some addresses were not asked.
func (s *ShellyService) scanAndStore(ctx context.Context, network string) (devices []DiscoveredDevice, timedOut bool, err error) {
	s.logger.WithFields(map[string]any{"network": network, "component": "service"}).
		Info("Starting device discovery")

	networks, err := s.DiscoveryNetworks(network)
	if err != nil {
		return nil, false, err
	}

	// Use timeout from config or default
	timeout := time.Duration(s.Config.Discovery.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	s.logger.WithFields(map[string]any{
		"networks": networks, "timeout": s.Config.Discovery.Timeout, "component": "service",
	}).Debug("Discovery configuration")

	ctx, cancel := context.WithTimeout(ctx, s.scanTime(networks, timeout))
	defer cancel()
	found, err := s.scan(ctx, networks, timeout)
	if err != nil {
		return nil, false, fmt.Errorf("discovery failed: %w", err)
	}
	if timedOut = errors.Is(ctx.Err(), context.DeadlineExceeded); timedOut {
		s.logger.WithFields(map[string]any{"networks": networks, "component": "service"}).
			Warn("The search ran out of time: some addresses were not searched")
	}

	// Upsert discovered devices to preserve existing data
	for _, sd := range found {
		if device := s.storeDiscovered(sd, sd.ID); device != nil {
			devices = append(devices, *device)
		}
	}

	s.logger.WithFields(map[string]any{"devices_found": len(devices), "component": "service"}).
		Info("Discovery complete")
	return devices, timedOut, nil
}
