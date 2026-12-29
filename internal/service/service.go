package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/discovery"
	"github.com/ginsys/shelly-manager/internal/logging"
	"github.com/ginsys/shelly-manager/internal/shelly"
	"github.com/ginsys/shelly-manager/internal/shelly/gen1"
	"github.com/ginsys/shelly-manager/internal/shelly/gen2"
)

// ErrDeviceOffline is returned when a device is known to be offline and communication is skipped.
var ErrDeviceOffline = errors.New("device is offline")

// DeviceUnansweredError says a device did not answer in time (ginsys/shelly-manager#755): the call's
// deadline passed or the network gave up waiting. It names the device and its address so the person
// reading it knows which one. A device that answered with a refusal, a bad login or an error status
// is none of this. Where a command was asked for, Outcome says whether it left, so a person knows
// whether to send it again.
type DeviceUnansweredError struct {
	DeviceID uint
	Name     string
	IP       string
	Outcome  string // empty for a read
	Err      error
}

// The outcomes of an unanswered control call.
const (
	commandNotCarriedOut = "the command was not carried out"
	commandMayHaveRun    = "the command may have been carried out; check the device's status before you send it again"
)

func (e *DeviceUnansweredError) Error() string {
	text := fmt.Sprintf("device %q (%s) did not answer", e.Name, e.IP)
	if e.Name == "" {
		text = fmt.Sprintf("device %s did not answer", e.IP)
	}
	if e.Outcome != "" {
		text += "; " + e.Outcome
	}
	return text
}

func (e *DeviceUnansweredError) Unwrap() error { return e.Err }

// unansweredOr returns err as a DeviceUnansweredError for the device when the device did not answer,
// and err itself otherwise.
func unansweredOr(device *database.Device, err error) error {
	return unansweredCommand(device, "", err)
}

// unansweredCommand is unansweredOr for a control call: outcome says what became of the command.
func unansweredCommand(device *database.Device, outcome string, err error) error {
	if !shelly.IsUnanswered(err) {
		return err
	}
	return &DeviceUnansweredError{DeviceID: device.ID, Name: device.Name, IP: device.IP, Outcome: outcome, Err: err}
}

// ErrInvalidChannel is returned when an action's channel parameter is not a whole number of 0 or more.
var ErrInvalidChannel = errors.New("invalid channel: must be a whole number of 0 or more")

// actionChannel reads the channel parameter of an on, off or toggle action: 0 where it is absent or
// null, a Go int as it is, a JSON number through shelly.WholeNumber. Any other value, or one below 0,
// is ErrInvalidChannel, because the channel picks the relay that switches.
func actionChannel(params map[string]interface{}) (int, error) {
	var channel int
	switch v := params["channel"].(type) {
	case nil:
		return 0, nil
	case int:
		channel = v
	default:
		whole, ok := shelly.WholeNumber(v)
		if !ok {
			return 0, ErrInvalidChannel
		}
		channel = whole
	}
	if channel < 0 {
		return 0, ErrInvalidChannel
	}
	return channel, nil
}

// ShellyService handles the core business logic
type ShellyService struct {
	DB        database.DatabaseInterface
	Config    *config.Config
	ConfigSvc *configuration.Service
	logger    *logging.Logger
	ctx       context.Context
	cancel    context.CancelFunc

	// Client cache for device connections
	clientMu sync.RWMutex
	clients  map[string]cachedClient

	// clientOwner and clientAddr record which device each cached client was built for, so an
	// entry left at a device's old address is found and dropped when the device moves, and is
	// never handed to another device that takes the address. A client cached without an owner
	// (a device with ID 0) is matched by address alone. Both maps are guarded by clientMu.
	clientOwner map[string]uint
	clientAddr  map[uint]string

	// firmwareStarts holds the devices whose update is being asked for right now.
	firmwareStarts sync.Map

	// discover runs the network discovery. Nil means discovery.CombinedDiscoveryWith, with mDNS
	// as discovery.enable_mdns says.
	discover DiscoverFunc
	// scanCeiling is the longest a scan may take. A test shortens it.
	scanCeiling time.Duration

	// probe reads one address for DiscoverHost. Nil means discovery.Scanner.ScanHost.
	probe ProbeFunc

	// beforeClientBuild is a test hook. getClientWithRetry calls it after a cache miss and before
	// it takes the cache lock to build a client. It is nil in production.
	beforeClientBuild func()

	// beforeClientPublish is a test hook. getClientWithRetry calls it while it holds the cache
	// lock, after it reloaded the device and built the client, and before it caches the client.
	// It is nil in production.
	beforeClientPublish func()

	// driftDeadline replaces singleDriftDeadline where a test sets it. It is zero in production.
	driftDeadline time.Duration
}

// DiscoverFunc runs one combined HTTP and mDNS discovery.
type DiscoverFunc func(ctx context.Context, networks []string, timeout time.Duration) ([]discovery.ShellyDevice, error)

// SetDiscoverFunc replaces the discovery that DiscoverDevices runs. A test uses it so that
// it never scans a real network. Call it before the first DiscoverDevices.
func (s *ShellyService) SetDiscoverFunc(fn DiscoverFunc) { s.discover = fn }

// ProbeFunc reads one address and returns the Shelly device that answers there, or nil.
type ProbeFunc func(ctx context.Context, host string, timeout time.Duration) (*discovery.ShellyDevice, error)

// SetProbeFunc replaces the probe that DiscoverHost runs, so that a test never reaches a real
// address. Call it before the first DiscoverHost.
func (s *ShellyService) SetProbeFunc(fn ProbeFunc) { s.probe = fn }

// NewService creates a new Shelly service
func NewService(db database.DatabaseInterface, cfg *config.Config) *ShellyService {
	return NewServiceWithLogger(db, cfg, logging.GetDefault())
}

// NewServiceWithLogger creates a new Shelly service with custom logger
func NewServiceWithLogger(db database.DatabaseInterface, cfg *config.Config, logger *logging.Logger) *ShellyService {
	ctx, cancel := context.WithCancel(context.Background())

	// Create configuration service
	configSvc := configuration.NewService(db.GetDB(), logger)

	svc := &ShellyService{
		DB:        db,
		Config:    cfg,
		ConfigSvc: configSvc,
		logger:    logger,
		ctx:       ctx,
		cancel:    cancel,
		clients:   make(map[string]cachedClient),

		clientOwner: make(map[string]uint),
		clientAddr:  make(map[uint]string),

		scanCeiling: maxScanTime,
	}
	configSvc.ConfigurationSvc.SetLoginHooks(loginHooks{svc})
	return svc
}

// loginHooks lets a configuration apply change a device's login: the new credentials are stored
// through UpdateDeviceAuth, which also drops the cached client, and the client for the rest of the
// apply is built from the stored record.
type loginHooks struct{ s *ShellyService }

func (h loginHooks) Store(_ context.Context, deviceID uint, change configuration.LoginChange) error {
	if !change.Enabled {
		return h.s.UpdateDeviceAuth(deviceID, "", "")
	}
	return h.s.UpdateDeviceAuth(deviceID, change.Username, change.Password)
}

func (h loginHooks) Client(_ context.Context, deviceID uint) (configuration.ShellyClient, error) {
	device, err := h.s.DB.GetDevice(deviceID)
	if err != nil {
		return nil, fmt.Errorf("device not found: %w", err)
	}
	return h.s.getClient(device)
}

// DiscoveredDevice is a device that a discovery stored. Added is true when this pass created its
// row and false when the device was already known.
type DiscoveredDevice struct {
	database.Device
	Added bool
	// Moved is true when a known device has another address than before this pass. MovedFrom is the
	// one it had, or "" where that was not known.
	Moved     bool
	MovedFrom string
	// Released are the records that held this device's address and have none now.
	Released []database.ReleasedDevice
}

