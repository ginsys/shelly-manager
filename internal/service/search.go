package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/discovery"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

const (
	// scanWorkers is how many addresses the scan asks at once (discovery.CombinedDiscoveryWith).
	scanWorkers = 50
	// minScanTime is what a search had before its limit grew with the networks, and maxScanTime ends
	// a scan of networks too large to finish.
	minScanTime = 30 * time.Second
	maxScanTime = 10 * time.Minute
	// searchSignOfLife is well under database.SearchStaleAfter.
	searchSignOfLife = 5 * time.Second
)

// scanTime is how long a scan of networks may take: one timeout for each group of addresses that
// is asked together, one for mDNS, and a margin. It is never less than minScanTime: the devices that
// mDNS finds are asked one after the other after its query, and the sum does not count them.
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
	return min(max(total, minScanTime), s.scanCeiling)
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
// this server or another. username and password are tried first on every found device that asks for
// a login and has none stored (loginsToTry); an empty username means admin. The login is stored for a
// device that accepts it, and nowhere else.
func (s *ShellyService) StartDeviceSearch(network, username, password string) (func() *database.DeviceSearch, error) {
	return s.startSearch(network, username, password, slog.LevelInfo)
}

// SearchEvery is how often the server searches for devices by itself.
const SearchEvery = 15 * time.Minute

// StartDueSearch claims a search that the server starts by itself, where one is due, and returns the
// work of it as StartDeviceSearch does. It returns nil work where discovery.automatic is false, the
// switch is off or the turn is not come, and where a search or a check runs: that turn is used up.
// Such a search logs what it does at debug level only, so that one that finds nothing new leaves no
// line behind.
func (s *ShellyService) StartDueSearch() (func() *database.DeviceSearch, error) {
	if !s.Config.Discovery.Automatic {
		return nil, nil
	}
	now, err := database.DatabaseTime(s.DB.GetDB())
	if err != nil {
		return nil, err
	}
	if due, err := database.ClaimDueSearch(s.DB.GetDB(), now, SearchEvery); err != nil || !due {
		return nil, err
	}
	return s.startSearch("auto", "", "", slog.LevelDebug)
}

// startSearch is StartDeviceSearch, with the level of what the search says about its usual course.
func (s *ShellyService) startSearch(network, username, password string, level slog.Level) (
	func() *database.DeviceSearch, error) {
	// The search keeps the networks and the time it starts with, whatever is changed while it runs.
	networks, err := s.DiscoveryNetworks(network)
	if err != nil {
		return nil, err
	}
	timeout, err := s.searchWait()
	if err != nil {
		return nil, err
	}
	// Before the claim, so that a search that does not start leaves no running one.
	logins, err := s.loginsToTry(username, password)
	if err != nil {
		return nil, err
	}
	search := &database.DeviceSearch{RunID: rand.Text(), Phase: database.SearchScanning, Networks: networks}
	claimed, err := s.claimRun(search)
	if err != nil || !claimed {
		return nil, err
	}

	return func() *database.DeviceSearch {
		s.runDeviceSearch(search, network, timeout, logins, level)
		return search
	}, nil
}

// ErrBaseLogin says that the base template could not be read, so that nothing knows which login to
// try. The cause is in the server log.
//
//nolint:staticcheck // ST1005: a person reads this sentence as it is.
var ErrBaseLogin = errors.New("The base template could not be read, so no device was asked. See the server log.")

// BaseLoginTemplate is the name of the base template whose login a search tries, or "" where none
// holds one. The error says that the template cannot be read, so that no search starts.
func (s *ShellyService) BaseLoginTemplate() (string, error) {
	name, _, _, err := s.ConfigSvc.ConfigurationSvc.BaseLogin()
	return name, err
}

