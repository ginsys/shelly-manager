package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/shelly"
)

// FirmwareVersion names one firmware as the device names it. Build is empty where the version itself
// is the build id (first generation).
type FirmwareVersion struct {
	Version string `json:"version"`
	Build   string `json:"build,omitempty"`
}

// Firmware is what a device says about its own firmware.
type Firmware struct {
	FirmwareVersion
	// MAC is that of the record whose device was asked; a start names it.
	MAC      string           `json:"mac"`
	Updating bool             `json:"updating"`
	Offered  *FirmwareVersion `json:"offered,omitempty"`
	// FromList says that Offered is the version in Shelly's list, not one that the device offers.
	FromList bool `json:"from_list,omitempty"`
	// Model is the model that the list offer is for, as the device named it.
	Model string `json:"model,omitempty"`
	// ListUnread says that Shelly's list was needed and could not be read.
	ListUnread bool `json:"list_unread,omitempty"`
}

// Why an update was not asked of the device.
var (
	ErrFirmwareOfferGone = errors.New("the device no longer offers that version")
	ErrFirmwareUpdating  = errors.New("the device is already updating")
	ErrFirmwareLockLost  = errors.New("the lock on the device was lost before the update was asked for")
	// The record was given another device's MAC since the person agreed.
	ErrFirmwareOtherDevice = errors.New("the record belongs to another device now")
	ErrFirmwareNoList      = errors.New("only a first generation device takes a version from Shelly's list")
	ErrFirmwareListUnread  = errors.New("the list of firmware could not be read")
	ErrFirmwareListGone    = errors.New("the list of firmware no longer has that version for this model")
	ErrFirmwareMoved       = errors.New("the address of the device changed before the update was asked for")
)

// The lock an apply holds, so that a send and an update do not start at the same time. A variable so
// that a test can lose it.
var firmwareLock = (*configuration.ConfigurationService).LockDevice

// FirmwareChangedError refuses an update that was agreed to while the device had another firmware.
type FirmwareChangedError struct{ Now FirmwareVersion }

func (e *FirmwareChangedError) Error() string { return "the device now has " + e.Now.Version }

// How long a device that was asked to look for newer firmware gets before it is asked what it found.
// A variable so that a test can shorten it.
var firmwareCheckWait = 3 * time.Second

// The time the calls to the device get. Together they stay under the time a request gets.
const (
	firmwareReadTimeout  = 8 * time.Second
	firmwareCheckTimeout = 2 * time.Second
	firmwareSendTimeout  = 10 * time.Second
	firmwareLockWait     = time.Second
)

// updateChecker is a client that has to be told to look for newer firmware before it can say what it
// found: the first generation. It names its version, the offer and whether it updates in one answer.
type updateChecker interface {
	RequestUpdateCheck(ctx context.Context) error
}

// firmwareClient is a client for the stored device. There is no "offline" pre-check: a device that
// restarts after an update reads as offline for a while and must still be read. agreed, where given, is
// the MAC the person agreed to: a record with another one is refused before its device is asked anything.
func (s *ShellyService) firmwareClient(deviceID uint, agreed string) (*database.Device, shelly.Client, error) {
	device, err := s.DB.GetDevice(deviceID)
	if err != nil {
		return nil, nil, fmt.Errorf("device not found: %w", err)
	}
	if agreed != "" && device.MAC != agreed {
		return device, nil, ErrFirmwareOtherDevice
	}
	client, err := s.getClient(device)
	if err != nil {
		return device, nil, unansweredOr(device, fmt.Errorf("failed to create client: %w", err))
	}
	// The lookup reads the record again, so what it holds now is compared too.
	if agreed != "" && device.MAC != agreed {
		return device, nil, ErrFirmwareOtherDevice
	}
	// A stale address leads to another device.
	if err := s.checkStoredIdentity(device); err != nil {
		return device, nil, unansweredOr(device, err)
	}
	return device, client, nil
}

// whoAnswered asks who is at the address, once a read was answered or its login was refused: what
// another device says, and what it refuses, is not the stored device's. err is what the read gave.
func (s *ShellyService) whoAnswered(device *database.Device, err error) error {
	if err != nil && !shelly.IsAuthError(err) {
		return err
	}
	idErr := s.checkStoredIdentity(device)
	switch {
	case err == nil:
		return idErr
	case errors.Is(idErr, configuration.ErrDeviceIdentity):
		return loginRefusedBy(err, idErr)
	}
	return err
}