// DiscoverDevices performs device discovery using HTTP and mDNS
func (s *ShellyService) DiscoverDevices(network string) ([]database.Device, error) {
	found, err := s.DiscoverDevicesReport(network)
	if err != nil {
		return nil, err
	}
	devices := []database.Device{}
	for _, d := range found {
		devices = append(devices, d.Device)
	}
	return devices, nil
}

// CheckConfiguredNetworks reports the first entry of discovery.networks that cannot be scanned.
func CheckConfiguredNetworks(networks []string) error {
	for _, network := range networks {
		if err := checkIPv4(network); err != nil {
			return fmt.Errorf("%w: remove it from the setting discovery.networks", err)
		}
	}
	return nil
}

// checkIPv4 refuses an IPv6 address or network: the scan builds its URLs for IPv4 only.
func checkIPv4(network string) error {
	if strings.Contains(network, ":") {
		return fmt.Errorf("discovery scans IPv4 only, and %q is IPv6", network)
	}
	return nil
}

// DiscoveryNetworks gives the networks a discovery of network scans: that one, or with "" or "auto"
// the configured ones. It refuses IPv6, so that a caller can answer before it starts the discovery.
func (s *ShellyService) DiscoveryNetworks(network string) ([]string, error) {
	if network != "" && network != "auto" {
		return []string{network}, checkIPv4(network)
	}
	networks := s.Config.Discovery.Networks
	return networks, CheckConfiguredNetworks(networks)
}

// DiscoverDevicesReport performs the discovery of DiscoverDevices and also reports, for each
// device, whether this pass added it.
func (s *ShellyService) DiscoverDevicesReport(network string) ([]DiscoveredDevice, error) {
	devices, _, _, err := s.scanAndStore(context.Background(), network, slog.LevelInfo)
	if err != nil {
		return nil, err
	}
	log.Printf("Discovery complete. Found %d devices", len(devices))
	return devices, nil
}

// scan runs one combined discovery (HTTP and mDNS).
func (s *ShellyService) scan(ctx context.Context, networks []string, timeout time.Duration) ([]discovery.ShellyDevice, error) {
	if s.discover != nil {
		return s.discover(ctx, networks, timeout)
	}
	return discovery.CombinedDiscoveryWith(ctx, networks, timeout, s.Config.Discovery.EnableMDNS)
}

// storeDiscovered stores one discovered device and returns it, or nil when it cannot be stored.
// typedName names the device when this call creates it, and the discovered id when it is empty; a
// known device keeps its name.
func (s *ShellyService) storeDiscovered(sd discovery.ShellyDevice, typedName string) *DiscoveredDevice {
	// Skip devices without MAC address (can't use as unique identifier)
	if sd.MAC == "" {
		s.logger.WithFields(map[string]any{
			"device_ip": sd.IP,
			"device_id": sd.ID,
			"component": "service",
		}).Warn("Skipping device with empty MAC address")
		return nil
	}

	// Prepare discovery update data
	update := database.DiscoveryUpdate{
		IP:       sd.IP,
		Type:     discovery.GetDeviceType(sd.Model),
		Firmware: sd.Version,
		Status:   "online",
		LastSeen: sd.Discovered,
	}
	initialName := typedName
	if initialName == "" {
		initialName, update.NamedBySearch = sd.ID, true
	}

	// The address the device had, which the upsert replaces. An error leaves it unknown.
	var before database.Device
	known := database.FirstDeviceByMAC(s.DB.GetDB(), &before, sd.MAC) == nil

	// Use UpsertDeviceFromDiscovery to preserve existing data
	device, created, released, err := s.DB.UpsertDeviceFromDiscovery(sd.MAC, update, initialName)
	if err != nil {
		s.logger.WithFields(map[string]any{
			"mac":       sd.MAC,
			"ip":        sd.IP,
			"error":     err.Error(),
			"component": "service",
		}).Error("Failed to upsert device from discovery")
		return nil
	}

	// Store the latest discovery info in the settings and keep the rest, the login included
	if err := s.backfillDiscoverySettings(device, sd.Model, sd.Generation, sd.AuthEn); err != nil {
		s.logger.WithFields(map[string]any{
			"device_id": device.ID,
			"error":     err.Error(),
			"component": "service",
		}).Error("Failed to update device settings")
	}

	found := &DiscoveredDevice{Device: *device, Added: created, Released: released}
	if known && !created && before.IP != device.IP {
		found.Moved, found.MovedFrom = true, before.IP
	}
	return found
}

// DiscoverHost probes the one address with an HTTP read and stores the device found there, and no
// other device. It returns nil when no Shelly device answers at the address. mDNS is not used,
// because it answers for every device on the network whatever address was asked for. name is the
// name of the device when this call adds it, and the discovered id when name is empty.
func (s *ShellyService) DiscoverHost(ip, name string) (*DiscoveredDevice, error) {
	if err := checkIPv4(ip); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	timeout := time.Duration(s.Config.Discovery.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 2 * time.Second
	}

	probe := s.probe
	if probe == nil {
		probe = func(ctx context.Context, host string, timeout time.Duration) (*discovery.ShellyDevice, error) {
			return discovery.NewScanner(timeout, 1).ScanHost(ctx, host)
		}
	}
	sd, err := probe(ctx, ip, timeout)
	if err != nil {
		return nil, fmt.Errorf("probe of %s failed: %w", ip, err)
	}
	if sd == nil {
		return nil, nil
	}
	return s.storeDiscovered(*sd, name), nil
}

// Stop gracefully stops the service
func (s *ShellyService) Stop() {
	s.logger.WithFields(map[string]any{
		"component": "service",
	}).Info("Stopping Shelly service")
	s.cancel()
}

// ClearClientCache clears the cached client for a specific device or all devices
func (s *ShellyService) ClearClientCache(deviceIP string) {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()

	if deviceIP == "" {
		// Clear all cached clients
		for ip := range s.clients {
			s.dropClientLocked(ip)
		}
		s.clientOwner = make(map[string]uint)
		s.clientAddr = make(map[uint]string)
		s.logger.WithFields(map[string]any{
			"component": "service",
		}).Info("Cleared all cached clients")
	} else {
		// Clear specific client
		s.dropClientLocked(deviceIP)
		s.logger.WithFields(map[string]any{
			"device_ip": deviceIP,
			"component": "service",
		}).Info("Cleared cached client for device")
	}
}

// dropClientLocked removes the cached client at ip and its owner record. The caller holds
// clientMu for writing.
func (s *ShellyService) dropClientLocked(ip string) {
	// The device transports set no idle timeout, so a dropped client keeps its connection open.
	if entry, ok := s.clients[ip]; ok {
		closeIdle(entry.client)
	}
	delete(s.clients, ip)
	if id, ok := s.clientOwner[ip]; ok {
		delete(s.clientOwner, ip)
		if s.clientAddr[id] == ip {
			delete(s.clientAddr, id)
		}
	}
}

// cachedClientLocked returns the cached client for the device at its current address. It first
// drops what the cache holds under a stale address: the entry at the address the device used
// before it moved, and an entry at this address that was built for another device. The caller
// holds clientMu for writing.
func (s *ShellyService) cachedClientLocked(device *database.Device) (shelly.Client, bool) {
	if prev, ok := s.clientAddr[device.ID]; ok && prev != device.IP {
		s.dropClientLocked(prev)
	}
	if owner, ok := s.clientOwner[device.IP]; ok && owner != device.ID {
		s.dropClientLocked(device.IP)
	}
	entry, ok := s.clients[device.IP]
	return entry.client, ok
}