// loginsToTry is the logins for a device that asks for one and has none stored: the one typed, when
// there is a password, then the one of the base template. The configured one takes the place of the
// latter only where no base template holds a login. An empty username means admin.
func (s *ShellyService) loginsToTry(username, password string) ([]deviceLogin, error) {
	_, user, pass, err := s.ConfigSvc.ConfigurationSvc.BaseLogin()
	if err != nil {
		s.logger.WithFields(map[string]any{"error": err.Error(), "component": "service"}).
			Error("Could not read the login of the base template")
		if errors.Is(err, seal.ErrGone) {
			return nil, err // the person reads which password to type again
		}
		return nil, ErrBaseLogin
	}
	next := deviceLogin{user, pass}
	if c := s.Config.Provisioning; user == "" && c.AuthEnabled && c.AuthUser != "" && c.AuthPassword != "" {
		next = deviceLogin{c.AuthUser, c.AuthPassword}
	}
	var logins []deviceLogin
	if password != "" {
		if username == "" {
			username = "admin"
		}
		logins = append(logins, deviceLogin{username, password})
	}
	if next.user != "" && (len(logins) == 0 || logins[0] != next) {
		logins = append(logins, next)
	}
	return logins, nil
}

// claimRun claims the one row for a search or a check. It reports false when one already runs.
func (s *ShellyService) claimRun(run *database.DeviceSearch) (bool, error) {
	now, err := database.DatabaseTime(s.DB.GetDB())
	if err != nil {
		return false, err
	}
	return database.ClaimDeviceSearch(s.DB.GetDB(), run, now)
}

// keepRun keeps a claimed search or check in the database while it runs, with a sign of life.
// record applies a change to it and writes it; ctx ends when the row is no longer its own; end
// writes its end and is called once.
func (s *ShellyService) keepRun(search *database.DeviceSearch) (ctx context.Context,
	record func(func(now time.Time)), end func()) {
	ctx, cancel := context.WithCancel(context.Background())

	var mu sync.Mutex // guards search
	record = func(change func(now time.Time)) {
		mu.Lock()
		defer mu.Unlock()
		now, err := database.DatabaseTime(s.DB.GetDB())
		change(now)
		own := false
		if err == nil {
			own, err = database.SaveDeviceSearch(s.DB.GetDB(), search, now)
		}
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
				record(func(time.Time) {})
			}
		}
	}()
	return ctx, record, func() {
		close(done)
		signs.Wait()
		record(func(now time.Time) { search.EndedAt = now.UnixMilli() })
		cancel()
	}
}

// runDeviceSearch scans, stores what it finds, reads the settings of each found device and records
// how far it is. It stops when the row is no longer its own.
func (s *ShellyService) runDeviceSearch(search *database.DeviceSearch, network string, timeout time.Duration,
	logins []deviceLogin, level slog.Level) {
	ctx, record, end := s.keepRun(search)
	defer end()

	devices, notSaved, timedOut, err := s.scanAndStore(ctx, network, search.Networks, timeout, level)
	if err != nil {
		s.logger.WithFields(map[string]any{"error": err.Error(), "component": "service"}).
			Error("Discovery failed")
		record(func(time.Time) { search.Failed = true })
		return
	}
	record(func(time.Time) {
		search.Phase, search.TimedOut = database.SearchReading, timedOut
		search.Found = len(devices) + len(notSaved)
		// A device that could not be stored is done with: there are no settings to read.
		search.ReadDone = len(notSaved)
		for _, sd := range notSaved {
			search.Problems = append(search.Problems,
				database.SearchProblem{Name: sd.ID, IP: sd.IP, Reason: database.ProblemNotSaved})
		}
		for _, device := range devices {
			if device.Added {
				search.NewDevices++
			}
		}
	})
	// A run that lost its row says nothing of what changed: the run that has it does.
	if ctx.Err() == nil {
		s.keepChange(devices)
	}

	for _, device := range devices {
		if ctx.Err() != nil {
			return
		}
		reason := s.readFoundDevice(device.ID, logins, level)
		record(func(time.Time) {
			search.ReadDone++
			if reason != "" {
				search.Problems = append(search.Problems, database.SearchProblem{
					DeviceID: device.ID, Name: device.Name, IP: device.IP, Reason: reason,
				})
			}
		})
	}

	// Before the run ends, so that a page that sees it ended finds the time filled.
	record(func(now time.Time) {
		if ctx.Err() != nil {
			return
		}
		if err := database.SaveSearchFinished(s.DB.GetDB(), now); err != nil {
			s.logger.WithFields(map[string]any{"error": err.Error(), "component": "service"}).
				Warn("Failed to keep the end of the device search")
		}
	})
}

