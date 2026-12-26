package configuration

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/shelly"
)

// anotherMAC is a MAC that is not testDeviceMAC, in the colon spelling a record may hold.
const anotherMAC = "11:22:33:44:55:66"

// identityRig is one generation's apply fixture: a service whose record stores testDeviceMAC, a
// fake device that reports it, and a count of everything the device was sent.
type identityRig struct {
	svc        *ConfigurationService
	repo       *mockRepository
	client     ShellyClient
	device     *applyTestClient // the identity the fake reports: mac, infoErr, infoNil
	deviceType string
	writes     func() int
}

var identityRigs = map[string]func(t *testing.T) identityRig{
	"gen1": func(t *testing.T) identityRig {
		svc, repo := newServiceWithDesiredName(t, "tv-office")
		dev := newFakeGen1Device()
		return identityRig{svc: svc, repo: repo, client: dev, device: &dev.applyTestClient, deviceType: "SHPLG-S",
			writes: func() int {
				return dev.setCalls + len(dev.relayWrites) + len(dev.cloudWrites) + len(dev.loginWrites) + dev.reboots
			}}
	},
	"gen2": func(t *testing.T) identityRig {
		svc, repo := newGen2Service(t, systemDesired())
		dev := newFakeGen2Device()
		return identityRig{svc: svc, repo: repo, client: dev, device: &dev.applyTestClient, deviceType: "SNSW-001X16EU",
			writes: func() int { return len(dev.calls) + dev.legacyCalls + dev.reboots }}
	},
}

// forEachGeneration runs a case once per generation, each on a fresh fixture.
func forEachGeneration(t *testing.T, fn func(t *testing.T, rig identityRig)) {
	t.Helper()
	for name, build := range identityRigs {
		t.Run(name, func(t *testing.T) { fn(t, build(t)) })
	}
}

func (r identityRig) apply(t *testing.T) (*ApplyVerifyResult, error) {
	t.Helper()
	return r.svc.ApplyDesiredConfig(context.Background(), 1, r.client, r.deviceType)
}

// A device that answers at the stored address with another MAC is another device: nothing is
// written, and neither the applied flag nor the owed reboot changes, whichever state it was in.
func TestApplyDesiredConfig_RefusesADeviceWithAnotherMAC(t *testing.T) {
	for _, applied := range []bool{false, true} {
		t.Run(fmt.Sprintf("applied=%t", applied), func(t *testing.T) {
			forEachGeneration(t, func(t *testing.T, rig identityRig) {
				rig.repo.devices[1].MAC = anotherMAC
				rig.repo.devices[1].ConfigApplied = applied
				rig.repo.devices[1].PendingReboot = true

				result, err := rig.apply(t)

				require.Error(t, err)
				assert.Nil(t, result)
				assert.ErrorIs(t, err, ErrDeviceIdentity)
				assert.Contains(t, err.Error(), testDeviceMAC, "the MAC the device reported")
				assert.Contains(t, err.Error(), "112233445566", "the stored MAC, normalised")
				assert.Contains(t, err.Error(), "POST /api/v1/discover", "the message names the fix")
				assert.Equal(t, 0, rig.writes(), "nothing is sent to the other device")
				assert.Equal(t, applied, rig.repo.devices[1].ConfigApplied, "the flag stays as it was")
				assert.True(t, rig.repo.devices[1].PendingReboot, "an owed reboot stays owed")
			})
		})
	}
}

// Case, separators and dots do not make two MACs different.
func TestApplyDesiredConfig_AppliesWhenTheMACMatchesInAnySpelling(t *testing.T) {
	for _, stored := range []string{"aa:bb:cc:dd:ee:ff", "AA-BB-CC-DD-EE-FF", "aabbccddeeff", "AABB.CCDD.EEFF", " AA:BB:CC:DD:EE:FF "} {
		t.Run(stored, func(t *testing.T) {
			forEachGeneration(t, func(t *testing.T, rig identityRig) {
				rig.repo.devices[1].MAC = stored

				result, err := rig.apply(t)

				require.NoError(t, err)
				assert.True(t, result.ConfigApplied)
				assert.Greater(t, rig.writes(), 0)
				assert.True(t, rig.repo.devices[1].ConfigApplied)
			})
		})
	}
}