// cachedClient is a cached client with the saved login of the record it was built from. The
// device compares that login, so a rejection is read against it and not against a caller's
// older snapshot of the record.
type cachedClient struct {
	client shelly.Client
	// gen is the generation that the client speaks. Discovery can correct the stored one.
	gen  int
	auth bool
	user string
	pass string
	// saveOwed marks a client whose configured login is still to be saved: the next lookup builds
	// a new one and tries again.
	saveOwed bool
}

// reloadRecord gives device the address, the MAC address and the settings that the database holds
// now, from one read, so that no client sends the login of one read to the address of another
// (ginsys/shelly-manager#1034). A device that the database does not hold has no newer record than
// the caller's.
func (s *ShellyService) reloadRecord(device *database.Device) error {
	if device.ID == 0 {
		return nil
	}
	fresh, err := s.DB.GetDevice(device.ID)
	switch {
	case err == nil:
		device.IP, device.MAC, device.Settings = fresh.IP, fresh.MAC, fresh.Settings
		return nil
	case errors.Is(err, gorm.ErrRecordNotFound):
		return nil
	}
	// Not %w: a database that timed out must not read as a device that did not answer.
	return fmt.Errorf("failed to reload device %d: %v", device.ID, err)
}

// builtWithLocked reports whether client is still the cached one at ip and was built with the
// generation and the login that settings holds. Neither the connection test nor the identity read
// that takes its place shows either: a Shelly answers both without a login, so they pass for a
// client that lacks the login saved since, on this server or another (ginsys/shelly-manager#1030),
// and for one that speaks the protocol of another generation (ginsys/shelly-manager#1047). The
// caller holds clientMu.
func (s *ShellyService) builtWithLocked(ip string, client shelly.Client, settings string) bool {
	stored, err := parseClientSettings(settings)
	if err != nil {
		return false
	}
	entry := s.clients[ip]
	return entry.client == client && !entry.saveOwed && entry.gen == stored.Gen &&
		entry.auth == stored.AuthEnabled && entry.user == stored.AuthUser && entry.pass == stored.AuthPass
}

// rejectedLogin returns the saved login that the cached client was built with. ok is false when
// the cache no longer holds that exact client, so the login it carried is unknown.
func (s *ShellyService) rejectedLogin(ip string, client shelly.Client) (user, pass string, ok bool) {
	s.clientMu.RLock()
	defer s.clientMu.RUnlock()
	entry, cached := s.clients[ip]
	if !cached || entry.client != client {
		return "", "", false
	}
	return entry.user, entry.pass, true
}

// storeClientLocked caches the client for the device at its current address, with the saved
// login it was built from, and records the device as its owner. The caller holds clientMu for
// writing.
func (s *ShellyService) storeClientLocked(device *database.Device, client shelly.Client, user, pass string) {
	s.dropClientLocked(device.IP)
	// A settings text that does not parse never gets this far; auth then stays false.
	settings, _ := parseClientSettings(device.Settings)
	s.clients[device.IP] = cachedClient{client: client, gen: settings.Gen, auth: settings.AuthEnabled, user: user, pass: pass}
	if device.ID == 0 {
		return
	}
	s.clientOwner[device.IP] = device.ID
	s.clientAddr[device.ID] = device.IP
}

// getClient returns a cached client or creates a new one for the device
func (s *ShellyService) getClient(device *database.Device) (shelly.Client, error) {
	return s.getClientWithRetry(device, true)
}

// getClientWithAuthRetry gets a client and retries with config credentials if auth fails
func (s *ShellyService) getClientWithAuthRetry(device *database.Device) (shelly.Client, error) {
	// First, try to get a client normally
	client, err := s.getClientWithRetry(device, false) // Don't allow retry to prevent loops
	if err != nil {
		return nil, err
	}

	// Quick test to see if auth works - use a simple endpoint
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Try GetInfo first as it's faster and still returns auth errors
	s.logger.WithFields(map[string]any{
		"device_id":      device.ID,
		"device_ip":      device.IP,
		"testing_client": true,
		"component":      "service",
	}).Debug("Testing client authentication with GetInfo")

	_, testErr := client.GetInfo(ctx)

	if testErr != nil {
		s.logger.WithFields(map[string]any{
			"device_id":     device.ID,
			"device_ip":     device.IP,
			"error":         testErr.Error(),
			"is_auth_error": shelly.IsAuthError(testErr),
			"component":     "service",
		}).Warn("Client test failed")
	} else {
		s.logger.WithFields(map[string]any{
			"device_id": device.ID,
			"device_ip": device.IP,
			"component": "service",
		}).Debug("Client test successful")
	}

	// If no error or non-auth error, return the client
	if testErr == nil || !shelly.IsAuthError(testErr) {
		return client, nil
	}

	// Auth failed, try to recover
	s.logger.WithFields(map[string]any{
		"device_id": device.ID,
		"device_ip": device.IP,
		"component": "service",
	}).Debug("Auth failed, attempting recovery")

	// The rejected login is the one that the cached client was built with, which the record can
	// have left since. A login saved only in the legacy settings.auth pair counts as a saved login:
	// the client builders use it, so a rejected one is cleared the same way. known is false when
	// the cache dropped the client meanwhile: then nothing is cleared and the retry reads the
	// stored record.
	rejectedUser, rejectedPass, known := s.rejectedLogin(device.IP, client)
	// A copy: the identity check and the clear below stay on the address that sent the refusal, so
	// that a refusal from another device there never clears the login of a device that has moved.
	now := *device
	if loadErr := s.reloadRecord(&now); loadErr != nil {
		return nil, loadErr
	}
	settings, parseErr := parseClientSettings(now.Settings)
	if parseErr != nil {
		return nil, fmt.Errorf("failed to parse settings: %w", parseErr)
	}

	// Only retry if a saved login is in play (to avoid infinite loop): the client's, or the one
	// stored now. A client built without a login can meet a login that a writer without clientMu
	// stored later, and the clear below keeps that one.
	if !known || rejectedUser != "" || rejectedPass != "" || settings.AuthUser != "" || settings.AuthPass != "" {
		// A device that is not the stored one says nothing about the stored login: leave it.
		if idErr := s.checkStoredIdentity(device); idErr != nil {
			return nil, loginRefusedBy(testErr, idErr)
		}

		s.logger.WithFields(map[string]any{
			"device_id": device.ID,
			"device_ip": device.IP,
			"component": "service",
		}).Info("Clearing failed credentials and retrying with config")

		// Clear the login the device rejected, unless a newer one was saved meanwhile. The
		// retry below reads the stored record either way.
		if known {
			s.clearRejectedLogin(device, rejectedUser, rejectedPass)
		}

		// Retry with config credentials - use getClientWithRetry with false to prevent infinite recursion
		s.logger.WithFields(map[string]any{
			"device_id": device.ID,
			"device_ip": device.IP,
			"component": "service",
		}).Info("Retrying with config credentials after clearing bad saved credentials")

		retryClient, retryErr := s.getClientWithRetry(device, false)
		if retryErr != nil {
			s.logger.WithFields(map[string]any{
				"device_id": device.ID,
				"device_ip": device.IP,
				"error":     retryErr.Error(),
				"component": "service",
			}).Error("Retry with config credentials failed")
		} else {
			s.logger.WithFields(map[string]any{
				"device_id": device.ID,
				"device_ip": device.IP,
				"component": "service",
			}).Info("Retry with config credentials successful")
		}
		return retryClient, retryErr
	}

	// No saved credentials but auth required - config should have been tried already
	s.logger.WithFields(map[string]any{
		"device_id": device.ID,
		"device_ip": device.IP,
		"component": "service",
	}).Warn("Device requires auth but no working credentials available")

	return client, testErr // Return the client anyway, let the caller handle the auth error
}