// keepChange keeps and logs what a search added or found at a new address, where it did.
func (s *ShellyService) keepChange(devices []DiscoveredDevice) {
	var added []string
	var moved []database.MovedDevice
	// The records that lost their address in this search and have not been found since.
	lost := map[uint]database.ReleasedDevice{}
	for _, device := range devices {
		for _, released := range device.Released {
			lost[released.ID] = released
		}
		// Found after it lost its address, as where two devices swapped theirs.
		if old, ok := lost[device.ID]; ok {
			device.Moved, device.MovedFrom = old.IP != device.IP, old.IP
			delete(lost, device.ID)
		}
		switch {
		case device.Added:
			added = append(added, device.Name)
		case device.Moved:
			moved = append(moved, database.MovedDevice{Name: device.Name, From: device.MovedFrom, To: device.IP})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(lost)) {
		moved = append(moved, database.MovedDevice{Name: lost[id].Name, From: lost[id].IP})
	}
	if len(added)+len(moved) == 0 {
		return
	}
	s.logger.WithFields(map[string]any{"new": len(added), "moved": len(moved), "component": "service"}).
		Info("The search found new devices or changed addresses")
	now, err := database.DatabaseTime(s.DB.GetDB())
	if err == nil {
		err = database.SaveSearchChange(s.DB.GetDB(), now, added, moved)
	}
	if err != nil {
		s.logger.WithFields(map[string]any{"error": err.Error(), "component": "service"}).
			Warn("Failed to keep what the device search changed")
	}
}

// SettingsReadError says why the settings of a device could not be read into the manager. Reason is
// one of the reasons of a search. Its text is the words for that reason and never the error's text,
// which a device writes in part; a device that is not the stored one gets the text of that check,
// which names the fix.
type SettingsReadError struct {
	Reason string
	Err    error
}

var readReasons = map[string]string{
	database.ProblemLoginNeeded:        "a login is needed",
	database.ProblemLoginRefused:       "the login was refused",
	database.ProblemStoredLoginRefused: "the saved login was refused; change it on the device's page",
	database.ProblemNoAnswer:           "no answer",
	database.ProblemReadFailed:         "could not be read",
	database.ProblemNoAddress:          "the address is not known",
}

// Error returns the words for the reason.
func (e *SettingsReadError) Error() string {
	if errors.Is(e.Err, configuration.ErrDeviceIdentity) {
		return e.Err.Error()
	}
	return readReasons[e.Reason]
}

// Unwrap returns the failure behind the reason.
func (e *SettingsReadError) Unwrap() error { return e.Err }

// readFoundDevice reads the settings of a found device and returns why they could not be read, or "".
func (s *ShellyService) readFoundDevice(id uint, logins []deviceLogin, level slog.Level) string {
	switch _, reason, err := s.readDeviceSettings(id, logins); {
	case err == nil:
		return ""
	case reason == "":
		return s.searchProblem(id, database.ProblemReadFailed, level)
	default:
		return s.searchProblem(id, reason, level)
	}
}

// readDeviceSettings is the one read of a device's settings into the manager: of a search, of the
// page of one device and of Bulk Import. It tries the logins on a device that asks for a login and
// has none stored. It returns the stored configuration, or the reason it could not be read with the
// failure behind it; a failure without a reason is the manager's own, met before the device was
// asked. It never takes getClientWithAuthRetry, which removes a stored login that the device refuses.
func (s *ShellyService) readDeviceSettings(id uint, logins []deviceLogin) (*configuration.DeviceConfig, string, error) {
	device, err := s.DB.GetDevice(id)
	if err != nil {
		return nil, "", fmt.Errorf("device not found: %w", err)
	}
	if device.IP == "" {
		return nil, database.ProblemNoAddress, configuration.ErrNoAddress
	}
	settings, err := parseClientSettings(device.Settings)
	if err != nil {
		return nil, "", err
	}
	// A lost half counts as stored: no other login is tried in its place.
	stored := settings.AuthUser != "" && settings.AuthPass != "" || seal.Gone(settings.AuthUser) || seal.Gone(settings.AuthPass)

	refused, notKept := false, false
	if settings.AuthEnabled && !stored {
		refused, notKept = s.tryLogins(device, settings.Gen, logins)
	}

	config, sent, err := s.importWithStoredLogin(id)
	reason := database.ProblemReadFailed
	switch {
	case err == nil:
		s.storeReadFirmware(id, config)
		return config, "", nil
	case errors.Is(err, configuration.ErrNoAddress): // lost since the record was read above
		reason = database.ProblemNoAddress
	case errors.Is(err, seal.ErrGone): // the login on the device's page is the repair
		reason = database.ProblemStoredLoginRefused
	case shelly.IsAuthError(err) && sent: // the record's login, one that this read saved too
		reason = database.ProblemStoredLoginRefused
	case shelly.IsAuthError(err) && notKept:
		// The device took a login that could not be saved.
	case shelly.IsAuthError(err) && refused:
		reason = database.ProblemLoginRefused
	case shelly.IsAuthError(err):
		reason = database.ProblemLoginNeeded
	case shelly.IsNoAnswer(err):
		reason = database.ProblemNoAnswer
	}
	return nil, reason, err
}

// storeReadFirmware stores the firmware version that a reading holds, in the form a search stores,
// so that an update made by hand shows without a search. A reading that names no version changes
// nothing. A failure leaves the reading as it is.
func (s *ShellyService) storeReadFirmware(id uint, config *configuration.DeviceConfig) {
	// The key is read by its exact name: the device names the keys beside it.
	var reading map[string]json.RawMessage
	var metadata struct {
		Firmware string `json:"firmware"`
	}
	err := json.Unmarshal(config.Config, &reading)
	if err == nil {
		err = json.Unmarshal(reading["_metadata"], &metadata)
	}
	if err == nil && metadata.Firmware == "" {
		return
	}
	if err == nil {
		err = s.DB.UpdateDeviceFirmware(id, metadata.Firmware)
	}
	if err != nil {
		s.logger.WithFields(map[string]any{"device_id": id, "error": err.Error(), "component": "service"}).
			Warn("Could not store the firmware version of the device")
	}
}

// importWithStoredLogin imports the settings with the login that the record holds now, or with none,
// from the stored device only: another device at the address gets no login, and its settings do not
// replace the stored ones. It does not take getClientWithRetry, which adds the configured login
// without the checks of tryLogins. sent says that the read carried a login.
func (s *ShellyService) importWithStoredLogin(id uint) (config *configuration.DeviceConfig, sent bool, err error) {
	device, err := s.DB.GetDevice(id)
	if err != nil {
		return nil, false, err
	}
	settings, err := parseClientSettings(device.Settings)
	if err != nil {
		return nil, false, err
	}
	if err = s.checkStoredIdentity(device); err != nil {
		return nil, false, err
	}
	var login deviceLogin
	if settings.AuthEnabled {
		login = deviceLogin{settings.AuthUser, settings.AuthPass}
	}
	client, err := newDeviceClient(settings.Gen, device.IP, login.user, login.pass)
	if err != nil {
		return nil, false, err
	}
	defer closeIdle(client)
	config, err = s.ConfigSvc.ImportFromDevice(id, client)
	return config, login.user != "" && login.pass != "", err
}

// searchProblem logs the reason and not the error: a device writes part of the error's text, and it
// has just been sent a login. A read that a person asked for warns of it.
func (s *ShellyService) searchProblem(id uint, reason string, level slog.Level) string {
	if level == slog.LevelInfo {
		level = slog.LevelWarn
	}
	s.logger.WithFields(map[string]any{"device_id": id, "reason": reason, "component": "service"}).
		Log(context.Background(), level, "Could not read the settings of a device")
	return reason
}

// tryLogins tries each login on the device and saves the first one it takes. A login is sent only
// when the device at the address is the stored one and refuses a request without it, so that no
// other device receives it and a login that nothing checked is not saved. refused says that the
// device refused every login tried; notKept that no login is stored for a reason that is not a
// refusal.
func (s *ShellyService) tryLogins(device *database.Device, gen int, logins []deviceLogin) (refused, notKept bool) {
	if len(logins) == 0 {
		return false, false
	}
	if err := s.checkStoredIdentity(device); err != nil {
		s.logger.WithFields(map[string]any{"device_id": device.ID, "device_ip": device.IP, "component": "service"}).
			Warn("Not trying a login: the device at this address is not shown to be the stored device")
		return false, true
	}
	if err := probeStatus(gen, device.IP, deviceLogin{}); !shelly.IsAuthError(err) {
		// No answer is not a refusal: nothing says that a login is needed.
		return false, err != nil
	}
	for _, login := range logins {
		switch err := probeStatus(gen, device.IP, login); {
		case shelly.IsAuthError(err):
			refused = true
		case err != nil:
			return false, true
		default:
			// A device that asks for no login takes any, and neither generation says whether it
			// checked this one. So it is asked once more without one.
			if err := probeStatus(gen, device.IP, deviceLogin{}); !shelly.IsAuthError(err) {
				return false, true
			}
			s.clientMu.Lock()
			saved := s.keepWorkingLoginLocked(device, login.user, login.pass)
			s.clientMu.Unlock()
			return false, !saved
		}
	}
	return refused, false
}

// probeStatus reads the status of a device with one login, or with none, on a client of its own.
func probeStatus(gen int, ip string, login deviceLogin) error {
	client, err := newDeviceClient(gen, ip, login.user, login.pass)
	if err != nil {
		return err
	}
	defer closeIdle(client)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = client.GetStatus(ctx)
	return err
}

// closeIdle ends the connections of a client that is used once.
func closeIdle(client shelly.Client) {
	if idle, ok := client.(interface{ CloseIdleConnections() }); ok {
		idle.CloseIdleConnections()
	}
}

// keepWorkingLoginLocked saves a login that the device took. The caller has shown the device at the
// address to be the stored one: another device accepting it proves nothing about this record. It
// reports whether the record holds the login now. The caller holds clientMu.
func (s *ShellyService) keepWorkingLoginLocked(device *database.Device, user, pass string) bool {
	fields := map[string]any{"device_id": device.ID, "device_ip": device.IP, "component": "service"}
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

// scanAndStore scans networks, which is what network stands for, and stores every device found.
// notSaved holds those found that could not be stored; timedOut says that the scan ran out of time,
// so some addresses were not asked.
func (s *ShellyService) scanAndStore(ctx context.Context, network string, networks []string, timeout time.Duration,
	level slog.Level) (devices []DiscoveredDevice, notSaved []discovery.ShellyDevice, timedOut bool, err error) {
	s.logger.WithFields(map[string]any{"network": network, "component": "service"}).
		Log(ctx, level, "Starting device discovery")

	s.logger.WithFields(map[string]any{
		"networks": networks, "timeout": int(timeout / time.Second), "component": "service",
	}).Debug("Discovery configuration")

	ctx, cancel := context.WithTimeout(ctx, s.scanTime(networks, timeout))
	defer cancel()
	found, err := s.scan(ctx, networks, timeout)
	if err != nil {
		return nil, nil, false, fmt.Errorf("discovery failed: %w", err)
	}
	if timedOut = errors.Is(ctx.Err(), context.DeadlineExceeded); timedOut {
		s.logger.WithFields(map[string]any{"networks": networks, "component": "service"}).
			Warn("The search ran out of time: some addresses were not searched")
	}

	// Upsert discovered devices to preserve existing data
	for _, sd := range found {
		if device := s.storeDiscovered(sd, ""); device != nil {
			devices = append(devices, *device)
		} else {
			notSaved = append(notSaved, sd)
		}
	}

	s.logger.WithFields(map[string]any{"devices_found": len(devices), "component": "service"}).
		Log(ctx, level, "Discovery complete")
	return devices, notSaved, timedOut, nil
}