// A device that cannot be told from another one is not written to: no stored MAC, a stored MAC of
// blanks, a device that reports none, one that answers nothing, and one that fails the read.
func TestApplyDesiredConfig_RefusesADeviceItCannotIdentify(t *testing.T) {
	cases := []struct {
		name     string
		set      func(r identityRig)
		identity bool // the refusal is ErrDeviceIdentity
		contains string
	}{
		{"no stored MAC", func(r identityRig) { r.repo.devices[1].MAC = "" }, true,
			"POST /api/v1/discover, which fills it in, or set it with PUT /api/v1/devices/{id}"},
		{"a stored MAC of blanks", func(r identityRig) { r.repo.devices[1].MAC = "  " }, true,
			"POST /api/v1/discover, which fills it in, or set it with PUT /api/v1/devices/{id}"},
		{"the device reports no MAC", func(r identityRig) { r.device.mac = "" }, true, "did not report"},
		{"GetInfo answers nothing", func(r identityRig) { r.device.infoNil = true }, true, "did not report"},
		{"GetInfo fails", func(r identityRig) { r.device.infoErr = errors.New("connection refused") }, false, "could not read the device's identity"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forEachGeneration(t, func(t *testing.T, rig identityRig) {
				rig.repo.devices[1].ConfigApplied = true
				tc.set(rig)

				_, err := rig.apply(t)

				require.Error(t, err)
				assert.Equal(t, tc.identity, errors.Is(err, ErrDeviceIdentity))
				assert.Contains(t, err.Error(), tc.contains)
				assert.Equal(t, 0, rig.writes())
				assert.True(t, rig.repo.devices[1].ConfigApplied, "the flag stays as it was")
			})
		})
	}
}

// A device that rejects the stored login is an auth failure to the caller (502), not an identity
// refusal, so the read error stays unwrappable.
func TestApplyDesiredConfig_AnAuthFailureOnTheIdentityReadStaysAnAuthFailure(t *testing.T) {
	forEachGeneration(t, func(t *testing.T, rig identityRig) {
		rig.device.infoErr = fmt.Errorf("401: %w", shelly.ErrAuthFailed)

		_, err := rig.apply(t)

		require.Error(t, err)
		assert.True(t, shelly.IsAuthError(err))
		assert.False(t, errors.Is(err, ErrDeviceIdentity))
		assert.Equal(t, 0, rig.writes())
	})
}

// With login hooks the apply writes through the client the hooks build, so that is the client whose
// identity counts: the one handed in may be another device's.
func TestApplyDesiredConfig_ReadsTheIdentityThroughTheClientThatWrites(t *testing.T) {
	svc, repo := newServiceWithDesiredName(t, "tv-office")
	handedIn := newFakeGen1Device() // reports the stored MAC
	writer := newFakeGen1Device()
	writer.mac = "112233445566"
	svc.SetLoginHooks(&fakeLoginHooks{dev: writer})

	_, err := svc.ApplyDesiredConfig(context.Background(), 1, handedIn, "SHPLG-S")

	require.Error(t, err)
	assert.ErrorIs(t, err, ErrDeviceIdentity)
	assert.Equal(t, 0, writer.setCalls, "the client that would write belongs to another device")
	assert.Equal(t, 0, handedIn.setCalls)
	assert.False(t, repo.devices[1].ConfigApplied)
}

// A refused identity builds the client, reads, and stops: no login is stored and none is written.
func TestApplyDesiredConfig_AMismatchStoresNoLoginAndWritesNone(t *testing.T) {
	svc, repo := newServiceWithDesiredName(t, "tv-office")
	repo.devices[1].MAC = anotherMAC
	setDesired(t, repo, loginDesired(BoolPtr(true), StringPtr("admin"), StringPtr(testLoginPassword)))
	dev := newFakeGen1Device()
	hooks := &fakeLoginHooks{dev: dev}
	svc.SetLoginHooks(hooks)

	_, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")

	require.Error(t, err)
	assert.ErrorIs(t, err, ErrDeviceIdentity)
	assert.Equal(t, []string{"client"}, hooks.calls)
	assert.Empty(t, hooks.stored)
	assert.Empty(t, dev.loginWrites)
	assert.False(t, dev.loginOn)
}