// clientSettings is what the client builders read from the settings of a device.
type clientSettings struct {
	Model       string `json:"model"`
	Gen         int    `json:"gen"`
	AuthEnabled bool   `json:"auth_enabled"`
	AuthUser    string `json:"auth_user,omitempty"`
	AuthPass    string `json:"auth_pass,omitempty"`
}

// parseClientSettings reads the generation and the login from the settings of a device.
func parseClientSettings(raw string) (clientSettings, error) {
	// Handle empty settings gracefully: a device without configuration is a Gen1 device.
	if raw == "" {
		return clientSettings{Model: "Unknown", Gen: 1}, nil
	}
	var settings clientSettings
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return settings, fmt.Errorf("failed to parse device settings: %w", err)
	}
	// Credentials saved before the flat keys existed are still honoured.
	if settings.AuthUser == "" && settings.AuthPass == "" {
		if user, pass, ok := configuration.LegacyDeviceAuth(raw); ok {
			settings.AuthEnabled = true
			settings.AuthUser, settings.AuthPass = user, pass
		}
	}
	return settings, nil
}

// saveWorkingLoginLocked stores the login that just worked for device, and writes the settings
// column only (ginsys/shelly-manager#565). The caller holds clientMu, which every settings writer
// of this service takes, and the network check that ran under it can be slow, so the text is built
// from a fresh read of the stored row: device is the caller's copy, read before that check. The
// stored document keeps every key it holds. A login that changed since the caller's read stays: it
// was saved on purpose by a writer that does not take clientMu, and the login found here only
// spares the user from typing one. device.Settings follows the text that was written.
func (s *ShellyService) saveWorkingLoginLocked(device *database.Device, user, pass string) error {
	before, _ := parseClientSettings(device.Settings)
	written, err := s.writeSettings(device.ID, func(stored *database.Device) (string, bool, error) {
		document, err := decodeSettings(stored.Settings)
		if err != nil {
			return "", false, err
		}
		// Only a login that changed since the caller's read is kept. An unchanged pair, complete or
		// not, is what made the caller fall back to the config login, so the working login replaces it.
		// A record that another server gave another MAC is not the device that was shown to take it.
		current, _ := parseClientSettings(stored.Settings)
		if stored.MAC != device.MAC || current.AuthUser != before.AuthUser || current.AuthPass != before.AuthPass {
			return "", false, nil
		}
		document["auth_enabled"] = true
		document["auth_user"] = user
		document["auth_pass"] = pass
		text, err := json.Marshal(document)
		if err != nil {
			return "", false, err
		}
		return string(text), true, nil
	})
	if err != nil {
		return err
	}
	device.Settings = written.Settings
	return nil
}

// ClientGeneration is the generation a client for the device is built for, read from its stored
// settings as the client builder reads them.
func ClientGeneration(device *database.Device) (int, error) {
	settings, err := parseClientSettings(device.Settings)
	return settings.Gen, err
}

// newDeviceClient builds a client for a device of that generation. It sends no login unless both
// user and pass are set.
func newDeviceClient(gen int, ip, user, pass string) (shelly.Client, error) {
	if ip == "" {
		return nil, configuration.ErrNoAddress
	}
	switch gen {
	case 1:
		var opts []gen1.ClientOption
		if user != "" && pass != "" {
			opts = append(opts, gen1.WithAuth(user, pass))
		}
		return gen1.NewClient(ip, opts...), nil
	case 2, 3:
		var opts []gen2.ClientOption
		if user != "" && pass != "" {
			opts = append(opts, gen2.WithAuth(user, pass))
		}
		return gen2.NewClient(ip, opts...), nil
	default:
		return nil, fmt.Errorf("unsupported device generation: %d", gen)
	}
}

// getClientWithRetry returns a cached client or creates a new one with retry logic
func (s *ShellyService) getClientWithRetry(device *database.Device, allowRetry bool) (shelly.Client, error) {
	// The caller's record can be old: the cache is looked up at the address the device has now.
	if err := s.reloadRecord(device); err != nil {
		return nil, err
	}
	s.clientMu.Lock()
	client, exists := s.cachedClientLocked(device)
	current := exists && s.builtWithLocked(device.IP, client, device.Settings)
	s.clientMu.Unlock()

	if exists {
		checked := *device
		if current {
			// Test if existing client still works. The test of a client that carries a login would
			// send it to whatever answers, so the identity read, which carries none, takes its place.
			var err error
			settings, _ := parseClientSettings(device.Settings) // current: it parses
			if user, _, _ := s.loginToSend(settings); user != "" {
				if err = s.checkStoredIdentity(device); err == nil {
					// The record can change during that read, which then says nothing about it.
					if loadErr := s.reloadRecord(device); loadErr != nil {
						return nil, loadErr
					}
				}
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				err = client.TestConnection(ctx)
			}
			if err == nil && device.IP == checked.IP && device.MAC == checked.MAC && device.Settings == checked.Settings {
				return client, nil
			}
		}
		// The client no longer works, or the record has changed: recreate it
		s.evictClient(checked.IP, client)
	}

	if s.beforeClientBuild != nil {
		s.beforeClientBuild()
	}

	// A login is sent only to a device that has just shown the stored MAC address in a read without
	// one (ginsys/shelly-manager#1046). That read is a network call and clientMu is shared by every
	// device, so it runs before the lock: one silent device must not stall the others. Under the
	// lock the record is read again, and a read made for another address or MAC address does not
	// count. The device can still change between that read and the next request.
	var settings clientSettings
	var authUser, authPass string
	var configured bool // the login comes from the configuration: it is saved if it works
	var checked bool
	var checkedIP, checkedMAC string
	for try := 1; ; try++ {
		before, parseErr := parseClientSettings(device.Settings)
		if parseErr != nil {
			return nil, parseErr
		}
		if user, _, _ := s.loginToSend(before); user != "" {
			if err := s.checkStoredIdentity(device); err != nil {
				return nil, err
			}
			checked, checkedIP, checkedMAC = true, device.IP, device.MAC
		}

		// The cache lock is released once the client is cached: the connection test and the retry
		// below run without it, because the retry takes the lock again.
		s.clientMu.Lock()

		// The device passed in may predate a credential update. UpdateDeviceAuth writes the
		// database and then clears the cache under this lock, so a reload here sees the new login,
		// or the clear runs after the publish below and removes the client built from the old one.
		// A failed reload is an error: the old settings could be the ones the update replaced. A
		// device that the database does not hold has no update to miss, because UpdateDeviceAuth
		// refuses it, so its own settings stand.
		if loadErr := s.reloadRecord(device); loadErr != nil {
			s.clientMu.Unlock()
			return nil, loadErr
		}
		settings, parseErr = parseClientSettings(device.Settings)
		if parseErr != nil {
			s.clientMu.Unlock()
			return nil, parseErr
		}
		authUser, authPass, configured = s.loginToSend(settings)
		if authUser == "" || (checked && device.IP == checkedIP && device.MAC == checkedMAC) {
			break // with the lock held
		}
		s.clientMu.Unlock()
		if try == 3 {
			return nil, fmt.Errorf("%w: the device record changed while the device was identified; try again",
				configuration.ErrDeviceIdentity)
		}
	}

	// Check again in case another goroutine created it
	if client, exists = s.cachedClientLocked(device); exists && s.builtWithLocked(device.IP, client, device.Settings) {
		s.clientMu.Unlock()
		return client, nil
	}

	fields := map[string]any{"device_id": device.ID, "device_ip": device.IP, "component": "service"}
	switch {
	case configured:
		s.logger.WithFields(fields).Debug("Using config credentials")
	case authUser != "":
		s.logger.WithFields(fields).Debug("Using saved device credentials")
	case settings.AuthEnabled:
		s.logger.WithFields(fields).Warn("Device requires auth but no credentials available")
	}

	// Create appropriate client based on generation
	client, buildErr := newDeviceClient(settings.Gen, device.IP, authUser, authPass)
	if buildErr != nil {
		s.clientMu.Unlock()
		return nil, buildErr
	}

	// Test the connection to verify credentials work
	var saveOwed bool
	if configured {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		// Try to get status to really verify credentials work
		_, err := client.GetStatus(ctx)
		if err == nil {
			// The login works on whatever answers at this address: it is kept for the stored
			// device only, which the read above has shown to be there.
			if s.keepWorkingLoginLocked(device, authUser, authPass) {
				settings.AuthUser = authUser
				settings.AuthPass = authPass
			} else {
				// The next request tries the save again.
				saveOwed = device.ID != 0
			}
		} else if shelly.IsAuthError(err) {
			s.logger.WithFields(map[string]any{
				"device_id": device.ID,
				"device_ip": device.IP,
				"component": "service",
			}).Debug("Config credentials did not work for device")
		}
	}

	if s.beforeClientPublish != nil {
		s.beforeClientPublish()
	}

	// Cache the client as what it was built with: the record in device can have changed during the
	// login try, and the next lookup has to see that difference.
	s.storeClientLocked(device, client, settings.AuthUser, settings.AuthPass)
	entry := s.clients[device.IP]
	entry.gen, entry.auth, entry.saveOwed = settings.Gen, settings.AuthEnabled, saveOwed
	s.clients[device.IP] = entry
	s.clientMu.Unlock()

	// Test the client works
	testCtx, testCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer testCancel()

	if err := client.TestConnection(testCtx); err != nil && shelly.IsAuthError(err) && allowRetry {
		// If auth failed with saved credentials, clear them and try with config credentials
		if settings.AuthUser != "" && settings.AuthPass != "" {
			s.logger.WithFields(map[string]any{
				"device_id": device.ID,
				"device_ip": device.IP,
				"component": "service",
			}).Info("Saved credentials failed, retrying with config credentials")

			// A device that is not the stored one says nothing about the stored login: leave it.
			if idErr := s.checkStoredIdentity(device); idErr != nil {
				return nil, loginRefusedBy(err, idErr)
			}

			// Clear the saved login the device rejected, unless a newer one replaced it.
			s.clearRejectedLogin(device, settings.AuthUser, settings.AuthPass)
			s.evictClient(device.IP, client)

			// Retry with config credentials
			return s.getClientWithRetry(device, false)
		}
	}

	return client, nil
}