// ReadFirmware asks the device for its firmware version. check also asks it what newer firmware it
// finds, which can make the device ask Shelly's servers.
func (s *ShellyService) ReadFirmware(ctx context.Context, deviceID uint, check bool) (*Firmware, error) {
	device, client, err := s.firmwareClient(deviceID, "")
	if err != nil {
		return nil, err
	}
	checker, firstGeneration := client.(updateChecker)
	if check && firstGeneration {
		checkCtx, cancel := context.WithTimeout(ctx, firmwareCheckTimeout)
		defer cancel()
		// A failure is not the end: the device still says what it last found.
		if checkErr := checker.RequestUpdateCheck(checkCtx); checkErr != nil {
			s.logger.WithFields(map[string]any{"device_id": deviceID, "error": checkErr.Error()}).
				Debug("The device did not take the request to look for newer firmware")
		} else if !shelly.SleepContext(ctx, firmwareCheckWait) {
			return nil, unansweredOr(device, ctx.Err())
		}
	}

	readCtx, cancel := context.WithTimeout(ctx, firmwareReadTimeout)
	defer cancel()
	if !check && !firstGeneration {
		info, infoErr := client.GetInfo(readCtx)
		if infoErr != nil {
			return nil, unansweredOr(device, s.whoAnswered(device, infoErr))
		}
		// The address can have changed hands since the check before the read; this answer says who
		// gave it.
		if idErr := configuration.CheckReportedIdentity(device.MAC, info); idErr != nil {
			return nil, idErr
		}
		return &Firmware{FirmwareVersion: FirmwareVersion{Version: info.Version, Build: info.FirmwareID}, MAC: device.MAC}, nil
	}
	firmware, err := offeredFirmware(readCtx, client)
	// Here the answer does not say who gave it, so the device is asked again.
	if err = s.whoAnswered(device, err); err != nil {
		return nil, unansweredOr(device, err)
	}
	firmware.MAC = device.MAC
	if check && firstGeneration && firmware.Offered == nil && !firmware.Updating {
		model, err := modelOf(readCtx, device, client)
		if errors.Is(err, configuration.ErrDeviceIdentity) {
			return nil, err
		}
		if err != nil {
			// What the device said stands without the list.
			s.logger.WithFields(map[string]any{"device_id": deviceID, "error": err.Error()}).
				Warn("The device did not say its model, so the list of firmware was not read")
			return firmware, nil
		}
		s.offerListed(ctx, model, firmware)
	}
	return firmware, nil
}

// modelOf is the model that the device names, in an answer that the stored device gave.
func modelOf(ctx context.Context, device *database.Device, client shelly.Client) (string, error) {
	info, err := client.GetInfo(ctx)
	if err != nil {
		return "", err
	}
	return info.Model, configuration.CheckReportedIdentity(device.MAC, info)
}

// offerListed adds the version of Shelly's list to the answer of a device that offers none.
func (s *ShellyService) offerListed(ctx context.Context, model string, firmware *Firmware) {
	list, err := readFirmwareList(ctx)
	if err != nil {
		s.logger.WithFields(map[string]any{"error": err.Error(), "component": "service"}).
			Warn("Could not read the list of firmware")
		firmware.ListUnread = true
		return
	}
	if entry, ok := list.offer(model, firmware.Version); ok {
		firmware.Offered = &FirmwareVersion{Version: entry.Version}
		firmware.FromList, firmware.Model = true, model
	}
}

func offeredFirmware(ctx context.Context, client shelly.Client) (*Firmware, error) {
	update, err := client.CheckUpdate(ctx)
	if err != nil {
		return nil, err
	}
	firmware := &Firmware{
		FirmwareVersion: FirmwareVersion{Version: update.OldVersion, Build: update.OldBuild},
		Updating:        update.Updating,
	}
	// An update to the installed version could never be seen to work, so it is no offer.
	if update.HasUpdate && update.NewVersion != "" && update.NewVersion != update.OldVersion {
		firmware.Offered = &FirmwareVersion{Version: update.NewVersion, Build: update.NewBuild}
	}
	return firmware, nil
}

// addressUpdater is a client that can be given the address of a firmware file: the first generation.
type addressUpdater interface {
	PerformUpdateFrom(ctx context.Context, fileURL string) error
}

// StartListFirmwareUpdate is StartFirmwareUpdate for the version that Shelly's list has for the model:
// the device is given the address of that file, which only the list names.
func (s *ShellyService) StartListFirmwareUpdate(ctx context.Context, deviceID uint, mac, from, version string) error {
	return s.startFirmwareUpdate(ctx, deviceID, mac, from, version, true)
}

