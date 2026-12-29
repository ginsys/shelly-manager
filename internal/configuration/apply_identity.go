package configuration

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ginsys/shelly-manager/internal/shelly"
	"github.com/ginsys/shelly-manager/internal/shelly/gen1"
	"github.com/ginsys/shelly-manager/internal/shelly/gen2"
)

// ErrDeviceIdentity is returned when a write to a device, or a request that would carry its login,
// is refused because the device at the stored address cannot be shown to be the stored device: its
// MAC differs, it reports none, it asks for a login before it says who it is, or the record has no
// MAC. The refused request is not sent. An earlier request of the same call can have been.
var ErrDeviceIdentity = errors.New("the device at the stored address is not the stored device")

// ErrNoAddress is returned in place of a request to a device whose record has no address
// (ginsys/shelly-manager#1153): nothing is sent. It is an ErrDeviceIdentity too, as no device can be
// shown to be the stored one, so where that is turned into words or a reason this one comes first.
var ErrNoAddress error = noAddressError{}

type noAddressError struct{}

func (noAddressError) Error() string {
	return "The address of this device is not known. Search for devices to find it."
}

func (noAddressError) Is(target error) bool { return target == ErrDeviceIdentity }

// ErrLoginStored marks an apply that stopped after the device took a new login and the login was
// stored. The device was written to, whatever else the error holds.
var ErrLoginStored = errors.New("the new login was stored")

// IdentityReader is the part of a device client that tells which device answers.
type IdentityReader interface {
	GetInfo(ctx context.Context) (*shelly.DeviceInfo, error)
}

// normalizeMAC reduces a MAC to its hex digits in upper case, so that AA:BB:CC:DD:EE:FF,
// aa-bb-cc-dd-ee-ff and AABBCCDDEEFF compare equal.
func normalizeMAC(mac string) string {
	return strings.ToUpper(strings.NewReplacer(":", "", "-", "", ".", "", " ", "", "\t", "").Replace(mac))
}

// StoredMAC is the form the database keeps a MAC address in: twelve hex digits in upper case, as a
// search finds it. A text that is not a MAC address stays as it is.
func StoredMAC(mac string) string {
	digits := normalizeMAC(mac)
	if _, err := hex.DecodeString(digits); err != nil || len(digits) != 12 {
		return mac
	}
	return digits
}

// ColonMAC writes a MAC address as AA:BB:CC:DD:EE:FF, the form that the provisioning agent,
// OPNsense and dhcpd read. A text that is not a MAC address stays as it is.
func ColonMAC(mac string) string {
	stored := StoredMAC(mac)
	if _, err := hex.DecodeString(stored); err != nil || len(stored) != 12 {
		return mac
	}
	return formatMACColon(stored)
}

// IdentityProbeUserAgent names the identity read of CheckAddressIdentity in a device's own log.
const IdentityProbeUserAgent = "shelly-manager/identity-probe"

// CheckAddressIdentity asks the device of generation gen at address who it is, without a login, and
// refuses unless it is the stored device (CheckDeviceIdentity). A Gen1 /shelly and a Gen2
// Shelly.GetDeviceInfo are served without a login, also by a device that requires one elsewhere, so
// this comes before any request that carries the stored or the configured login
// (ginsys/shelly-manager#1046). It is one request with no retry. The client is built for this one
// read and closes its connection when the read is done: its transport is private, and an idle
// connection would outlive the call.
func CheckAddressIdentity(ctx context.Context, gen int, address, storedMAC string) error {
	if address == "" {
		return ErrNoAddress
	}
	var probe interface {
		IdentityReader
		CloseIdleConnections()
	}
	switch gen {
	case 1:
		probe = gen1.NewClient(address, gen1.WithUserAgent(IdentityProbeUserAgent), gen1.WithRetry(0, 0))
	case 2, 3:
		probe = gen2.NewClient(address, gen2.WithUserAgent(IdentityProbeUserAgent), gen2.WithRetry(0, 0))
	default:
		return fmt.Errorf("unsupported device generation: %d", gen)
	}
	defer probe.CloseIdleConnections()

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err := CheckDeviceIdentity(ctx, probe, storedMAC)
	// Every Shelly serves this read without a login, so what asks for one is something else, and it
	// was sent none that it could have rejected. The text is ours alone: nothing of the answer is in it.
	if shelly.IsAuthError(err) {
		return fmt.Errorf("%w: the device at this address asks for a login on the read that sends "+
			"none; run discovery (POST /api/v1/discover) to move the record to the "+
			"device's current address", ErrDeviceIdentity)
	}
	return err
}

// CheckDeviceIdentity reads the device's identity through client and refuses unless it is the
// stored device. A record with no MAC is refused without a device call. Apply, export and verify
// call it here; the service layer calls it, through CheckAddressIdentity, before it sends, clears
// or saves a login or sends a command.
func CheckDeviceIdentity(ctx context.Context, client IdentityReader, storedMAC string) error {
	if normalizeMAC(storedMAC) == "" {
		return checkReportedMAC(storedMAC, "")
	}
	info, err := client.GetInfo(ctx)
	if err != nil {
		return fmt.Errorf("could not read the device's identity: %w", err)
	}
	return checkReportedMAC(storedMAC, reportedMAC(info))
}

// CheckReportedIdentity is CheckDeviceIdentity for an answer that was already read: it refuses
// unless info comes from the stored device.
func CheckReportedIdentity(storedMAC string, info *shelly.DeviceInfo) error {
	return checkReportedMAC(storedMAC, reportedMAC(info))
}

func reportedMAC(info *shelly.DeviceInfo) string {
	if info == nil {
		return ""
	}
	return info.MAC
}

// checkReportedMAC compares the stored MAC with the one the device reported. The messages name
// the fix, because the caller sees nothing else of the refusal.
func checkReportedMAC(storedMAC, reportedMAC string) error {
	stored, reported := normalizeMAC(storedMAC), normalizeMAC(reportedMAC)
	switch {
	case stored == "":
		return fmt.Errorf("%w: the device record has no MAC address, so the device at this address "+
			"cannot be identified; search the network with POST /api/v1/discover, which fills it in, "+
			"or set it with PUT /api/v1/devices/{id} (field mac)", ErrDeviceIdentity)
	case reported == "":
		return fmt.Errorf("%w: the device did not report a MAC address", ErrDeviceIdentity)
	case stored != reported:
		// The reported text is the device's own, so only a MAC address is repeated.
		if _, err := hex.DecodeString(reported); err != nil || len(reported) != 12 {
			reported = "(not a MAC address)"
		}
		return fmt.Errorf("%w: the device at this address answers with MAC %s but the stored MAC is %s; "+
			"run discovery (POST /api/v1/discover) to move the record to the device's current address",
			ErrDeviceIdentity, reported, stored)
	}
	return nil
}