// evictClient removes the cached client for ip only if it is still the given client. The
// connection test runs without the cache lock, so another request can already have cached a
// working replacement; a late failure of the old client must not evict it.
func (s *ShellyService) evictClient(ip string, client shelly.Client) {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	if cached, ok := s.clients[ip]; ok && cached.client == client {
		s.dropClientLocked(ip)
	}
}

// clearRejectedLogin removes the saved login from the device record, but only while the record
// still holds the login that the device rejected and the MAC of device. It reads the record under
// clientMu, the lock that UpdateDeviceAuth holds for its write, and writes only if that record is
// still the stored one (writeSettings), so a login saved after the rejected request, on this server
// or another, is never erased, and it writes the record it read, never the caller's older snapshot.
// It returns true when the caller should retry: the login was cleared, a different login is stored
// now, or the record has another MAC now. The caller must not hold clientMu.
func (s *ShellyService) clearRejectedLogin(device *database.Device, rejectedUser, rejectedPass string) bool {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()

	// kept says that the stored login is not the rejected one, cleared that it was removed.
	var kept, cleared bool
	decide := func(record *database.Device) (string, bool, error) {
		kept, cleared = false, false
		stored, err := parseClientSettings(record.Settings)
		if err != nil {
			return "", false, nil
		}
		// A record that has another MAC since the caller identified its device keeps its login too.
		moved := configuration.StoredMAC(record.MAC) != configuration.StoredMAC(device.MAC)
		if moved || stored.AuthUser != rejectedUser || stored.AuthPass != rejectedPass {
			kept = true
			return "", false, nil
		}

		var settings map[string]interface{}
		if json.Unmarshal([]byte(record.Settings), &settings) != nil {
			return "", false, nil
		}
		// The nested pair counts too: the client builders fall back to it when the flat keys are
		// gone, so leaving it would retry with the login the device just rejected. A boolean "auth"
		// from discovery is not a login and stays.
		_, nestedPair := settings["auth"].(map[string]interface{})
		if settings["auth_user"] == nil && settings["auth_pass"] == nil && !nestedPair {
			return "", false, nil
		}
		delete(settings, "auth_user")
		delete(settings, "auth_pass")
		if nestedPair {
			delete(settings, "auth")
		}
		// The client builders read a legacy pair as auth enabled. Keep that after the pair is gone,
		// so the retry falls back to the provisioning login and does not go unauthenticated.
		if stored.AuthEnabled {
			settings["auth_enabled"] = true
		}
		updated, err := json.Marshal(settings)
		if err != nil {
			return "", false, nil
		}
		cleared = true
		return string(updated), true, nil
	}

	record := device
	if device.ID == 0 {
		// A device with no record has nothing to write.
		_, _, _ = decide(device)
		cleared = false
	} else {
		var err error
		if record, err = s.writeSettings(device.ID, decide); err != nil {
			s.logger.WithFields(map[string]any{
				"device_id": device.ID,
				"error":     err.Error(),
				"component": "service",
			}).Error("Failed to clear the rejected credentials")
			return false
		}
	}
	if !kept && !cleared {
		return false
	}
	// A cached client may carry the rejected login (a cache hit never refreshes the caller's
	// snapshot), so it is dropped and the caller retries from the stored record.
	s.dropClientLocked(device.IP)
	// The address and the MAC address come with the settings, so that a retry that finds the record
	// gone does not send its login to an older address.
	device.IP, device.MAC, device.Settings = record.IP, record.MAC, record.Settings
	return true
}

// recordDeviceOnline marks the device online. It writes the status and the last seen time and
// nothing else, and it does not move updated_at. A status read is an observation, not an edit:
// a whole-row save here would write old fields over a login or an edit that was saved meanwhile,
// and it would make the version of the device page stale on every status poll
// (ginsys/shelly-manager#502).
func (s *ShellyService) recordDeviceOnline(device *database.Device) error {
	lastSeen := time.Now()
	if err := s.DB.RecordDeviceSeen(device.ID, "online", lastSeen); err != nil {
		return err
	}
	device.Status, device.LastSeen = "online", lastSeen
	return nil
}

