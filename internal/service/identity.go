package service

import (
	"errors"
	"fmt"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// identityProbeUserAgent names the identity read in a device's own log.
const identityProbeUserAgent = configuration.IdentityProbeUserAgent

// checkStoredIdentity refuses unless the device that answers at the record's address is the stored
// one (configuration.ErrDeviceIdentity). A stale address, for example a moved DHCP lease, leads to
// another device, and that device must not receive this device's login or its commands, or change
// its record by what it does or says.
//
// The read (configuration.CheckAddressIdentity) sends no login, so it comes before a client that
// carries one is built or used again, and before a stored login is cleared or saved. It never runs
// under clientMu, which every device shares.
func (s *ShellyService) checkStoredIdentity(device *database.Device) error {
	settings, err := parseClientSettings(device.Settings)
	if err != nil {
		return err
	}
	return configuration.CheckAddressIdentity(s.ctx, settings.Gen, device.IP, device.MAC)
}

// loginRefusedBy is the error of a refused saved login whose identity read then failed. The refusal
// comes first, so a caller that classifies by it (shelly.IsAuthError) still sees a device that
// rejects the login, and the failed read stays reachable with errors.Is.
//
// A configuration.ErrDeviceIdentity keeps the identity text alone, after the words that the login
// was rejected. It has five causes: another MAC answered, the record has no MAC, the device
// reported none, it asked for a login on that read, or the record kept changing while the device was
// identified. Its text names the fix where it has one: setting the MAC, or running discovery. The
// identity handlers own that answer. Only another MAC shows that another device answered: a login
// asked on that read leaves the device unidentified.
func loginRefusedBy(refusal, idErr error) error {
	if errors.Is(idErr, configuration.ErrDeviceIdentity) {
		return fmt.Errorf("the login was rejected and is left as it is: %w", idErr)
	}
	return fmt.Errorf("the login was rejected and is left as it is (%w); the identity check then failed: %w", refusal, idErr)
}

// loginToSend is the login that a client built for these settings sends: the stored pair, else the
// configured one, for a device that asks for a login. Both values are empty when it sends none, as
// newDeviceClient sends a login only where both are set. configured marks the configured one, which
// is saved to the record when it works.
func (s *ShellyService) loginToSend(settings clientSettings) (user, pass string, configured bool) {
	if !settings.AuthEnabled {
		return "", "", false
	}
	// A lost half is no reason to send another login: the client builder refuses this pair.
	if settings.AuthUser != "" && settings.AuthPass != "" || seal.Gone(settings.AuthUser) || seal.Gone(settings.AuthPass) {
		return settings.AuthUser, settings.AuthPass, false
	}
	global := s.Config.Provisioning
	if global.AuthEnabled && global.AuthUser != "" && global.AuthPassword != "" {
		return global.AuthUser, global.AuthPassword, true
	}
	return "", "", false
}