// movedDevice is what answers the client built after a login change; reads counts its
// configuration reads.
type movedDevice struct {
	*fakeGen1Device
	reads int
}

func (d *movedDevice) GetConfig(ctx context.Context) (*shelly.DeviceConfig, error) {
	d.reads++
	return d.fakeGen1Device.GetConfig(ctx)
}

// movedLoginHooks builds the client for another device once a login is stored, as for a record
// whose address moved meanwhile.
type movedLoginHooks struct {
	*fakeLoginHooks
	other      *movedDevice
	rebuildErr error // fails the build after the login is stored
}

func (h movedLoginHooks) Client(ctx context.Context, id uint) (ShellyClient, error) {
	client, err := h.fakeLoginHooks.Client(ctx, id)
	if len(h.stored) > 0 {
		if h.rebuildErr != nil {
			return nil, h.rebuildErr
		}
		return h.other, err
	}
	return client, err
}

// movedApply applies a login, with a reboot owed, and answers the rebuilt client with other.
func movedApply(t *testing.T, other *movedDevice) (*mockRepository, movedLoginHooks, error) {
	t.Helper()
	svc, repo := newServiceWithDesiredName(t, "tv-office")
	repo.devices[1].PendingReboot = true
	setDesired(t, repo, loginDesired(BoolPtr(true), StringPtr("admin"), StringPtr(testLoginPassword)))
	dev := newFakeGen1Device()
	hooks := movedLoginHooks{fakeLoginHooks: &fakeLoginHooks{dev: dev}, other: other}
	svc.SetLoginHooks(hooks)

	_, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")
	return repo, hooks, err
}

// The client built after a login change is checked again: another device gets no reboot and is not
// read back.
func TestApplyDesiredConfig_ADeviceThatMovesAtTheLoginChangeIsNotRestarted(t *testing.T) {
	other := &movedDevice{fakeGen1Device: newFakeGen1Device()}
	other.mac = "112233445566"

	repo, hooks, err := movedApply(t, other)

	require.Error(t, err)
	assert.ErrorIs(t, err, ErrDeviceIdentity)
	assert.ErrorIs(t, err, ErrLoginStored)
	assert.Contains(t, err.Error(), "the new login was stored")
	assert.Len(t, hooks.stored, 1)
	assert.Equal(t, 0, other.reboots, "no restart command")
	assert.Equal(t, 0, other.reads, "no configuration read")
	assert.True(t, repo.devices[1].PendingReboot, "the reboot stays owed")
}

// The build of that client reads who answers too, so its failure can carry the identity refusal.
func TestApplyDesiredConfig_ARebuildThatFailsAfterALoginChangeSaysTheLoginWasStored(t *testing.T) {
	svc, repo := newServiceWithDesiredName(t, "tv-office")
	setDesired(t, repo, loginDesired(BoolPtr(true), StringPtr("admin"), StringPtr(testLoginPassword)))
	dev := newFakeGen1Device()
	svc.SetLoginHooks(movedLoginHooks{
		fakeLoginHooks: &fakeLoginHooks{dev: dev},
		rebuildErr:     fmt.Errorf("authentication required: %w", ErrDeviceIdentity),
	})

	_, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")

	assert.ErrorIs(t, err, ErrLoginStored)
	assert.ErrorIs(t, err, ErrDeviceIdentity)
}