// ControlDevice sends a control command to a device
func (s *ShellyService) ControlDevice(deviceID uint, action string, params map[string]interface{}) error {
	// Get device from database
	device, err := s.DB.GetDevice(deviceID)
	if err != nil {
		return fmt.Errorf("device not found: %w", err)
	}

	// Said before "offline", which a search would not be asked to mend.
	if device.IP == "" {
		return configuration.ErrNoAddress
	}

	// Pre-check: fail fast if device is offline (bypass with force flag)
	force, _ := params["force"].(bool)
	if !force && device.Status == "offline" {
		return ErrDeviceOffline
	}

	// Read the channel once, before any device call: it picks the relay that switches.
	channel := 0
	switch action {
	case "on", "off", "toggle":
		if channel, err = actionChannel(params); err != nil {
			return err
		}
	case "reboot":
	default:
		// Refused here: a silent device must not decide this answer.
		return fmt.Errorf("unknown action: %s", action)
	}

	// Get or create client
	client, err := s.getClient(device)
	if err != nil {
		return unansweredCommand(device, commandNotCarriedOut, fmt.Errorf("failed to create client: %w", err))
	}

	// A stale address leads to another device: a switch or a reboot is sent only to the stored
	// one.
	if err = s.checkStoredIdentity(device); err != nil {
		return unansweredCommand(device, commandNotCarriedOut, err)
	}

	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()

	// Execute action with auth retry
	var actionErr error
	switch action {
	case "on":
		err = unansweredCommand(device, commandMayHaveRun, client.SetSwitch(ctx, channel, true))

	case "off":
		err = unansweredCommand(device, commandMayHaveRun, client.SetSwitch(ctx, channel, false))

	case "toggle":
		// Get current status
		status, statusErr := client.GetStatus(ctx)
		if statusErr != nil {
			return unansweredCommand(device, commandNotCarriedOut, fmt.Errorf("failed to get status: %w", statusErr))
		}
		if len(status.Switches) > channel {
			newState := !status.Switches[channel].Output
			err = unansweredCommand(device, commandMayHaveRun, client.SetSwitch(ctx, channel, newState))
		} else {
			err = fmt.Errorf("channel %d not found", channel)
		}

	case "reboot":
		err = unansweredCommand(device, commandMayHaveRun, client.Reboot(ctx))
	}

	actionErr = err

	// If auth failed, retry with cleared credentials
	if actionErr != nil && shelly.IsAuthError(actionErr) {
		s.logger.WithFields(map[string]any{
			"device_id": deviceID,
			"device_ip": device.IP,
			"action":    action,
			"component": "service",
		}).Info("Auth failed, clearing credentials and retrying")

		// Clear the login the device rejected, unless a newer one was saved meanwhile. The
		// rejected login is the one the cached client carries, not the one in the record read at
		// the start of the call. When the cache dropped that client, nothing is cleared and the
		// retry reads the stored record.
		rejectedUser, rejectedPass, known := s.rejectedLogin(device.IP, client)
		// The address can have changed hands since the check above, and another device's refusal
		// says nothing about the stored login: ask who refused before anything is cleared.
		if known && (rejectedUser != "" || rejectedPass != "") {
			if idErr := s.checkStoredIdentity(device); idErr != nil {
				return loginRefusedBy(actionErr, idErr)
			}
		}
		if !known || s.clearRejectedLogin(device, rejectedUser, rejectedPass) {
			// Get new client and retry
			client, err = s.getClient(device)
			// A command goes only to the stored device, and the address can have changed hands since
			// the last read.
			if err == nil {
				err = s.checkStoredIdentity(device)
			}
			// Another device or a silent one, found by the builder or by that read, is the answer, not
			// the refused login that led here. Any other failure leaves the refused login as the answer.
			err = unansweredCommand(device, commandNotCarriedOut, err)
			var unanswered *DeviceUnansweredError
			if errors.Is(err, configuration.ErrDeviceIdentity) || errors.As(err, &unanswered) {
				return err
			}
			if err == nil {
				// Retry the action
				switch action {
				case "on":
					actionErr = unansweredCommand(device, commandMayHaveRun, client.SetSwitch(ctx, channel, true))

				case "off":
					actionErr = unansweredCommand(device, commandMayHaveRun, client.SetSwitch(ctx, channel, false))

				case "toggle":
					status, err := client.GetStatus(ctx)
					switch {
					case err != nil:
						actionErr = unansweredCommand(device, commandNotCarriedOut, err)
					case len(status.Switches) > channel:
						newState := !status.Switches[channel].Output
						actionErr = unansweredCommand(device, commandMayHaveRun, client.SetSwitch(ctx, channel, newState))
					default:
						actionErr = fmt.Errorf("channel %d not found", channel)
					}

				case "reboot":
					actionErr = unansweredCommand(device, commandMayHaveRun, client.Reboot(ctx))
				}

				if actionErr == nil {
					s.logger.WithFields(map[string]any{
						"device_id": deviceID,
						"device_ip": device.IP,
						"action":    action,
						"component": "service",
					}).Info("Action succeeded after auth retry")
				}
			}
		}
	}

	if actionErr != nil {
		return fmt.Errorf("action failed: %w", actionErr)
	}

	// Update device status in database
	if err := s.recordDeviceOnline(device); err != nil {
		s.logger.WithFields(map[string]any{
			"device_id": device.ID,
			"error":     err.Error(),
		}).Error("Failed to update device")
	}

	s.logger.WithFields(map[string]any{
		"device_id": deviceID,
		"device_ip": device.IP,
		"action":    action,
		"component": "service",
	}).Info("Device control executed")

	return nil
}

// GetDeviceStatus retrieves the current status of a device
func (s *ShellyService) GetDeviceStatus(deviceID uint) (map[string]interface{}, error) {
	// Get device from database
	device, err := s.DB.GetDevice(deviceID)
	if err != nil {
		return nil, fmt.Errorf("device not found: %w", err)
	}
	if device.IP == "" {
		return nil, configuration.ErrNoAddress
	}

	if device.Status == "offline" {
		// Allow a short revalidation probe if recently marked offline (within 5 minutes)
		if time.Since(device.LastSeen) <= 5*time.Minute {
			client, clientErr := s.getClient(device)
			if clientErr == nil {
				probeCtx, probeCancel := context.WithTimeout(s.ctx, 3*time.Second)
				defer probeCancel()
				if status, probeErr := client.GetStatus(probeCtx); probeErr == nil {
					_ = s.recordDeviceOnline(device)
					return map[string]interface{}{
						"device_id":   deviceID,
						"ip":          device.IP,
						"online":      true,
						"temperature": status.Temperature,
						"uptime":      status.Uptime,
						"wifi":        status.WiFiStatus,
						"switches":    status.Switches,
						"meters":      status.Meters,
					}, nil
				}
			}
		}
		return nil, ErrDeviceOffline
	}

	// Get or create client
	client, err := s.getClient(device)
	if err != nil {
		return nil, unansweredOr(device, fmt.Errorf("failed to create client: %w", err))
	}

	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()

	// Get status from device
	status, err := client.GetStatus(ctx)
	if err != nil {
		return nil, unansweredOr(device, fmt.Errorf("failed to get status: %w", err))
	}

	// Convert to map for JSON response. An answer is given only after the device answered.
	result := map[string]interface{}{
		"device_id":   deviceID,
		"ip":          device.IP,
		"online":      true,
		"temperature": status.Temperature,
		"uptime":      status.Uptime,
		"wifi":        status.WiFiStatus,
		"switches":    status.Switches,
		"meters":      status.Meters,
	}

	// Record the device as online through a reloaded record, so the write keeps a login that
	// UpdateDeviceAuth saved while the request ran.
	if err := s.recordDeviceOnline(device); err != nil {
		s.logger.WithFields(map[string]any{
			"device_id": device.ID,
			"error":     err.Error(),
		}).Error("Failed to update device")
	}

	return result, nil
}