// StartFirmwareUpdate asks the device, once, to install the offered version in place of from, the one
// it had when the person agreed, on the device that has the MAC they agreed to. An error means that the
// device was not asked, or refused the login. Without one the device may or may not install it: only the
// version read afterwards says.
func (s *ShellyService) StartFirmwareUpdate(ctx context.Context, deviceID uint, mac, from, version string) error {
	return s.startFirmwareUpdate(ctx, deviceID, mac, from, version, false)
}

// listForStart reads the list for an update of a stored first-generation device.
func (s *ShellyService) listForStart(ctx context.Context, deviceID uint) (firmwareList, error) {
	device, err := s.DB.GetDevice(deviceID)
	if err != nil {
		return nil, fmt.Errorf("device not found: %w", err)
	}
	settings, err := parseClientSettings(device.Settings)
	if err != nil {
		return nil, err
	}
	if settings.Gen != 1 {
		return nil, ErrFirmwareNoList
	}
	list, err := readFirmwareList(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFirmwareListUnread, err)
	}
	return list, nil
}

func (s *ShellyService) startFirmwareUpdate(
	ctx context.Context, deviceID uint, mac, from, version string, fromList bool,
) error {
	// While one start runs, a second one in this server process is refused, not queued behind it: the
	// device may offer the same version still when the first is done. A start that comes later, or
	// reaches another replica, is not held back by this: the server keeps no state of an update.
	if _, running := s.firmwareStarts.LoadOrStore(deviceID, struct{}{}); running {
		return configuration.ErrApplyInProgress
	}
	defer s.firmwareStarts.Delete(deviceID)
	// Read before the lock: another server's silence must not hold the device.
	var list firmwareList
	if fromList {
		var err error
		if list, err = s.listForStart(ctx, deviceID); err != nil {
			return err
		}
	}
	unlock, stillLocked, err := firmwareLock(s.ConfigSvc.ConfigurationSvc, ctx, deviceID, firmwareLockWait)
	if err != nil {
		return err
	}
	defer unlock()

	device, client, err := s.firmwareClient(deviceID, mac)
	if err != nil {
		return err
	}
	readCtx, cancelRead := context.WithTimeout(ctx, firmwareReadTimeout)
	defer cancelRead()
	now, err := offeredFirmware(readCtx, client)
	// The address can have changed hands during that read, and the request names only an address:
	// nothing of the answer is used before this.
	err = s.whoAnswered(device, err)
	switch {
	case err != nil:
		return unansweredOr(device, err)
	case now.Updating:
		return ErrFirmwareUpdating
	case now.Version != from:
		return &FirmwareChangedError{Now: now.FirmwareVersion}
	case !fromList && (now.Offered == nil || now.Offered.Version != version):
		return ErrFirmwareOfferGone
	}
	send := client.PerformUpdate
	if fromList {
		// The model picks the entry, so it is asked of the device again.
		model, err := modelOf(readCtx, device, client)
		if err != nil {
			return unansweredOr(device, err)
		}
		entry, ok := list.offer(model, now.Version)
		if !ok || entry.Version != version {
			return ErrFirmwareListGone
		}
		updater, ok := client.(addressUpdater)
		if !ok {
			return ErrFirmwareNoList
		}
		send = func(ctx context.Context) error { return updater.PerformUpdateFrom(ctx, entry.URL) }
	}
	// A device removed from the manager since the start, or whose record was given another MAC or
	// address, gets no request.
	record, readErr := s.DB.GetDevice(deviceID)
	switch {
	case readErr != nil:
		return fmt.Errorf("device not found: %w", readErr)
	case record.MAC != device.MAC:
		return ErrFirmwareOtherDevice
	case record.IP == "":
		return configuration.ErrNoAddress
	case record.IP != device.IP:
		return ErrFirmwareMoved
	}
	// Asked last, so that the answer is as fresh as it can be.
	if err := stillLocked(); err != nil {
		return fmt.Errorf("%w: %v", ErrFirmwareLockLost, err)
	}

	// Not the request's context: a closed page must not cut the request to the device short.
	sendCtx, cancel := context.WithTimeout(s.ctx, firmwareSendTimeout)
	defer cancel()
	log := s.logger.WithFields(map[string]any{
		"device_id": deviceID, "device_ip": device.IP, "from": now.Version, "to": version, "component": "service",
		"from_list": fromList,
	})
	log.Info("Asking the device to update its firmware")
	if err := send(sendCtx); err != nil {
		if shelly.IsAuthError(err) {
			return err
		}
		log.WithFields(map[string]any{"error": err.Error()}).Warn("No clear answer to the update request")
	}
	return nil
}
