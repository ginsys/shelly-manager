package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
)

const noAddressSentence = "The address of this device is not known. Search for devices to find it."

// A client made before the record lost its address is used no more.
func TestDeviceWithoutAddress_ACachedClientSendsNothing(t *testing.T) {
	dev := &identityDevice{mac: identityReportedMAC}
	service, device := identityFixture(t, dev, identityStoredMAC, identityNoLogin)
	_, err := service.GetDeviceStatus(device.ID)
	require.NoError(t, err)
	_, read := dev.counts()
	require.NotZero(t, read)

	_, _, released, err := service.DB.UpsertDeviceFromDiscovery("68C63A000099", database.DiscoveryUpdate{
		IP: device.IP, Status: "online", LastSeen: time.Now(),
	}, "made-up other")
	require.NoError(t, err)
	require.Len(t, released, 1)
	_, err = service.GetDeviceStatus(device.ID)

	require.ErrorIs(t, err, configuration.ErrNoAddress)
	writes, readNow := dev.counts()
	assert.Zero(t, writes)
	assert.Equal(t, read, readNow, "the device at the old address was asked")
}

// A record without an address reaches no device: every way to one says why instead
// (ginsys/shelly-manager#1153).
func TestDeviceWithoutAddress_SaysSoOnEveryPath(t *testing.T) {
	for name, settings := range map[string]string{
		"no login":           `{"gen":1}`,
		"with a saved login": `{"gen":1,"auth_enabled":true,"auth_user":"admin","auth_pass":"made-up"}`,
	} {
		t.Run(name, func(t *testing.T) {
			db := createTestDB(t)
			service := NewService(db, createTestConfig())
			device := &database.Device{
				MAC: "68C63A000001", Name: "made-up", Status: "offline", LastSeen: time.Now(),
				Settings: settings, DesiredConfig: `{}`,
			}
			require.NoError(t, db.AddDevice(device))
			ctx := context.Background()

			for path, call := range map[string]func() error{
				"read into the manager": func() error { _, err := service.ImportDeviceConfig(device.ID); return err },
				"read":                  func() error { _, err := service.ReadDeviceConfig(device.ID); return err },
				"send":                  func() error { _, err := service.ApplyDesiredConfig(ctx, device.ID); return err },
				"compare":               func() error { _, err := service.DetectConfigDrift(device.ID); return err },
				"status":                func() error { _, err := service.GetDeviceStatus(device.ID); return err },
				"energy":                func() error { _, err := service.GetDeviceEnergy(device.ID, 0); return err },
				"switch":                func() error { return service.ControlDevice(device.ID, "on", nil) },
				"restart":               func() error { return service.ControlDevice(device.ID, "reboot", nil) },
				"firmware":              func() error { _, err := service.ReadFirmware(ctx, device.ID, true); return err },
				"firmware update": func() error {
					return service.StartFirmwareUpdate(ctx, device.ID, device.MAC, "1.0", "1.1")
				},
			} {
				t.Run(path, func(t *testing.T) {
					err := call()
					require.ErrorIs(t, err, configuration.ErrNoAddress)
					require.ErrorIs(t, err, configuration.ErrDeviceIdentity)
					assert.Contains(t, err.Error(), noAddressSentence)
				})
			}

			t.Run("check of all devices", func(t *testing.T) {
				last := check(t, service)
				require.Len(t, last.Problems, 1)
				assert.Equal(t, database.ProblemNoAddress, last.Problems[0].Reason)
			})
		})
	}
}