// GetDeviceEnergy retrieves energy consumption data
func (s *ShellyService) GetDeviceEnergy(deviceID uint, channel int) (*shelly.EnergyData, error) {
	// Get device from database
	device, err := s.DB.GetDevice(deviceID)
	if err != nil {
		return nil, fmt.Errorf("device not found: %w", err)
	}

	if device.IP == "" {
		return nil, configuration.ErrNoAddress
	}

	if device.Status == "offline" {
		return nil, ErrDeviceOffline
	}

	// Get or create client
	client, err := s.getClient(device)
	if err != nil {
		return nil, unansweredOr(device, fmt.Errorf("failed to create client: %w", err))
	}

	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()

	// Get energy data
	energy, err := client.GetEnergyData(ctx, channel)
	if err != nil {
		return nil, unansweredOr(device, fmt.Errorf("failed to get energy data: %w", err))
	}

	return energy, nil
}

// ImportDeviceConfig reads the settings of the device into the manager. It writes nothing to the
// device and removes no stored login; a device that asks for a login and has none stored is tried
// as a search tries it (loginsToTry). A failed read of the device is a *SettingsReadError.
func (s *ShellyService) ImportDeviceConfig(deviceID uint) (*configuration.DeviceConfig, error) {
	return s.ImportDeviceConfigWithLogin(deviceID, "", "")
}

// ImportDeviceConfigWithLogin is ImportDeviceConfig with a login that is tried first, under the same
// rules.
func (s *ShellyService) ImportDeviceConfigWithLogin(deviceID uint, username, password string) (*configuration.DeviceConfig, error) {
	logins, err := s.loginsToTry(username, password)
	if err != nil {
		return nil, err
	}
	config, reason, err := s.readDeviceSettings(deviceID, logins)
	if reason != "" {
		// A device that asked for a login or refused one answered. A read that succeeds needs no
		// mark: it stores a reading, and the record stays as it was.
		s.countAnswer(&database.Device{ID: deviceID}, reason)
		return nil, &SettingsReadError{Reason: reason, Err: err}
	}
	return config, err
}

// ReadDeviceConfig reads the device's live configuration and stores nothing:
// the stored configuration, its sync status and its history stay as they were.
// ImportDeviceConfig is the read that is kept.
func (s *ShellyService) ReadDeviceConfig(deviceID uint) (*configuration.DeviceConfig, error) {
	device, err := s.DB.GetDevice(deviceID)
	if err != nil {
		return nil, fmt.Errorf("device not found: %w", err)
	}

	client, err := s.getClientWithAuthRetry(device)
	if err != nil {
		s.logger.WithFields(map[string]any{
			"device_id": device.ID,
			"device_ip": device.IP,
			"error":     err.Error(),
			"component": "service",
		}).Error("ReadDeviceConfig: Failed to get client")
		return nil, unansweredOr(device, fmt.Errorf("failed to create client: %w", err))
	}

	config, err := s.ConfigSvc.ReadFromDevice(deviceID, client)
	if err != nil {
		return nil, unansweredOr(device, err)
	}
	return config, nil
}

// ApplyDesiredConfig pushes the device's desired configuration to the physical
// device and verifies it by reading it back.
func (s *ShellyService) ApplyDesiredConfig(ctx context.Context, deviceID uint,
	options ...configuration.ApplyOption) (*configuration.ApplyVerifyResult, error) {
	device, err := s.DB.GetDevice(deviceID)
	if err != nil {
		return nil, fmt.Errorf("device not found: %w", err)
	}

	client, err := s.getClientWithAuthRetry(device)
	if err != nil {
		return nil, fmt.Errorf("failed to create client: %w", err)
	}

	return s.ConfigSvc.ConfigurationSvc.ApplyDesiredConfig(ctx, deviceID, client, DeviceModel(device), options...)
}

// DeviceModel returns the model identifier the configuration converters match on (for example
// "SHPLG-S"); see configuration.DeviceModel.
func DeviceModel(device *database.Device) string {
	return configuration.DeviceModel(device.Settings, device.Type)
}

// VerifyDesiredConfig compares the device's desired configuration with the
// live configuration on the physical device. It changes nothing.
func (s *ShellyService) VerifyDesiredConfig(ctx context.Context, deviceID uint) (*configuration.VerifyResult, error) {
	device, err := s.DB.GetDevice(deviceID)
	if err != nil {
		return nil, fmt.Errorf("device not found: %w", err)
	}

	// A device with no desired configuration cannot be verified, whatever its login: say so before
	// the device is contacted, as the drift check does.
	if noDesired := s.ConfigSvc.ConfigurationSvc.RequireDesiredConfig(deviceID); errors.Is(noDesired, configuration.ErrNoDesiredConfig) {
		return nil, noDesired
	}

	client, err := s.getClientWithAuthRetry(device)
	if err != nil {
		return nil, fmt.Errorf("failed to create client: %w", err)
	}

	return s.ConfigSvc.ConfigurationSvc.VerifyDesiredConfig(ctx, deviceID, client, DeviceModel(device))
}

// GetDeviceConfig gets the stored configuration for a device
func (s *ShellyService) GetDeviceConfig(deviceID uint) (*configuration.DeviceConfig, error) {
	return s.ConfigSvc.GetDeviceConfig(deviceID)
}

// UpdateDeviceConfig updates the stored configuration for a device
func (s *ShellyService) UpdateDeviceConfig(deviceID uint, configUpdate map[string]interface{}) error {
	return s.ConfigSvc.UpdateDeviceConfig(deviceID, configUpdate)
}

// GetImportStatus gets the import status for a device
func (s *ShellyService) GetImportStatus(deviceID uint) (*configuration.ImportStatus, error) {
	return s.ConfigSvc.GetImportStatus(deviceID)
}

// UpdateDeviceAuth updates device authentication credentials
func (s *ShellyService) UpdateDeviceAuth(deviceID uint, username, password string) error {
	// The read, the write and the cache drop happen under one hold of clientMu. A 401 path that
	// compares the stored login with the one the device rejected (clearRejectedLogin) then sees
	// either the old record or the finished update, never the middle.
	s.clientMu.Lock()
	defer s.clientMu.Unlock()

	// A writer on another server does not take clientMu: the login the user typed then goes over the
	// record as that writer left it.
	device, err := s.writeSettings(deviceID, func(record *database.Device) (string, bool, error) {
		// Update device settings with auth info
		settings := make(map[string]interface{})
		if record.Settings != "" {
			if unmarshalErr := json.Unmarshal([]byte(record.Settings), &settings); unmarshalErr != nil {
				s.logger.WithFields(map[string]any{
					"device_id": record.ID,
					"error":     unmarshalErr,
					"component": "service",
				}).Warn("Failed to unmarshal device settings, using empty settings")
			}
		}

		// Store under the keys the client builders read (auth_enabled, auth_user, auth_pass), and keep
		// the nested "auth" pair that older versions wrote in step with them. An SMA archive in the
		// older shape carries only "auth", redacted, and a forced restore takes its value from the
		// stored "auth"; the builders read that pair when the flat keys are absent
		// (configuration.LegacyDeviceAuth). Without it, such a restore drops the login.
		// An empty user disables auth: both client builders need a user and a password.
		if username == "" {
			settings["auth_enabled"] = false
			delete(settings, "auth_user")
			delete(settings, "auth_pass")
			delete(settings, "auth")
		} else {
			settings["auth_enabled"] = true
			settings["auth_user"] = username
			settings["auth_pass"] = password
			settings["auth"] = map[string]string{"username": username, "password": password}
		}

		settingsJSON, err := json.Marshal(settings)
		if err != nil {
			return "", false, fmt.Errorf("failed to encode device settings: %w", err)
		}
		return string(settingsJSON), true, nil
	})
	if err != nil {
		s.logger.WithFields(map[string]any{
			"device_id": deviceID,
			"error":     err.Error(),
		}).Error("Failed to update device")
		return err
	}

	// A cached client still carries the previous credentials. ClearClientCache takes clientMu,
	// which this function already holds, so the entry goes inline.
	s.dropClientLocked(device.IP)
	s.logger.WithFields(map[string]any{
		"device_ip": device.IP,
		"component": "service",
	}).Info("Cleared cached client for device")
	return nil
}

