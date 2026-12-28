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
}

// Why an update was not asked of the device.
var (
	ErrFirmwareOfferGone = errors.New("the device no longer offers that version")
	ErrFirmwareUpdating  = errors.New("the device is already updating")
	ErrFirmwareLockLost  = errors.New("the lock on the device was lost before the update was asked for")
	// The record was given another device's MAC since the person agreed.
	ErrFirmwareOtherDevice = errors.New("the record belongs to another device now")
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

	ctx, cancel := context.WithTimeout(ctx, firmwareReadTimeout)
	defer cancel()
	if !check && !firstGeneration {
		info, infoErr := client.GetInfo(ctx)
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
	firmware, err := offeredFirmware(ctx, client)
	// Here the answer does not say who gave it, so the device is asked again.
	if err = s.whoAnswered(device, err); err != nil {
		return nil, unansweredOr(device, err)
	}
	firmware.MAC = device.MAC
	return firmware, nil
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

// StartFirmwareUpdate asks the device, once, to install the offered version in place of from, the one
// it had when the person agreed, on the device that has the MAC they agreed to. An error means that the
// device was not asked, or refused the login. Without one the device may or may not install it: only the
// version read afterwards says.
func (s *ShellyService) StartFirmwareUpdate(ctx context.Context, deviceID uint, mac, from, version string) error {
	// While one start runs, a second one in this server process is refused, not queued behind it: the
	// device may offer the same version still when the first is done. A start that comes later, or
	// reaches another replica, is not held back by this: the server keeps no state of an update.
	if _, running := s.firmwareStarts.LoadOrStore(deviceID, struct{}{}); running {
		return configuration.ErrApplyInProgress
	}
	defer s.firmwareStarts.Delete(deviceID)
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
	case now.Offered == nil || now.Offered.Version != version:
		return ErrFirmwareOfferGone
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
	})
	log.Info("Asking the device to update its firmware")
	if err := client.PerformUpdate(sendCtx); err != nil {
		if shelly.IsAuthError(err) {
			return err
		}
		log.WithFields(map[string]any{"error": err.Error()}).Warn("No clear answer to the update request")
	}
	return nil
}