// No answer to that identity read shows nothing about who is there, so nothing more is sent.
func TestApplyDesiredConfig_NoAnswerToTheIdentityReadAfterALoginChangeSendsNothingMore(t *testing.T) {
	silent := &movedDevice{fakeGen1Device: newFakeGen1Device()}
	silent.infoErr = errors.New("connect: no route to host")

	repo, _, err := movedApply(t, silent)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "the new login was stored")
	assert.Equal(t, 0, silent.reboots, "no restart command")
	assert.Equal(t, 0, silent.reads, "no configuration read")
	assert.True(t, repo.devices[1].PendingReboot, "the reboot stays owed")
}

// The client is built before the applied flag is cleared, so a client that cannot be built writes
// nothing and leaves the flag as it was (it used to leave it cleared).
func TestApplyDesiredConfig_AClientThatCannotBeBuiltLeavesTheFlagAlone(t *testing.T) {
	svc, repo := newServiceWithDesiredName(t, "tv-office")
	repo.devices[1].ConfigApplied = true
	dev := newFakeGen1Device()
	svc.SetLoginHooks(&fakeLoginHooks{dev: dev, clientErr: errors.New("no credentials")})

	_, err := svc.ApplyDesiredConfig(context.Background(), 1, dev, "SHPLG-S")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not build a client")
	assert.Equal(t, 0, dev.setCalls)
	assert.True(t, repo.devices[1].ConfigApplied)
}

func TestGormConfigRepository_ReadsTheStoredMAC(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.Create(&Device{ID: 1, Name: "plug", Type: "SHPLG-S", IP: "192.168.1.9", MAC: "AA:BB:CC:DD:EE:FF"}).Error)
	repo := NewGormConfigRepositoryOn(db, nil)

	one, err := repo.GetDevice(1)
	require.NoError(t, err)
	assert.Equal(t, "AA:BB:CC:DD:EE:FF", one.MAC)

	all, err := repo.GetDevices()
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "AA:BB:CC:DD:EE:FF", all[0].MAC)
}

func (r identityRig) verify(t *testing.T) (*VerifyResult, error) {
	t.Helper()
	return r.svc.VerifyDesiredConfig(context.Background(), 1, r.client, r.deviceType)
}

// Verify writes nothing, but a comparison with another device is a wrong answer: it would report
// that device in sync or drifted. On another MAC it reports the identity refusal instead, and no
// result at all.
func TestVerifyDesiredConfig_RefusesADeviceWithAnotherMAC(t *testing.T) {
	forEachGeneration(t, func(t *testing.T, rig identityRig) {
		rig.repo.devices[1].MAC = anotherMAC

		result, err := rig.verify(t)

		require.Error(t, err)
		assert.Nil(t, result, "no drift list and no match for another device")
		assert.ErrorIs(t, err, ErrDeviceIdentity)
		assert.Contains(t, err.Error(), "POST /api/v1/discover")
	})
}

// The same cases apply gives as unidentifiable are refused by verify, and a read error stays the
// device's own error.
func TestVerifyDesiredConfig_RefusesADeviceItCannotIdentify(t *testing.T) {
	cases := []struct {
		name     string
		set      func(r identityRig)
		identity bool
	}{
		{"no stored MAC", func(r identityRig) { r.repo.devices[1].MAC = "" }, true},
		{"the device reports no MAC", func(r identityRig) { r.device.mac = "" }, true},
		{"GetInfo answers nothing", func(r identityRig) { r.device.infoNil = true }, true},
		{"GetInfo fails", func(r identityRig) { r.device.infoErr = errors.New("connection refused") }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forEachGeneration(t, func(t *testing.T, rig identityRig) {
				tc.set(rig)

				result, err := rig.verify(t)

				require.Error(t, err)
				assert.Nil(t, result)
				assert.Equal(t, tc.identity, errors.Is(err, ErrDeviceIdentity))
			})
		})
	}
}

// The stored device is verified, in any spelling of its MAC.
func TestVerifyDesiredConfig_VerifiesTheStoredDevice(t *testing.T) {
	forEachGeneration(t, func(t *testing.T, rig identityRig) {
		rig.repo.devices[1].MAC = "aa-bb-cc-dd-ee-ff"

		result, err := rig.verify(t)

		require.NoError(t, err)
		require.NotNil(t, result)
	})
}