// DetectConfigDrift checks for configuration drift on a device
func (s *ShellyService) DetectConfigDrift(deviceID uint) (*configuration.ConfigDrift, error) {
	// Get device from database
	device, err := s.DB.GetDevice(deviceID)
	if err != nil {
		return nil, fmt.Errorf("device not found: %w", err)
	}

	if device.IP == "" {
		return nil, configuration.ErrNoAddress
	}

	if device.Status == "offline" {
		return nil, ErrDeviceOffline
	}

	// A device with no desired configuration cannot be checked, whatever its login: say so before
	// the device is contacted, so a login failure does not hide it.
	if noDesired := s.ConfigSvc.ConfigurationSvc.RequireDesiredConfig(deviceID); errors.Is(noDesired, configuration.ErrNoDesiredConfig) {
		return nil, noDesired
	}

	// Get or create client with auth retry
	ctx, cancel := s.singleDriftContext()
	defer cancel()

	client, err := s.getClientWithAuthRetry(device)
	if err != nil {
		return nil, unansweredOr(device, fmt.Errorf("failed to create client: %w", err))
	}

	// Detect drift
	drift, err := s.ConfigSvc.DetectDriftContext(ctx, deviceID, client)
	if err != nil {
		return nil, unansweredOr(device, err)
	}
	return drift, nil
}

// singleDriftDeadline runs from before the client of a single-device drift check is set up, and ends
// the device reads of the comparison. The setup keeps its own shorter timeouts and is not cut at it.
// It is under the 30 s request deadline of the server, so a silent device is named in the answer.
// Bulk and scheduled checks have no such deadline.
const singleDriftDeadline = 25 * time.Second

func (s *ShellyService) singleDriftContext() (context.Context, context.CancelFunc) {
	deadline := s.driftDeadline
	if deadline == 0 {
		deadline = singleDriftDeadline
	}
	return context.WithTimeout(s.ctx, deadline)
}

// BulkDetectConfigDrift checks for configuration drift on the given devices only, in the order
// given. An id that names no device is reported as that device's error. With stopOnError, the
// devices after the first error are reported skipped and not contacted.
func (s *ShellyService) BulkDetectConfigDrift(ctx context.Context, deviceIDs []uint, stopOnError bool) (*configuration.BulkDriftResult, error) {
	// Create client getter function that uses our auth retry logic
	clientGetter := func(deviceID uint) (shelly.Client, error) {
		device, err := s.DB.GetDevice(deviceID)
		if err != nil {
			return nil, fmt.Errorf("device not found: %w", err)
		}

		return s.getClientWithAuthRetry(device)
	}

	// Perform bulk drift detection
	return s.ConfigSvc.BulkDetectDrift(ctx, deviceIDs, clientGetter, stopOnError)
}

// ApplyConfigTemplate applies a configuration template to a device
func (s *ShellyService) ApplyConfigTemplate(deviceID uint, templateID uint, variables map[string]interface{}) error {
	return s.ConfigSvc.ApplyTemplate(deviceID, templateID, variables)
}

// Drift Schedule Management Methods

// GetDriftSchedules returns all drift detection schedules with their device lists
func (s *ShellyService) GetDriftSchedules() ([]configuration.DriftDetectionSchedule, error) {
	return s.ConfigSvc.ListDriftSchedules()
}

// GetDriftSchedule returns a specific drift detection schedule
func (s *ShellyService) GetDriftSchedule(scheduleID uint) (*configuration.DriftDetectionSchedule, error) {
	return s.ConfigSvc.GetDriftSchedule(scheduleID)
}

// CreateDriftSchedule validates and stores a drift detection schedule
func (s *ShellyService) CreateDriftSchedule(in configuration.ScheduleInput) (*configuration.DriftDetectionSchedule, error) {
	return s.ConfigSvc.CreateDriftSchedule(in)
}

// UpdateDriftSchedule replaces the editable fields of a drift detection schedule
func (s *ShellyService) UpdateDriftSchedule(scheduleID uint, revision int, in configuration.ScheduleInput) (*configuration.DriftDetectionSchedule, error) {
	return s.ConfigSvc.UpdateDriftSchedule(scheduleID, revision, in)
}

// ToggleDriftSchedule enables a disabled schedule or disables an enabled one
func (s *ShellyService) ToggleDriftSchedule(scheduleID uint) (*configuration.DriftDetectionSchedule, error) {
	return s.ConfigSvc.ToggleDriftSchedule(scheduleID)
}

// GetDriftScheduleRuns returns the newest runs of a drift detection schedule, without their results
func (s *ShellyService) GetDriftScheduleRuns(scheduleID uint, limit int) ([]configuration.DriftRunSummary, error) {
	return s.ConfigSvc.ListDriftScheduleRuns(scheduleID, limit)
}

// GetDriftScheduleRun returns one run of a drift detection schedule with what it found
func (s *ShellyService) GetDriftScheduleRun(scheduleID, runID uint) (*configuration.DriftRunDetail, error) {
	return s.ConfigSvc.GetDriftScheduleRun(scheduleID, runID)
}

// DeleteDriftSchedule removes a drift detection schedule with its device list and runs
func (s *ShellyService) DeleteDriftSchedule(scheduleID uint) error {
	return s.ConfigSvc.DeleteDriftSchedule(scheduleID)
}

// Comprehensive Drift Reporting Methods

// GetDriftReports returns drift reports with optional filtering
func (s *ShellyService) GetDriftReports(reportType string, deviceID *uint, limit int) ([]configuration.DriftReport, error) {
	return s.ConfigSvc.GetDriftReports(reportType, deviceID, limit)
}

// GenerateDeviceDriftReport generates a comprehensive drift report for a single device
func (s *ShellyService) GenerateDeviceDriftReport(deviceID uint) (*configuration.DriftReport, error) {
	device, err := s.DB.GetDevice(deviceID)
	if err != nil {
		return nil, fmt.Errorf("device not found: %w", err)
	}

	// No desired configuration, nothing to report on: say so before the device is contacted.
	if noDesired := s.ConfigSvc.ConfigurationSvc.RequireDesiredConfig(deviceID); errors.Is(noDesired, configuration.ErrNoDesiredConfig) {
		return nil, noDesired
	}

	ctx, cancel := s.singleDriftContext()
	defer cancel()

	client, err := s.getClientWithAuthRetry(device)
	if err != nil {
		return nil, unansweredOr(device, fmt.Errorf("failed to create client: %w", err))
	}

	report, err := s.ConfigSvc.GenerateDeviceDriftReport(ctx, deviceID, client)
	if err != nil {
		return nil, unansweredOr(device, err)
	}
	return report, nil
}

// GetDriftTrends returns drift trends with optional filtering
func (s *ShellyService) GetDriftTrends(deviceID *uint, resolved *bool, limit int) ([]configuration.DriftTrend, error) {
	return s.ConfigSvc.GetDriftTrends(deviceID, resolved, limit)
}

// MarkTrendResolved marks a drift trend as resolved
func (s *ShellyService) MarkTrendResolved(trendID uint) error {
	return s.ConfigSvc.MarkTrendResolved(trendID)
}

// EnhanceBulkDriftResult adds comprehensive reporting to bulk drift results
func (s *ShellyService) EnhanceBulkDriftResult(result *configuration.BulkDriftResult, scheduleID *uint) (*configuration.DriftReport, error) {
	return s.ConfigSvc.EnhanceBulkDriftResult(result, scheduleID)
}
